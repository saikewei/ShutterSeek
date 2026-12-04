package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const faceEditLock = 76840216
const visibleFaceJoin = " JOIN face_public_photos p ON p.id=f.photo_id AND p.file_hash=f.source_hash "
const currentFaceRun = "(SELECT max(id) FROM face_runs WHERE status='completed')"
const faceTaken = "COALESCE(p.taken_at, '0001-01-02'::timestamptz)"
const pendingFace = "NOT EXISTS(SELECT 1 FROM face_reviews r WHERE r.face_id=f.id AND r.decision='confirmed') AND NOT EXISTS(SELECT 1 FROM face_ignored i WHERE i.face_id=f.id)"

type FaceCard struct {
	ID    int64  `json:"id"`
	Name  string `json:"name,omitempty"`
	Cover int64  `json:"cover"`
	Count int    `json:"count"`
}

type FaceSummary struct {
	Run   int64      `json:"run"`
	Items []FaceCard `json:"items"`
}

type FaceBox struct {
	ID     int64   `json:"id"`
	Photo  int64   `json:"photo_id"`
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	W      float32 `json:"w"`
	H      float32 `json:"h"`
	Person int64   `json:"person_id"`
	Name   string  `json:"name"`
}

func (s *FaceService) Cards(ctx context.Context, kind string, after int64) (FaceSummary, error) {
	var out FaceSummary
	var query string
	switch kind {
	case "groups":
		var run int64
		if err := s.db.QueryRow(ctx, "SELECT COALESCE("+currentFaceRun+",0)").Scan(&run); err != nil {
			return out, err
		}
		out.Run = run
		query = `SELECT g.group_id,''::text,(array_agg(f.id ORDER BY f.face_pixels DESC,f.id))[1],
			count(DISTINCT f.photo_id) FROM face_groups g JOIN photo_faces f ON f.id=g.face_id ` + visibleFaceJoin +
			`WHERE g.run_id=$1 AND g.group_id>$2 AND ` + pendingFace + " GROUP BY g.group_id ORDER BY g.group_id LIMIT 60"
		rows, err := s.db.Query(ctx, query, run, after)
		if err != nil {
			return out, err
		}
		out.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[FaceCard])
		return out, err
	case "people":
		query = `SELECT n.id,n.name,COALESCE(max(f.id) FILTER (WHERE f.id=n.cover_face_id),
			(array_agg(f.id ORDER BY f.face_pixels DESC,f.id))[1]),count(DISTINCT p.id)
			FROM face_people n JOIN face_reviews r ON r.person_id=n.id AND r.decision='confirmed'
			JOIN photo_faces f ON f.id=r.face_id ` + visibleFaceJoin +
			"WHERE n.id>$1 GROUP BY n.id ORDER BY n.id LIMIT 60"
	default:
		return out, ErrFaceInvalid
	}
	rows, err := s.db.Query(ctx, query, after)
	if err != nil {
		return out, err
	}
	out.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[FaceCard])
	return out, err
}

func (s *FaceService) Boxes(ctx context.Context, kind string, id, run, after int64) ([]FaceBox, error) {
	base := `SELECT f.id,f.photo_id,f.x,f.y,f.w,f.h,COALESCE(r.person_id,0),COALESCE(n.name,'')
		FROM photo_faces f ` + visibleFaceJoin + ` LEFT JOIN face_reviews r ON r.face_id=f.id AND r.decision='confirmed'
		LEFT JOIN face_people n ON n.id=r.person_id `
	where := ""
	switch kind {
	case "photo":
		where = "f.photo_id=$1 AND (f.model=$2 OR r.person_id IS NOT NULL)"
	case "person":
		where = "r.person_id=$1 AND $2<>''"
	case "group":
		where = "f.model=$2 AND " + pendingFace +
			" AND EXISTS(SELECT 1 FROM face_groups g WHERE g.face_id=f.id AND g.group_id=$1 AND g.run_id=$4 AND g.run_id=" + currentFaceRun + ")"
	default:
		return nil, ErrFaceInvalid
	}
	args := []any{id, faceModel, after}
	if kind == "group" {
		args = append(args, run)
	}
	rows, err := s.db.Query(ctx, base+" WHERE "+where+" AND f.id>$3 ORDER BY f.id LIMIT 72", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[FaceBox])
}

