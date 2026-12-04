package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFacesDisposableDatabase(t *testing.T) {
	if os.Getenv("SHUTTERSEEK_FACES_FIXTURE") != "1" {
		t.Skip("requires the disposable faces PostgreSQL fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, "postgres://postgres@127.0.0.1:55463/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var name, tag string
	err = db.QueryRow(ctx, "SELECT current_database(),current_setting('cluster_name')").Scan(&name, &tag)
	if err != nil || name != "postgres" || tag != "shutterseek_faces_fixture" {
		t.Fatal("fixture server marker missing")
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE ROLE photo_user LOGIN;
	CREATE EXTENSION vector;
	CREATE TABLE photos(id bigint PRIMARY KEY,file_hash text NOT NULL,taken_at timestamptz,width integer,height integer);
	CREATE TABLE albums(id bigint PRIMARY KEY,is_public bool NOT NULL);
	CREATE TABLE album_photos(album_id bigint REFERENCES albums,photo_id bigint REFERENCES photos);
	INSERT INTO photos SELECT i,'hash-'||i,'2026-12-04 11:00:00+08',64,64 FROM generate_series(1,5) i;
	INSERT INTO albums VALUES(1,true),(2,true),(3,false);
	INSERT INTO album_photos VALUES(1,1),(2,1),(1,2),(2,3),(3,4),(2,5);
 GRANT SELECT ON photos,albums,album_photos TO photo_user;`)
	sql, err := os.ReadFile("../../scripts/sql/faces-v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(sql))
	exec(string(sql))
	applicationDB, err := pgxpool.New(ctx, "postgres://photo_user@127.0.0.1:55463/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer applicationDB.Close()

	v := make([]float32, 128)
	v[0] = 1
	detectCalls := 0
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := map[string]any{"model": faceModel}
		switch r.URL.Path {
		case "/detect":
			detectCalls++
			if detectCalls == 2 {
				result["items"] = []faceDetection{}
			} else {
				result["items"] = []faceDetection{{X: .2, Y: .2, W: .5, H: .5, Size: 48, Score: .9, Vector: v}}
			}
		case "/cluster":
			data, _ := io.ReadAll(r.Body)
			if len(data)%532 != 0 {
				t.Error("invalid binary feature payload")
			}
			var ids []int64
			for i := 0; i < len(data); i += 532 {
				var id int64
				for j := 0; j < 8; j++ {
					id |= int64(data[i+j]) << (8 * j)
				}
				ids = append(ids, id)
			}
			groups := make([]faceGroupMatch, 0, len(ids))
			for _, id := range ids {
				groups = append(groups, faceGroupMatch{Face: id, Group: ids[0], Score: 1})
			}
			result["items"] = groups
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer worker.Close()
	dir := t.TempDir()
	for _, id := range []int{1, 2, 3, 4} {
		image, _ := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4TBcAAAAvP8APAAdQmMIUpv8BICH8f69F9D/1AwA=")
		if err = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.webp", id)), image, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := NewFaceService(applicationDB, nil, dir, worker.URL)
	id, err := s.StartScan(ctx, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.StartScan(ctx, 0, false); !errors.Is(err, ErrFaceConflict) {
		t.Fatalf("second scan %v", err)
	}
	step := func(s *FaceService) {
		t.Helper()
		if worked, err := s.workerStep(ctx); err != nil || !worked {
			t.Fatalf("worker step %t %v", worked, err)
		}
	}
	step(s)
	if err = s.ControlScan(ctx, id, "pause"); err != nil {
		t.Fatal(err)
	}
	if worked, err := s.workerStep(ctx); worked || err != nil {
		t.Fatalf("paused %t %v", worked, err)
	}
	// A fresh service must resume from the persisted queue.
	s = NewFaceService(applicationDB, nil, dir, worker.URL)
	if err = s.ControlScan(ctx, id, "resume"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		step(s)
	}
	total, run, online, err := s.Dashboard(ctx)
	if err != nil || !online || total != 4 || run.Status != "completed" || run.Done != 4 || run.Detected != 2 || run.Failures != 1 || detectCalls != 3 {
		t.Fatalf("unexpected dashboard: %d %+v %t %v; calls=%d", total, run, online, err, detectCalls)
	}
	failed, err := s.Failures(ctx, id, 0)
	if err != nil || len(failed) != 1 || failed[0].PhotoID != 5 {
		t.Fatalf("failures: %+v %v", failed, err)
	}
	groups, err := s.Cards(ctx, "groups", 0)
	if err != nil || len(groups.Items) != 1 || groups.Items[0].Count != 2 {
		t.Fatalf("groups: %+v %v", groups, err)
	}
	card := groups.Items[0]
	faces, err := s.Boxes(ctx, "group", card.ID, groups.Run, 0)
	if err != nil || len(faces) != 2 {
		t.Fatalf("faces: %+v %v", faces, err)
	}
	ids := []int64{faces[0].ID, faces[1].ID}
	edit, err := s.Review(ctx, 42, FaceReviewRequest{Action: "confirm", IDs: ids, Name: "外婆", Run: groups.Run, Group: card.ID})
	if err != nil {
		t.Fatal(err)
	}
	people, err := s.Cards(ctx, "people", 0)
	if err != nil || len(people.Items) != 1 || people.Items[0].Name != "外婆" || people.Items[0].Count != 2 {
		t.Fatalf("people: %+v %v", people, err)
	}
	if err = s.Undo(ctx, 42, edit); err != nil {
		t.Fatal(err)
	}
	_, err = s.Review(ctx, 42, FaceReviewRequest{Action: "confirm", IDs: ids, Name: "外婆", Run: groups.Run, Group: card.ID})
	if err != nil {
		t.Fatal(err)
	}
	people, err = s.Cards(ctx, "people", 0)
	if err != nil || len(people.Items) != 1 {
		t.Fatalf("people: %+v %v", people, err)
	}
	person := people.Items[0].ID
	if err = s.UpdatePerson(ctx, person, "外婆", ids[0]); err != nil {
		t.Fatal(err)
	}
	if crop, err := s.Crop(ctx, ids[0]); err != nil || len(crop) < 10 {
		t.Fatalf("crop: %d %v", len(crop), err)
	}
	filtered, err := s.PersonPhotos(ctx, []int64{person}, 1, time.Time{}, time.Time{}, time.Time{}, 0)
	if err != nil || len(filtered) != 1 || filtered[0].ID != 1 {
		t.Fatalf("person results: %+v %v", filtered, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "5.webp"), []byte("fake worker input"), 0600); err != nil {
		t.Fatal(err)
	}
	retry, err := s.StartScan(ctx, id, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		step(s)
	}
	_, current, _, err := s.Dashboard(ctx)
	if err != nil || current.ID != retry || current.Total != 1 || current.Done != 1 || current.Failures != 0 {
		t.Fatalf("retry: %+v %v", current, err)
	}
	if _, err = s.Review(ctx, 42, FaceReviewRequest{Action: "remove", IDs: ids, Run: groups.Run, Group: card.ID}); !errors.Is(err, ErrFaceConflict) {
		t.Fatalf("stale group: %v", err)
	}
	exec("UPDATE albums SET is_public=false WHERE id=2")
	if _, err = s.Crop(ctx, ids[1]); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revoked crop: %v", err)
	}
	if _, err = s.Review(ctx, 42, FaceReviewRequest{Action: "confirm", IDs: []int64{ids[1]}, Name: "无权新增", ExpectedPerson: person}); !errors.Is(err, ErrFaceConflict) {
		t.Fatalf("revoked review: %v", err)
	}
	filtered, err = s.PersonPhotos(ctx, []int64{person}, 0, time.Time{}, time.Time{}, time.Time{}, 0)
	if err != nil || len(filtered) != 1 || filtered[0].ID != 1 {
		t.Fatalf("revoked person results: %+v %v", filtered, err)
	}
}
