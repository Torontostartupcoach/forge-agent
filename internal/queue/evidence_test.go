package queue

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVerificationGateRejectsFakeSuccessAndInvalidEvidence(t *testing.T) {
	ctx := context.Background()
	repo, sha := fixture(t)
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	request := approved(t, store, repo, sha)
	request.Plan.Simulation = true
	request.Plan.VerifiedSimulation = true
	job, err := store.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	w, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Claim(ctx, w, 1, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkRunning(ctx, lease); err != nil {
		t.Fatal(err)
	}
	task, ordinal, err := store.BeginTask(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.TaskSucceeded(ctx, lease, task.ID, ordinal); !errors.Is(err, ErrConflict) {
		t.Fatalf("synthetic success bypassed verification: %v", err)
	}
	if err := store.Finish(ctx, lease, "completed", "", 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("premature completion: %v", err)
	}
	if err := store.MarkVerifying(ctx, lease); err != nil {
		t.Fatal(err)
	}
	checks := []CheckResult{{TaskID: task.ID, CommandHash: "bad", ExitCode: 0}}
	if err := store.RecordEvidence(ctx, lease, task.ID, ordinal, checks, strings.Repeat("a", 40), []byte("invalid"), nil); err == nil {
		t.Fatal("forged check accepted")
	}
	checks[0].CommandHash = CommandHash(task.Verify[0])
	if err := store.RecordEvidence(ctx, lease, task.ID, ordinal, checks, strings.Repeat("a", 40), []byte("invalid"), nil); err == nil {
		t.Fatal("bad pack accepted")
	}
	saved, err := store.Job(ctx, job.ID)
	if err != nil || saved.CurrentTask != 0 || saved.Checkpoint != "" {
		t.Fatal("invalid evidence advanced cursor")
	}
}
