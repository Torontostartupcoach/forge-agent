package queue

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestClaimFencingRecoveryAndPause(t *testing.T) {
	ctx := context.Background()
	dir, sha := fixture(t)
	data := t.TempDir()
	store, err := Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	request := approved(t, store, dir, sha)
	request.Plan.Simulation = true
	request.Priority = 10
	first, err := store.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	request.IdempotencyKey = "second"
	request.Priority = 0
	if _, err := store.Submit(ctx, request); err != nil {
		t.Fatal(err)
	}
	request.IdempotencyKey = "live"
	request.Plan.Simulation = false
	if _, err := store.Submit(ctx, request); err != nil {
		t.Fatal(err)
	}
	worker, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	competitor, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, worker, 2, time.Second); !errors.Is(err, ErrNoJob) {
		t.Fatalf("paused queue claim: %v", err)
	}
	if err := store.SetPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	lease, err := store.Claim(ctx, worker, 2, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Job.ID != first.ID {
		t.Fatal("unexpected claim")
	}
	if _, err := store.Claim(ctx, competitor, 2, time.Second); !errors.Is(err, ErrNoJob) {
		t.Fatalf("same repository double claim: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := store.Expire(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Heartbeat(ctx, lease, time.Second); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale heartbeat: %v", err)
	}
	if _, err := store.Claim(ctx, competitor, 2, time.Second); !errors.Is(err, ErrNoJob) {
		t.Fatalf("expired lease allowed duplicate: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	saved, err := store.Job(ctx, first.ID)
	if err != nil || saved.State != "blocked" {
		t.Fatalf("restart state: %+v %v", saved, err)
	}
	if _, err := store.Recover(ctx, first.ID, false); err == nil {
		t.Fatal("unconfirmed recovery")
	}
	if _, err := store.Recover(ctx, first.ID, true); err != nil {
		t.Fatal(err)
	}
	replacement, err := store.Claim(ctx, competitor, 2, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Job.ID != first.ID || replacement.Generation <= lease.Generation {
		t.Fatal("generation did not advance")
	}
	if err := store.MarkRunning(ctx, lease); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale generation advanced: %v", err)
	}
	impostor := replacement
	impostor.Worker.credential = "incorrect"
	if err := store.MarkRunning(ctx, impostor); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong credential: %v", err)
	}
}

func TestMigrationOneToThree(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(data, "forge.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO repositories(id,identity,source,ref,models_json,enabled,created_at) VALUES(?,?,?,?,?,1,?)", "old", "old", "/fixture", "refs/heads/main", `["fixture/model"]`, now()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatalf("schema version %d %v", version, err)
	}
	if _, err := store.RegisterWorker(ctx); err != nil {
		t.Fatal(err)
	}
	if old, err := store.Repository(ctx, "old"); err != nil || old.ID != "old" {
		t.Fatalf("migration lost registration: %v", err)
	}
}