func (s *FaceService) Crop(ctx context.Context, id int64) ([]byte, error) {
	var photo int64
	var x, y, w, h float64
	err := s.db.QueryRow(ctx, "SELECT f.photo_id,f.x,f.y,f.w,f.h FROM photo_faces f "+visibleFaceJoin+" WHERE f.id=$1", id).Scan(&photo, &x, &y, &w, &h)
	if err != nil {
		return nil, err
	}
	select {
	case s.cropSlots <- struct{}{}:
		defer func() { <-s.cropSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	data, err := s.thumbnail(photo)
	if err != nil {
		return nil, err
	}
	config, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width > 2048 || config.Height > 2048 {
		return nil, ErrFaceInvalid
	}
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	fw, fh := float64(config.Width), float64(config.Height)
	rect := image.Rect(int((x-.15*w)*fw), int((y-.15*h)*fh), int(math.Ceil((x+1.15*w)*fw)), int(math.Ceil((y+1.15*h)*fh))).Intersect(img.Bounds())
	if rect.Empty() {
		return nil, ErrFaceInvalid
	}
	crop, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return nil, ErrFaceInvalid
	}
	var out bytes.Buffer
	source := crop.SubImage(rect)
	if max(rect.Dx(), rect.Dy()) > 192 {
		scale := 192.0 / float64(max(rect.Dx(), rect.Dy()))
		dest := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(rect.Dx())*scale)), max(1, int(float64(rect.Dy())*scale))))
		draw.ApproxBiLinear.Scale(dest, dest.Bounds(), source, source.Bounds(), draw.Src, nil)
		source = dest
	}
	err = jpeg.Encode(&out, source, &jpeg.Options{Quality: 86})
	return out.Bytes(), err
}

type FaceReviewRequest struct {
	Action         string  `json:"action"`
	IDs            []int64 `json:"face_ids"`
	Run            int64   `json:"run"`
	Group          int64   `json:"group"`
	TargetGroup    int64   `json:"target_group"`
	Person         int64   `json:"person_id"`
	ExpectedPerson int64   `json:"expected_person"`
	Name           string  `json:"name"`
}

type faceReviewSnapshot struct {
	Run           int64
	CreatedPerson int64
	Faces         []facePrevious
}

type facePrevious struct {
	ID             int64
	Person         int64
	Ignored        bool
	Group          int64
	GroupScore     *float32
	TargetExcluded bool
	Target         int64
}

func validPersonName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) > 0 && utf8.RuneCountInString(name) <= 60 && !strings.ContainsAny(name, "\n\r\t")
}

