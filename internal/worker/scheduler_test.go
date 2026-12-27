package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

func testRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
		return string(output)
	}
	run("init", "-b", "main")
	run("-c", "user.name=Forge Test", "-c", "user.email=forge@example.invalid", "commit", "--allow-empty", "-m", "fixture")
	sha := run("rev-parse", "HEAD")
	return dir, sha[:len(sha)-1]
}

func submit(t *testing.T, store *queue.Store, dir, sha, key string, priority int, simulation bool, tasks []queue.Task) queue.Job {
	t.Helper()
	ctx := context.Background()
	repo, err := store.Register(ctx, queue.RegisterRequest{Source: dir, Ref: "refs/heads/main", Models: []string{"fixture/model"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range tasks {
		tasks[i].Instructions = "synthetic task"
		tasks[i].Verify = [][]string{{"never-executed"}}
	}
	job, err := store.Submit(ctx, queue.SubmitRequest{IdempotencyKey: key, Priority: priority, Plan: queue.Plan{RepositoryID: repo.ID, BaseSHA: sha, Approved: true, Simulation: simulation, Model: "fixture/model", Budget: queue.Budget{MaxAttempts: 2, MaxRequests: 8, MaxTokens: 100, MaxSeconds: 30}, Tasks: tasks}})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func awaitState(t *testing.T, s *queue.Store, id, want string) queue.Job {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		job, err := s.Job(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State == want {
			return job
		}
		if job.State == "failed" || job.State == "blocked" || job.State == "cancelled" || job.State == "completed" {
			t.Fatalf("expected %s, got %s (%s)", want, job.State, job.Reason)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", want)
	return queue.Job{}
}

// Observe the actual execution interval. A job-state log can be emitted
// after a lease is released and the next lane claims, so log ordering alone
// is insufficient evidence of overlapping writers.
type observedExecutor struct {
	mu                    sync.Mutex
	active                map[string]bool
	first, second, other  string
	simultaneous, overlap bool
}

func (o *observedExecutor) Execute(ctx context.Context, repo string, task queue.Task, ordinal int, emit func(string)) Result {
	job := filepath.Base(filepath.Dir(filepath.Dir(repo)))
	o.mu.Lock()
	o.active[job] = true
	if o.active[o.first] && o.active[o.other] {
		o.simultaneous = true
	}
	if (o.active[o.first] && o.active[o.second]) || len(o.active) > 2 {
		o.overlap = true
	}
	o.mu.Unlock()
	defer func() { o.mu.Lock(); delete(o.active, job); o.mu.Unlock() }()
	return (Fake{}).Execute(ctx, repo, task, ordinal, emit)
}

func TestSchedulerParallelRetryCancelAndNativeTasks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a, shaA := testRepo(t)
	b, shaB := testRepo(t)
	first := submit(t, store, a, shaA, "one", 10, true, []queue.Task{{ID: "a", FakeDelayMS: 700}, {ID: "b", FakeOutcome: "retry_once"}})
	second := submit(t, store, a, shaA, "two", 9, true, []queue.Task{{ID: "c", FakeDelayMS: 200}})
	other := submit(t, store, b, shaB, "other", 8, true, []queue.Task{{ID: "d", FakeDelayMS: 700}})
	live := submit(t, store, b, shaB, "live", 100, false, []queue.Task{{ID: "e"}})
	observed := &observedExecutor{active: map[string]bool{}, first: first.ID, second: second.ID, other: other.ID}
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 2, Executor: observed}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("scheduler: %v", err)
		}
	}()
	result := awaitState(t, store, first.ID, "completed")
	if result.CurrentTask != 2 || result.AttemptCount != 3 {
		t.Fatalf("task progress: %+v", result)
	}
	awaitState(t, store, second.ID, "completed")
	awaitState(t, store, other.ID, "completed")
	observed.mu.Lock()
	parallel, bad := observed.simultaneous, observed.overlap
	observed.mu.Unlock()
	if !parallel || bad {
		t.Fatalf("parallel=%t same-repository overlap=%t", parallel, bad)
	}
	untouched, err := store.Job(ctx, live.ID)
	if err != nil || untouched.State != "queued" {
		t.Fatal("live approval consumed by fake scheduler")
	}
	long := submit(t, store, a, shaA, "cancel", 20, true, []queue.Task{{ID: "long", FakeDelayMS: 10000}})
	awaitState(t, store, long.ID, "running")
	if _, err := store.Cancel(ctx, long.ID); err != nil {
		t.Fatal(err)
	}
	awaitState(t, store, long.ID, "cancelled")
	retry := submit(t, store, a, shaA, "retry", 20, true, []queue.Task{{ID: "fail", FakeOutcome: "retry_always"}})
	blocked := awaitState(t, store, retry.ID, "blocked")
	if blocked.AttemptCount != 2 || blocked.ErrorClass != "budget_exhausted" {
		t.Fatalf("retry cap: %+v", blocked)
	}
}

func TestCheckoutRejectsDirtyAndSymlink(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repo, sha := testRepo(t)
	job := submit(t, store, repo, sha, "dirty", 0, true, []queue.Task{{ID: "a"}})
	w, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Claim(ctx, w, 1, time.Second*10)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Job.ID != job.ID {
		t.Fatal("wrong job")
	}
	file := filepath.Join(repo, "untracked")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := checkout(ctx, data, lease); err == nil {
		t.Fatal("dirty checkout accepted")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(data, "workspaces")); err != nil {
		t.Fatal(err)
	}
	if _, err := checkout(ctx, data, lease); err == nil {
		t.Fatal("symlink workspace accepted")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("wrote outside managed root")
	}
}

func TestProcessCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := command(ctx, t.TempDir(), []string{"PATH=/usr/bin:/bin"}, os.Stdout, "sh", "-c", "sleep 30 & wait")
	if err == nil || time.Since(start) > 3*time.Second || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("process group not cancelled: %v", err)
	}
}

func TestCheckoutLinkBoundary(t *testing.T) {
	repo := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := checkLinks(repo); err == nil {
		t.Fatal("escaping checkout symlink accepted")
	}
}
