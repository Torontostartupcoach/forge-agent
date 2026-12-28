package queue

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRemoteLanesFenceScopes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Keep Unix socket paths short on Darwin as well as Linux.
	sockets, err := os.MkdirTemp("/tmp", "forge-lanes-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	lanes := []Lane{{Socket: filepath.Join(sockets, "a.sock")}, {Socket: filepath.Join(sockets, "b.sock"), Model: "fixture/model"}}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- store.ServeLanes(ctx, lanes, 2, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, lane := range lanes {
		info, err := os.Stat(lane.Socket)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("unsafe lane socket")
		}
	}
	fake := NewRemote(lanes[0].Socket, "")
	live := NewRemote(lanes[1].Socket, "fixture/model")
	dir, sha := fixture(t)
	repo, err := store.Register(ctx, RegisterRequest{Source: dir, Ref: "refs/heads/main", Models: []string{"fixture/model"}})
	if err != nil {
		t.Fatal(err)
	}
	request := SubmitRequest{IdempotencyKey: "remote-fake", Plan: Plan{RepositoryID: repo.ID, BaseSHA: sha, Approved: true, Simulation: true, Model: "fixture/model", Budget: Budget{MaxAttempts: 2, MaxRequests: 4, MaxTokens: 100, MaxSeconds: 60}, Tasks: []Task{{ID: "test", Instructions: "fixture", Verify: [][]string{{"true"}}}}}}
	job, err := store.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	w1, err := fake.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := live.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.ClaimMode(ctx, w2, 99, time.Hour, "fixture/model"); !errors.Is(err, ErrNoJob) {
		t.Fatalf("live lane claimed fake job: %v", err)
	}
	lease, err := fake.ClaimMode(ctx, w1, 99, time.Hour, "")
	if err != nil || lease.Job.ID != job.ID {
		t.Fatalf("fake claim: %v", err)
	}
	if _, err := fake.RegisterWorker(ctx); !errors.Is(err, ErrConflict) {
		t.Fatalf("active lane replaced: %v", err)
	}
	forged := lease
	forged.Worker = w2
	if _, err := live.WorkerLogs(ctx, forged); !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-worker log access: %v", err)
	}
	if _, err := live.WorkerCheckpoint(ctx, forged); !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-worker checkpoint access: %v", err)
	}
	if err := live.MarkRunning(ctx, forged); !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-worker mutation: %v", err)
	}
	if err := fake.MarkRunning(ctx, lease); err != nil {
		t.Fatal(err)
	}
	task, ordinal, err := fake.BeginTask(ctx, lease)
	if err != nil || ordinal != 1 {
		t.Fatalf("begin: %v", err)
	}
	if err := fake.TaskSucceeded(ctx, lease, task.ID, ordinal); err != nil {
		t.Fatal(err)
	}
	if err := fake.Finish(ctx, lease, "completed", "success", 0); err != nil {
		t.Fatal(err)
	}
	completed, err := fake.WorkerJob(ctx, lease)
	if err != nil || completed.State != "completed" {
		t.Fatalf("result: %v", err)
	}
	if err := fake.MarkRunning(ctx, lease); !errors.Is(err, ErrConflict) {
		t.Fatalf("released lease still usable: %v", err)
	}
}

func TestContainerSourceRootRejectsExternalRepository(t *testing.T) {
	outside, _ := fixture(t)
	t.Setenv("FORGE_SOURCE_ROOT", t.TempDir())
	store, err := Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.Register(context.Background(), RegisterRequest{Source: outside, Ref: "refs/heads/main", Models: []string{"fixture/model"}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("outside repository accepted: %v", err)
	}
}

func TestRemoteExclusiveRegistrationRequiresLifetimeLock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sockets, err := os.MkdirTemp("/tmp", "forge-exclusive-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	socket := filepath.Join(sockets, "lane.sock")
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- store.ServeLanes(ctx, []Lane{{Socket: socket, Model: "opencode/test-free", AutoRecover: true}}, 1, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	remote := NewRemote(socket, "opencode/test-free")
	remote.Exclusive = true
	if _, err = remote.RegisterWorker(ctx); !errors.Is(err, ErrConflict) {
		t.Fatalf("unlocked worker registered: %v", err)
	}
	lock, err := os.Open(socket + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	first, err := remote.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	contender, err := os.Open(socket + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Close()
	if err = syscall.Flock(int(contender.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		t.Fatal("two worker lifetime locks active")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(contender.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	second, err := remote.RegisterWorker(ctx)
	if err != nil || first.ID == second.ID {
		t.Fatalf("lane did not rotate: %v", err)
	}
	if _, err = remote.ClaimMode(ctx, first, 1, time.Second, "opencode/test-free"); !errors.Is(err, ErrConflict) {
		t.Fatalf("old credential accepted: %v", err)
	}
}