func (s *FaceService) Review(ctx context.Context, actor int64, req FaceReviewRequest) (int64, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Action != "confirm" && req.Action != "remove" && req.Action != "ignore" && req.Action != "merge" && req.Action != "exclude" {
		return 0, ErrFaceInvalid
	}
	if req.Action == "confirm" && ((req.Person == 0 && !validPersonName(req.Name)) || (req.Person != 0 && req.Name != "")) {
		return 0, ErrFaceInvalid
	}
	if req.Action == "exclude" && req.Person <= 0 {
		return 0, ErrFaceInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(faceEditLock)); err != nil {
		return 0, err
	}
	if req.Run > 0 {
		var current int64
		if err = tx.QueryRow(ctx, "SELECT COALESCE("+currentFaceRun+",0)").Scan(&current); err != nil {
			return 0, err
		}
		if req.Run != current || req.Group <= 0 {
			return 0, ErrFaceConflict
		}
	}
	if req.Action == "merge" {
		if req.Run == 0 || req.Group == req.TargetGroup || req.TargetGroup <= 0 {
			return 0, ErrFaceInvalid
		}
		var visible bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM face_groups g JOIN photo_faces f ON f.id=g.face_id "+visibleFaceJoin+
			"WHERE g.run_id=$1 AND g.group_id=$2 AND "+pendingFace+")", req.Run, req.TargetGroup).Scan(&visible); err != nil {
			return 0, err
		}
		if !visible {
			return 0, ErrFaceConflict
		}
		rows, err := tx.Query(ctx, "SELECT f.id FROM face_groups g JOIN photo_faces f ON f.id=g.face_id "+visibleFaceJoin+
			"WHERE g.run_id=$1 AND g.group_id=$2 AND "+pendingFace+" LIMIT 5001", req.Run, req.Group)
		if err != nil {
			return 0, err
		}
		req.IDs, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return 0, err
		}
	}
	maxCount := 250
	if req.Action == "merge" {
		maxCount = 5000
	}
	if len(req.IDs) == 0 || len(req.IDs) > maxCount {
		return 0, ErrFaceInvalid
	}
	var snapshot faceReviewSnapshot
	snapshot.Run = req.Run
	if req.Action == "confirm" && req.Person == 0 {
		if err = tx.QueryRow(ctx, "INSERT INTO face_people(name) VALUES($1) RETURNING id", req.Name).Scan(&req.Person); err != nil {
			return 0, err
		}
		snapshot.CreatedPerson = req.Person
	}
	if req.Person > 0 {
		var personExists bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM face_people WHERE id=$1)", req.Person).Scan(&personExists); err != nil {
			return 0, err
		}
		if !personExists {
			return 0, pgx.ErrNoRows
		}
	}
	rows, err := tx.Query(ctx, `SELECT f.id,COALESCE(r.person_id,0),i.face_id IS NOT NULL,COALESCE(g.group_id,0),g.similarity,
		EXISTS(SELECT 1 FROM face_reviews WHERE person_id=$3 AND face_id=f.id AND decision='excluded'),$3::bigint
		FROM photo_faces f `+visibleFaceJoin+` LEFT JOIN face_reviews r ON r.face_id=f.id AND r.decision='confirmed'
		LEFT JOIN face_ignored i ON i.face_id=f.id LEFT JOIN face_groups g ON g.face_id=f.id AND g.run_id=$2
		WHERE f.id=ANY($1::bigint[])`, req.IDs, req.Run, req.Person)
	if err != nil {
		return 0, err
	}
	snapshot.Faces, err = pgx.CollectRows(rows, pgx.RowToStructByPos[facePrevious])
	if err != nil {
		return 0, err
	}
	if len(snapshot.Faces) != len(req.IDs) {
		return 0, ErrFaceConflict
	}
	for _, f := range snapshot.Faces {
		if f.Person != req.ExpectedPerson || (req.Run > 0 && (f.Group != req.Group || f.Ignored)) {
			return 0, ErrFaceConflict
		}
	}
	switch req.Action {
	case "confirm":
		_, err = tx.Exec(ctx, "UPDATE face_reviews SET decision='excluded' WHERE face_id=ANY($1::bigint[]) AND decision='confirmed' AND person_id<>$2", req.IDs, req.Person)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO face_reviews(face_id,person_id,decision)
				SELECT unnest($1::bigint[]),$2,'confirmed' ON CONFLICT(face_id,person_id) DO UPDATE SET decision='confirmed'`, req.IDs, req.Person)
		}
		if err == nil {
			_, err = tx.Exec(ctx, "DELETE FROM face_ignored WHERE face_id=ANY($1::bigint[])", req.IDs)
		}
	case "remove":
		if req.Run > 0 {
			_, err = tx.Exec(ctx, "DELETE FROM face_groups WHERE run_id=$1 AND face_id=ANY($2::bigint[])", req.Run, req.IDs)
		} else if req.ExpectedPerson > 0 {
			_, err = tx.Exec(ctx, "UPDATE face_reviews SET decision='excluded' WHERE face_id=ANY($1::bigint[]) AND person_id=$2 AND decision='confirmed'", req.IDs, req.ExpectedPerson)
		} else {
			return 0, ErrFaceInvalid
		}
	case "exclude":
		if req.ExpectedPerson == req.Person {
			return 0, ErrFaceInvalid
		}
		_, err = tx.Exec(ctx, "INSERT INTO face_reviews SELECT unnest($1::bigint[]),$2,'excluded' ON CONFLICT DO NOTHING", req.IDs, req.Person)
	case "ignore":
		if req.ExpectedPerson != 0 {
			return 0, ErrFaceInvalid
		}
		_, err = tx.Exec(ctx, "INSERT INTO face_ignored SELECT unnest($1::bigint[]) ON CONFLICT DO NOTHING", req.IDs)
	case "merge":
		_, err = tx.Exec(ctx, "UPDATE face_groups SET group_id=$3,similarity=NULL WHERE run_id=$1 AND face_id=ANY($2::bigint[])", req.Run, req.IDs, req.TargetGroup)
	}
	if err != nil {
		return 0, err
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return 0, err
	}
	var edit int64
	if err = tx.QueryRow(ctx, "INSERT INTO face_review_edits(actor_id,snapshot) VALUES($1,$2::jsonb) RETURNING id", actor, string(payload)).Scan(&edit); err != nil {
		return 0, err
	}
	return edit, tx.Commit(ctx)
}

func (s *FaceService) Undo(ctx context.Context, actor, id int64) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(faceEditLock)); err != nil {
		return err
	}
	var payload []byte
	err = tx.QueryRow(ctx, `SELECT snapshot FROM face_review_edits WHERE id=$1 AND actor_id=$2 AND NOT undone
		AND id=(SELECT max(id) FROM face_review_edits WHERE NOT undone)`, id, actor).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrFaceConflict
	}
	if err != nil {
		return err
	}
	var snapshot faceReviewSnapshot
	if err = json.Unmarshal(payload, &snapshot); err != nil {
		return err
	}
	if snapshot.Run > 0 {
		var current int64
		if err = tx.QueryRow(ctx, "SELECT COALESCE("+currentFaceRun+",0)").Scan(&current); err != nil {
			return err
		}
		if current != snapshot.Run {
			return ErrFaceConflict
		}
	}
	for _, f := range snapshot.Faces {
		var visible bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM photo_faces f "+visibleFaceJoin+"WHERE f.id=$1)", f.ID).Scan(&visible); err != nil {
			return err
		}
		if !visible {
			return ErrFaceConflict
		}
		if _, err = tx.Exec(ctx, "DELETE FROM face_reviews WHERE face_id=$1 AND (decision='confirmed' OR person_id=$2 OR person_id=$3)", f.ID, f.Person, f.Target); err != nil {
			return err
		}
		if f.Person > 0 {
			if _, err = tx.Exec(ctx, "INSERT INTO face_reviews VALUES($1,$2,'confirmed')", f.ID, f.Person); err != nil {
				return err
			}
		}
		if f.TargetExcluded {
			if _, err = tx.Exec(ctx, "INSERT INTO face_reviews VALUES($1,$2,'excluded')", f.ID, f.Target); err != nil {
				return err
			}
		}
		if f.Ignored {
			_, err = tx.Exec(ctx, "INSERT INTO face_ignored VALUES($1) ON CONFLICT DO NOTHING", f.ID)
		} else {
			_, err = tx.Exec(ctx, "DELETE FROM face_ignored WHERE face_id=$1", f.ID)
		}
		if err != nil {
			return err
		}
		if f.Group > 0 {
			_, err = tx.Exec(ctx, "INSERT INTO face_groups VALUES($1,$2,$3,$4) ON CONFLICT(run_id,face_id) DO UPDATE SET group_id=EXCLUDED.group_id,similarity=EXCLUDED.similarity", snapshot.Run, f.ID, f.Group, f.GroupScore)
			if err != nil {
				return err
			}
		}
	}
	if snapshot.CreatedPerson > 0 {
		if _, err = tx.Exec(ctx, "DELETE FROM face_people WHERE id=$1 AND NOT EXISTS(SELECT 1 FROM face_reviews WHERE person_id=$1)", snapshot.CreatedPerson); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, "UPDATE face_review_edits SET undone=true WHERE id=$1", id)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *FaceService) UpdatePerson(ctx context.Context, id int64, name string, cover int64) error {
	name = strings.TrimSpace(name)
	if name != "" && !validPersonName(name) || cover < 0 || name == "" && cover == 0 {
		return ErrFaceInvalid
	}
	tag, err := s.db.Exec(ctx, `UPDATE face_people SET name=COALESCE(NULLIF($2,''),name),
		cover_face_id=COALESCE(NULLIF($3::bigint,0),cover_face_id) WHERE id=$1 AND ($3::bigint=0 OR
		EXISTS(SELECT 1 FROM face_reviews r JOIN photo_faces f ON f.id=r.face_id `+visibleFaceJoin+
		"WHERE r.person_id=$1 AND r.face_id=$3 AND r.decision='confirmed'))", id, name, cover)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

type PersonPhoto struct {
	ID      int64     `json:"id"`
	TakenAt time.Time `json:"-"`
	Date    string    `json:"taken_at"`
	URL     string    `json:"thumbnail_url"`
	Width   int32     `json:"width"`
	Height  int32     `json:"height"`
}

func (s *FaceService) PersonPhotos(ctx context.Context, people []int64, album int64, from, to, until time.Time, after int64) ([]PersonPhoto, error) {
	if len(people) == 0 || len(people) > 10 {
		return nil, ErrFaceInvalid
	}
	args := []any{people, len(people), album}
	where := `WHERE r.person_id=ANY($1::bigint[]) AND r.decision='confirmed'
        AND ($3::bigint=0 OR EXISTS(SELECT 1 FROM album_photos a JOIN albums al ON al.id=a.album_id WHERE a.album_id=$3 AND a.photo_id=p.id AND al.is_public))`
	// A bounded set of optional predicates keeps NULL handling out of the range comparisons.
	if !from.IsZero() {
		args = append(args, from)
		where += " AND p.taken_at >= $" + strconv.Itoa(len(args))
	}
	if !to.IsZero() {
		args = append(args, to)
		where += " AND p.taken_at < $" + strconv.Itoa(len(args))
	}
	if !until.IsZero() {
		args = append(args, until, after)
		where += " AND (" + faceTaken + ",p.id) < ($" + strconv.Itoa(len(args)-1) + ",$" + strconv.Itoa(len(args)) + ")"
	}
	rows, err := s.db.Query(ctx, "SELECT p.id,"+faceTaken+",p.taken_at IS NOT NULL,COALESCE(m.width,0),COALESCE(m.height,0) FROM photo_faces f "+visibleFaceJoin+
		"JOIN photos m ON m.id=p.id JOIN face_reviews r ON r.face_id=f.id "+where+
		" GROUP BY p.id,p.taken_at,m.width,m.height HAVING count(DISTINCT r.person_id)=$2 ORDER BY "+faceTaken+" DESC,p.id DESC LIMIT 49", args...)
	if err != nil {
		return nil, err
	}
	items := make([]PersonPhoto, 0, 49)
	for rows.Next() {
		var item PersonPhoto
		var timed bool
		if err = rows.Scan(&item.ID, &item.TakenAt, &timed, &item.Width, &item.Height); err != nil {
			rows.Close()
			return nil, err
		}
		if timed {
			item.Date = item.TakenAt.In(cstZone).Format(time.RFC3339)
		}
		item.URL = ThumbnailURL(item.ID)
		items = append(items, item)
	}
	return items, rows.Err()
}
