package queue

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLiveApprovalBudgetAndUnknownUsage(t *testing.T) {
	ctx := context.Background()
	repo, sha := fixture(t)
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	request := approved(t, store, repo, sha)
	request.Plan.LiveExecution = true
	request.Plan.Budget.MaxRequests = 2
	request.Plan.Budget.MaxTokens = 100
	request.Plan.Budget.MaxSpendMicros = 0
	job, err := store.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	w, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, w, 1, time.Second); !errors.Is(err, ErrNoJob) {
		t.Fatal("fake claimed live work")
	}
	if _, err := store.ClaimMode(ctx, w, 1, time.Second, "wrong/model"); !errors.Is(err, ErrNoJob) {
		t.Fatal("wrong route claimed job")
	}
	lease, err := store.ClaimMode(ctx, w, 1, 30*time.Second, request.Plan.Model)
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
	if _, err := store.ReserveModelRequest(ctx, lease, task.ID, ordinal, 40, 1, "fixture"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatal("zero-spend cap bypassed")
	}
	first, err := store.ReserveModelRequest(ctx, lease, task.ID, ordinal, 60, 0, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReserveModelRequest(ctx, lease, task.ID, ordinal, 60, 0, "fixture"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatal("parallel token reservation bypassed")
	}
	if err := store.SettleModelRequest(ctx, lease, first, "complete", 10, 5, 0); err != nil {
		t.Fatal(err)
	}
	second, err := store.ReserveModelRequest(ctx, lease, task.ID, ordinal, 60, 0, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SettleModelRequest(ctx, lease, second, "unknown", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReserveModelRequest(ctx, lease, task.ID, ordinal, 1, 0, "fixture"); !errors.Is(err, ErrUsageUnknown) {
		t.Fatalf("unknown usage bypassed: %v", err)
	}
	if err := store.Finish(ctx, lease, "retry_wait", "transient", time.Second); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Job(ctx, job.ID)
	if err != nil || saved.State != "blocked" || saved.ErrorClass != "usage_unknown" {
		t.Fatalf("unknown usage failed open: %+v %v", saved, err)
	}
	usage, err := store.ModelUsage(ctx, job.ID)
	if err != nil || usage.Known || usage.Tokens != 15 || usage.ReservedTokens != 60 {
		t.Fatalf("incorrect usage %+v %v", usage, err)
	}
}
