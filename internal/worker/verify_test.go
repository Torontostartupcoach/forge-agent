package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

func verifiedJob(t *testing.T, store *queue.Store, repo, sha, key string, tasks []queue.Task) queue.Job {
	t.Helper()
	ctx := context.Background()
	registered, err := store.Register(ctx, queue.RegisterRequest{Source: repo, Ref: "refs/heads/main", Models: []string{"fixture/model"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range tasks {
		tasks[i].Instructions = "synthetic approved fixture"
	}
	job, err := store.Submit(ctx, queue.SubmitRequest{IdempotencyKey: key, Plan: queue.Plan{RepositoryID: registered.ID, BaseSHA: sha, Approved: true, Simulation: true, VerifiedSimulation: true, Model: "fixture/model", Budget: queue.Budget{MaxAttempts: 2, MaxRequests: 10, MaxTokens: 100, MaxSeconds: 30}, Tasks: tasks}})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

type observedRepair struct{ retries chan TaskAttempt }

func (o observedRepair) Execute(ctx context.Context, repo string, attempt TaskAttempt, emit func(string)) Result {
	if attempt.Ordinal > 1 {
		o.retries <- attempt
	}
	return (Fake{}).Execute(ctx, repo, attempt, emit)
}
func TestVerifiedNativeRepairAndProof(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repo, sha := testRepo(t)
	bad := "bad\n"
	job := verifiedJob(t, store, repo, sha, "verified", []queue.Task{
		{ID: "first", FakeWrite: &queue.FakeWrite{Path: "one.txt", Content: "first\n"}, Verify: [][]string{{"sh", "-c", "test \"$(cat one.txt)\" = first"}}},
		{ID: "second", FakeWrite: &queue.FakeWrite{Path: "two.txt", Content: "good\n", FirstContent: &bad}, Verify: [][]string{{"sh", "-c", "printf 'token=fixture-sensitive-value\\n'; test \"$(cat two.txt)\" = good"}}},
	})
	observed := observedRepair{retries: make(chan TaskAttempt, 2)}
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 1, Executor: observed}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("scheduler: %v", err)
		}
	}()
	result := awaitState(t, store, job.ID, "completed")
	select {
	case retry := <-observed.retries:
		if retry.Previous == nil || retry.Previous.Classification != "verification_failed" || len(retry.PreviousChecks) != 2 || retry.PreviousChecks[1].ExitCode == 0 {
			t.Fatal("retry lacked prior failure evidence")
		}
	default:
		t.Fatal("repair attempt missing")
	}
	if result.CurrentTask != 2 || result.AttemptCount != 3 || result.Checkpoint == sha {
		t.Fatalf("unexpected verified state: %+v", result)
	}
	proof, err := store.Proof(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !proof.Packet.Complete || proof.Packet.ResultSHA != result.Checkpoint || proof.Packet.BaseSHA != sha || len(proof.Packet.Evidence) != 3 || proof.ArtifactHash == "" {
		t.Fatalf("invalid proof: %+v", proof)
	}
	logs, err := store.Logs(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs.Evidence) != 3 || logs.Evidence[1].Passed || !logs.Evidence[2].Final || len(logs.Evidence[2].Checks) != 2 {
		t.Fatalf("repair or final verification missing: %+v", logs)
	}
	if logs.Evidence[1].Checks[1].ExitCode == 0 || strings.Contains(logs.Evidence[1].Checks[1].Output, "fixture-sensitive-value") {
		t.Fatal("failure evidence or redaction missing")
	}
	if logs.Evidence[0].Generation == logs.Evidence[2].Generation {
		t.Fatal("retry did not restore fresh generation")
	}
	diff, err := store.Artifact(ctx, job.ID, proof.Packet.Evidence[2].DiffHash)
	if err != nil || !strings.Contains(string(diff), "one.txt") || !strings.Contains(string(diff), "two.txt") || !strings.Contains(string(diff), "+good") {
		t.Fatalf("missing cumulative diff: %v", err)
	}
	if _, err := store.Artifact(ctx, strings.Repeat("a", 64), proof.Packet.Evidence[2].DiffHash); !errors.Is(err, queue.ErrNotFound) {
		t.Fatal("artifact escaped job ownership")
	}
	if _, err := os.Stat(filepath.Join(repo, "one.txt")); !os.IsNotExist(err) {
		t.Fatal("original source changed")
	}
	// Corrupt a referenced file and prove retrieval does not report a valid packet.
	path := filepath.Join(data, "evidence", job.ID, proof.Packet.Evidence[2].EvidenceHash)
	if err := os.WriteFile(path, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Proof(ctx, job.ID); err == nil {
		t.Fatal("corrupted proof accepted")
	}
}

func TestFalseSuccessBlocksAfterBoundedVerificationFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repo, sha := testRepo(t)
	job := verifiedJob(t, store, repo, sha, "false-success", []queue.Task{{ID: "impossible", Verify: [][]string{{"sh", "-c", "exit 1"}}}})
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 1, Executor: Fake{}}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("scheduler: %v", err)
		}
	}()
	result := awaitState(t, store, job.ID, "blocked")
	if result.AttemptCount != 2 || result.CurrentTask != 0 || result.ErrorClass != "budget_exhausted" || result.Checkpoint != "" {
		t.Fatalf("false success advanced: %+v", result)
	}
	proof, err := store.Proof(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if proof.Packet.Complete || proof.ArtifactHash == "" || len(proof.Packet.Evidence) != 2 || proof.Packet.ResultSHA != sha {
		t.Fatalf("blocked proof: %+v", proof)
	}
}

