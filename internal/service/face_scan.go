package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const faceModel = "yunet-2023mar-sface-2021dec-1080-v1"
const faceScanLock = 76840215
const maxFaceInput = 12 << 20

var (
	ErrFaceConflict = errors.New("face data changed")
	ErrFaceInvalid  = errors.New("invalid face request")
	ErrFaceOffline  = errors.New("face worker unavailable")
)

type FaceService struct {
	db         *pgxpool.Pool
	redis      *redis.Client
	thumbnails string
	worker     string
	client     *http.Client
	cropSlots  chan struct{}
}

func NewFaceService(db *pgxpool.Pool, cache *redis.Client, thumbnails, worker string) *FaceService {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &FaceService{db: db, redis: cache, thumbnails: thumbnails, worker: strings.TrimRight(worker, "/"), client: client, cropSlots: make(chan struct{}, 2)}
}

type FaceRun struct {
	ID           int64     `json:"id"`
	Status       string    `json:"status"`
	ResumeStatus string    `json:"resume_status"`
	Total        int       `json:"total"`
	Done         int       `json:"done"`
	Detected     int       `json:"detected"`
	Failures     int       `json:"failures"`
	Seconds      float64   `json:"seconds"`
	CreatedAt    time.Time `json:"created_at"`
	Error        string    `json:"error,omitempty"`
}

const faceRunFields = "r.id,r.status,COALESCE(r.resume_status,''),r.total,r.done,r.detected,(SELECT count(*) FROM face_scan_items i WHERE i.run_id=r.id AND i.error IS NOT NULL),r.scan_seconds,r.created_at,COALESCE(r.error,'')"

func readFaceRun(row pgx.Row) (*FaceRun, error) {
	var result FaceRun
	err := row.Scan(&result.ID, &result.Status, &result.ResumeStatus, &result.Total, &result.Done, &result.Detected, &result.Failures, &result.Seconds, &result.CreatedAt, &result.Error)
	return &result, err
}

func faceRunKey(id int64) string { return fmt.Sprintf("faces:run:%d:progress", id) }

func (s *FaceService) publishProgress(ctx context.Context, id int64) {
	if s.redis == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	run, err := readFaceRun(s.db.QueryRow(ctx, "SELECT "+faceRunFields+" FROM face_runs r WHERE r.id=$1", id))
	if err != nil {
		return
	}
	if data, err := json.Marshal(run); err == nil {
		_ = s.redis.Set(ctx, faceRunKey(id), data, time.Hour).Err()
	}
}