func TestCheckpointRestoreAfterProcessRestart(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	repo, sha := testRepo(t)
	job := verifiedJob(t, store, repo, sha, "resume", []queue.Task{
		{ID: "first", FakeWrite: &queue.FakeWrite{Path: "resume.txt", Content: "persisted\n"}, Verify: [][]string{{"sh", "-c", "test \"$(cat resume.txt)\" = persisted"}}},
		{ID: "last", Verify: [][]string{{"sh", "-c", "test -f resume.txt"}}},
	})
	// Execute precisely the first group, persist its verified checkpoint,
	// then emulate a controller crash before the second group's attempt.
	w, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Claim(ctx, w, 1, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	checkoutPath, err := checkout(ctx, data, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkRunning(ctx, lease); err != nil {
		t.Fatal(err)
	}
	task, ord, err := store.BeginTask(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if (Fake{}).Execute(ctx, checkoutPath, TaskAttempt{Task: task, Ordinal: ord}, func(string) {}).Class != "success" {
		t.Fatal("fake failed")
	}
	if err := store.MarkVerifying(ctx, lease); err != nil {
		t.Fatal(err)
	}
	evidence, err := verifyTask(ctx, checkoutPath, lease.Job, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordEvidence(ctx, lease, task.ID, ord, evidence.checks, evidence.commit, evidence.pack, evidence.diff); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	store, err = queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Expire(ctx); err != nil {
		t.Fatal(err)
	}
	blocked, err := store.Job(ctx, job.ID)
	if err != nil || blocked.State != "blocked" || blocked.CurrentTask != 1 || blocked.Checkpoint != evidence.commit {
		t.Fatalf("checkpoint lost: %+v %v", blocked, err)
	}
	if _, err := store.Recover(ctx, job.ID, true); err != nil {
		t.Fatal(err)
	}
	running, cancel := context.WithCancel(ctx)
	defer cancel()
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 1, Executor: Fake{}}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(running) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("scheduler: %v", err)
		}
	}()
	completed := awaitState(t, store, job.ID, "completed")
	if completed.AttemptCount != 2 || completed.CurrentTask != 2 {
		t.Fatalf("completed group repeated: %+v", completed)
	}
	proof, err := store.Proof(ctx, job.ID)
	if err != nil || !proof.Packet.Complete || proof.Packet.Evidence[0].Generation == proof.Packet.Evidence[1].Generation {
		t.Fatalf("recovery proof: %+v %v", proof, err)
	}
}

func TestVerificationOutputBound(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	check := runCheck(ctx, repo, queue.CheckSpec{TaskID: "out", Args: []string{"sh", "-c", "yes fixture | head -n 10000"}})
	if check.ExitCode != 0 || !check.Truncated || len(check.Output) > queue.MaxCheckOutput*2 {
		t.Fatalf("unbounded output: %d %t %d", check.ExitCode, check.Truncated, len(check.Output))
	}
}

func TestFinalVerificationRejectsRegression(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repo, sha := testRepo(t)
	job := verifiedJob(t, store, repo, sha, "regression", []queue.Task{
		{ID: "initial", FakeWrite: &queue.FakeWrite{Path: "state.txt", Content: "stable"}, Verify: [][]string{{"sh", "-c", "test \"$(cat state.txt)\" = stable"}}},
		{ID: "regress", FakeWrite: &queue.FakeWrite{Path: "state.txt", Content: "broken"}, Verify: [][]string{{"true"}}},
	})
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 1, Executor: Fake{}}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("scheduler: %v", err)
		}
	}()
	blocked := awaitState(t, store, job.ID, "blocked")
	if blocked.CurrentTask != 1 || blocked.Checkpoint == sha || blocked.AttemptCount != 3 {
		t.Fatalf("false final success: %+v", blocked)
	}
	proof, err := store.Proof(ctx, job.ID)
	if err != nil || proof.Packet.Complete || len(proof.Packet.RemainingTasks) != 1 {
		t.Fatalf("partial proof: %+v %v", proof, err)
	}
}

func TestContainerWorkerReclaimsOnlyFinishedWorkspace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repo, sha := testRepo(t)
	job := verifiedJob(t, store, repo, sha, "reclaim", []queue.Task{{ID: "first", FakeWrite: &queue.FakeWrite{Path: "first.txt", Content: "ok\n"}, Verify: [][]string{{"sh", "-c", "test -f first.txt"}}}})
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 1, Executor: Fake{}, CleanupWorkspaces: true}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	awaitState(t, store, job.ID, "completed")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "workspaces", job.ID)); !os.IsNotExist(err) {
		t.Fatalf("finished job workspace retained: %v", err)
	}
	proof, err := store.Proof(context.Background(), job.ID)
	if err != nil || !proof.Packet.Complete || proof.Packet.Evidence[0].DiffHash == "" {
		t.Fatalf("durable proof missing after cleanup: %v", err)
	}
	if _, err := store.Artifact(context.Background(), job.ID, proof.Packet.Evidence[0].DiffHash); err != nil {
		t.Fatal(err)
	}
}