func (s *FaceService) Dashboard(ctx context.Context) (int, *FaceRun, bool, error) {
	var total int
	if err := s.db.QueryRow(ctx, "SELECT count(*) FROM face_public_photos").Scan(&total); err != nil {
		return 0, nil, false, err
	}
	// Load the latest identity and heartbeat from PostgreSQL before using the cache.
	var id int64
	var status string
	var done int
	err := s.db.QueryRow(ctx, "SELECT id,status,done FROM face_runs ORDER BY id DESC LIMIT 1").Scan(&id, &status, &done)
	if errors.Is(err, pgx.ErrNoRows) {
		return total, nil, s.Online(ctx), nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	if s.redis != nil && (status == "scanning" || status == "clustering") {
		cacheCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
		data, err := s.redis.Get(cacheCtx, faceRunKey(id)).Bytes()
		cancel()
		var cached FaceRun
		if err == nil && json.Unmarshal(data, &cached) == nil && cached.ID == id && cached.Status == status && cached.Done == done {
			return total, &cached, s.Online(ctx), nil
		}
	}
	run, err := readFaceRun(s.db.QueryRow(ctx, "SELECT "+faceRunFields+" FROM face_runs r WHERE r.id=$1", id))
	return total, run, s.Online(ctx), err
}

func (s *FaceService) Online(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	return s.request(ctx, http.MethodGet, "/healthz", nil, nil) == nil
}

func (s *FaceService) StartScan(ctx context.Context, retry int64, clusterOnly bool) (int64, error) {
	if !s.Online(ctx) {
		return 0, ErrFaceOffline
	}
	if retry < 0 || (retry > 0 && clusterOnly) {
		return 0, ErrFaceInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	phase := "scanning"
	if clusterOnly {
		phase = "clustering"
	}
	var id int64
	err = tx.QueryRow(ctx, "INSERT INTO face_runs(status,model) VALUES($1,$2) RETURNING id", phase, faceModel).Scan(&id)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return 0, ErrFaceConflict
	}
	if err != nil {
		return 0, err
	}
	if !clusterOnly {
		tag, err := tx.Exec(ctx, `INSERT INTO face_scan_items(run_id,photo_id)
			SELECT $1,p.id FROM face_public_photos p
			LEFT JOIN face_photo_results f ON f.photo_id=p.id AND f.source_hash=p.file_hash AND f.model=$2
			WHERE f.photo_id IS NULL AND ($3::bigint=0 OR EXISTS
				(SELECT 1 FROM face_scan_items i WHERE i.run_id=$3 AND i.photo_id=p.id AND i.error IS NOT NULL))`, id, faceModel, retry)
		if err != nil {
			return 0, err
		}
		if retry > 0 && tag.RowsAffected() == 0 {
			return 0, ErrFaceConflict
		}
		if _, err = tx.Exec(ctx, "UPDATE face_runs SET total=$2 WHERE id=$1", id, tag.RowsAffected()); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit(ctx)
}

func (s *FaceService) ControlScan(ctx context.Context, id int64, action string) error {
	var statement string
	switch action {
	case "pause":
		statement = "UPDATE face_runs SET resume_status=status,status='paused',updated_at=now() WHERE id=$1 AND status IN ('scanning','clustering')"
	case "resume":
		if !s.Online(ctx) {
			return ErrFaceOffline
		}
		statement = "UPDATE face_runs SET status=resume_status,resume_status=NULL,updated_at=now() WHERE id=$1 AND status='paused'"
	default:
		return ErrFaceInvalid
	}
	tag, err := s.db.Exec(ctx, statement, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrFaceConflict
	}
	return err
}

type FaceFailure struct {
	PhotoID int64  `json:"photo_id"`
	Error   string `json:"error"`
}

func (s *FaceService) Failures(ctx context.Context, id, after int64) ([]FaceFailure, error) {
	rows, err := s.db.Query(ctx, `SELECT i.photo_id,i.error FROM face_scan_items i
		JOIN face_public_photos p ON p.id=i.photo_id
		WHERE i.run_id=$1 AND i.error IS NOT NULL AND i.photo_id>$2 ORDER BY i.photo_id LIMIT 50`, id, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[FaceFailure])
}

func (s *FaceService) RunWorker(ctx context.Context) {
	delay := time.NewTimer(0)
	defer delay.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-delay.C:
		}
		worked, err := s.workerStep(ctx)
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrFaceOffline) && !errors.Is(err, ErrFaceConflict) {
			log.Printf("faces: job step failed (%T)", err)
		}
		interval := 3 * time.Second
		if worked && err == nil {
			interval = 40 * time.Millisecond
		}
		delay.Reset(interval)
	}
}

func (s *FaceService) workerStep(ctx context.Context) (bool, error) {
	var id int64
	var phase string
	err := s.db.QueryRow(ctx, `SELECT id,status FROM face_runs WHERE status IN ('scanning','clustering') AND model=$1 LIMIT 1`, faceModel).Scan(&id, &phase)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	var locked bool
	err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", int64(faceScanLock)).Scan(&locked)
	if err != nil || !locked {
		return false, err
	}
	defer func() {
		release, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := conn.Exec(release, "SELECT pg_advisory_unlock($1)", int64(faceScanLock)); err != nil {
			_ = conn.Conn().Close(release)
		}
	}()
	if err := conn.QueryRow(ctx, "SELECT status FROM face_runs WHERE id=$1", id).Scan(&phase); err != nil {
		return false, err
	}
	if phase != "scanning" && phase != "clustering" {
		return false, nil
	}
	if phase == "clustering" {
		if err := s.cluster(ctx, conn, id); err != nil {
			return false, err
		}
	} else if err := s.scanPhoto(ctx, conn, id); err != nil {
		return false, err
	}
	s.publishProgress(ctx, id)
	return true, nil
}

type faceDetection struct {
	X      float32   `json:"x"`
	Y      float32   `json:"y"`
	W      float32   `json:"w"`
	H      float32   `json:"h"`
	Size   float32   `json:"size"`
	Score  float32   `json:"score"`
	Vector []float32 `json:"vector"`
}

func (s *FaceService) thumbnail(id int64) ([]byte, error) {
	f, err := os.Open(filepath.Join(s.thumbnails, strconv.FormatInt(id, 10)+".webp"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFaceInput+1))
	if len(data) > maxFaceInput {
		return nil, ErrFaceInvalid
	}
	return data, err
}

func (s *FaceService) scanPhoto(ctx context.Context, conn *pgxpool.Conn, id int64) error {
	start := time.Now()
	var photo int64
	var hash *string
	err := conn.QueryRow(ctx, `SELECT i.photo_id,p.file_hash FROM face_scan_items i
		JOIN face_runs r ON r.id=i.run_id AND r.status='scanning'
		LEFT JOIN face_public_photos p ON p.id=i.photo_id
		WHERE i.run_id=$1 AND i.error IS NULL ORDER BY i.photo_id LIMIT 1`, id).Scan(&photo, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		_, err = conn.Exec(ctx, "UPDATE face_runs SET status='clustering',total=done,updated_at=now() WHERE id=$1 AND status='scanning'", id)
		return err
	}
	if err != nil {
		return err
	}
	var detections []faceDetection
	var message string
	if hash != nil {
		data, err := s.thumbnail(photo)
		if err != nil {
			message = "缩略图缺失或无法读取"
		} else {
			call, cancel := context.WithTimeout(ctx, 90*time.Second)
			err = s.request(call, http.MethodPost, "/detect", data, &detections)
			cancel()
			if errors.Is(err, ErrFaceOffline) {
				return err
			}
			if err != nil || !validFaceDetections(detections) {
				message = "缩略图检测失败"
			}
		}
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status string
	if err = tx.QueryRow(ctx, "SELECT status FROM face_runs WHERE id=$1 FOR UPDATE", id).Scan(&status); err != nil {
		return err
	}
	if status != "scanning" {
		return ErrFaceConflict
	}
	if hash != nil {
		var eligible bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM face_public_photos WHERE id=$1 AND file_hash=$2)", photo, *hash).Scan(&eligible); err != nil {
			return err
		}
		if !eligible {
			hash = nil
			message = ""
		}
	}
	count := 0
	if hash != nil && message == "" {
		for slot, f := range detections {
			vector, err := json.Marshal(f.Vector)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO photo_faces(photo_id,source_hash,model,slot,x,y,w,h,face_pixels,confidence,embedding)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::vector)
				ON CONFLICT(photo_id,model,source_hash,slot) DO NOTHING`, photo, *hash, faceModel, slot, f.X, f.Y, f.W, f.H, f.Size, f.Score, string(vector))
			if err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO face_photo_results VALUES($1,$2,$3)
			ON CONFLICT(photo_id) DO UPDATE SET source_hash=EXCLUDED.source_hash,model=EXCLUDED.model`, photo, *hash, faceModel)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "DELETE FROM face_scan_items WHERE photo_id=$1 AND run_id<$2 AND error IS NOT NULL", photo, id); err != nil {
			return err
		}
		count = len(detections)
	}
	if message == "" {
		_, err = tx.Exec(ctx, "DELETE FROM face_scan_items WHERE run_id=$1 AND photo_id=$2", id, photo)
	} else {
		_, err = tx.Exec(ctx, "UPDATE face_scan_items SET error=$3 WHERE run_id=$1 AND photo_id=$2", id, photo, message)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE face_runs SET done=done+1,detected=detected+$2,scan_seconds=scan_seconds+$3,updated_at=now() WHERE id=$1", id, count, time.Since(start).Seconds())
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func validFaceDetections(faces []faceDetection) bool {
	if len(faces) > 512 {
		return false
	}
	for _, f := range faces {
		if len(f.Vector) != 128 || !(f.X >= 0 && f.Y >= 0 && f.W > 0 && f.H > 0 && f.X+f.W <= 1.0001 && f.Y+f.H <= 1.0001 && f.Size > 0 && f.Size <= 2048 && f.Score >= 0 && f.Score <= 1) {
			return false
		}
		var norm float64
		for _, v := range f.Vector {
			norm += float64(v) * float64(v)
		}
		if math.Abs(norm-1) > .01 || math.IsNaN(norm) {
			return false
		}
	}
	return true
}

type faceGroupMatch struct {
	Face  int64   `json:"face_id"`
	Group int64   `json:"group_id"`
	Score float32 `json:"score"`
}

func (s *FaceService) cluster(ctx context.Context, conn *pgxpool.Conn, run int64) error {
	rows, err := conn.Query(ctx, `SELECT f.id,f.photo_id,f.face_pixels,f.embedding::text FROM photo_faces f
		JOIN face_public_photos p ON p.id=f.photo_id AND p.file_hash=f.source_hash
		WHERE f.model=$1 ORDER BY f.id LIMIT 250001`, faceModel)
	if err != nil {
		return err
	}
	defer rows.Close()
	var payload bytes.Buffer
	ids := map[int64]bool{}
	for rows.Next() {
		var id, photo int64
		var size float32
		var value string
		if err = rows.Scan(&id, &photo, &size, &value); err != nil {
			return err
		}
		if len(ids) == 250000 {
			rows.Close()
			return s.failRun(ctx, conn, run, "当前人脸数量超过单次聚类容量")
		}
		var v []float32
		if err = json.Unmarshal([]byte(value), &v); err != nil {
			return err
		}
		if len(v) != 128 {
			return ErrFaceInvalid
		}
		ids[id] = true
		for _, field := range []any{id, photo, size, v} {
			if err = binary.Write(&payload, binary.LittleEndian, field); err != nil {
				return err
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var groups []faceGroupMatch
	call, cancel := context.WithTimeout(ctx, 12*time.Minute)
	err = s.request(call, http.MethodPost, "/cluster", payload.Bytes(), &groups)
	timedOut := errors.Is(call.Err(), context.DeadlineExceeded)
	cancel()
	if timedOut {
		return s.failRun(ctx, conn, run, "聚类计算超时，请稍后重新聚类")
	}
	if errors.Is(err, ErrFaceOffline) {
		return err
	}
	if err != nil {
		return s.failRun(ctx, conn, run, "聚类计算失败，请检查推理服务后重新聚类")
	}
	records := make([][]any, 0, len(groups))
	for _, match := range groups {
		if !ids[match.Face] || !ids[match.Group] || !(match.Score >= -1 && match.Score <= 1) {
			return s.failRun(ctx, conn, run, "聚类结果校验失败")
		}
		records = append(records, []any{run, match.Face, match.Group, match.Score})
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(faceEditLock)); err != nil {
		return err
	}
	var phase string
	if err = tx.QueryRow(ctx, "SELECT status FROM face_runs WHERE id=$1 FOR UPDATE", run).Scan(&phase); err != nil {
		return err
	}
	if phase != "clustering" {
		return ErrFaceConflict
	}
	if len(records) > 0 {
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"face_groups"}, []string{"run_id", "face_id", "group_id", "similarity"}, pgx.CopyFromRows(records))
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return ErrFaceConflict
			}
			return err
		}
	}
	if _, err = tx.Exec(ctx, "DELETE FROM face_groups WHERE run_id<$1", run); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE face_runs SET status='completed',updated_at=now() WHERE id=$1", run); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM face_runs r WHERE r.id<$1 AND r.updated_at < now()-interval '30 days'
        AND r.status IN ('completed','failed') AND NOT EXISTS(SELECT 1 FROM face_scan_items i WHERE i.run_id=r.id)`, run); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM face_review_edits WHERE created_at < now()-interval '30 days'"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *FaceService) failRun(ctx context.Context, conn *pgxpool.Conn, run int64, message string) error {
	_, err := conn.Exec(ctx, "UPDATE face_runs SET status='failed',error=$2,updated_at=now() WHERE id=$1 AND status='clustering'", run, message)
	return err
}

func (s *FaceService) request(ctx context.Context, method, path string, data []byte, result any) error {
	if s.worker == "" {
		return ErrFaceOffline
	}
	req, err := http.NewRequestWithContext(ctx, method, s.worker+path, bytes.NewReader(data))
	if err != nil {
		return ErrFaceOffline
	}
	res, err := s.client.Do(req)
	if err != nil {
		return ErrFaceOffline
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusServiceUnavailable {
		return ErrFaceOffline
	}
	if res.StatusCode != http.StatusOK {
		return ErrFaceInvalid
	}
	var body struct {
		Model string          `json:"model"`
		Items json.RawMessage `json:"items"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 20<<20)).Decode(&body); err != nil {
		return ErrFaceInvalid
	}
	if body.Model != faceModel {
		return ErrFaceOffline
	}
	if result != nil {
		return json.Unmarshal(body.Items, result)
	}
	return nil
}
