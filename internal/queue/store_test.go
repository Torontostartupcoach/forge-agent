package queue

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

func fixture(t *testing.T) (string, string) {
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

func approved(t *testing.T, s *Store, dir, sha string) SubmitRequest {
	t.Helper()
	repo, err := s.Register(context.Background(), RegisterRequest{Source: dir, Ref: "refs/heads/main", Models: []string{"openrouter/z-ai/glm-5"}})
	if err != nil {
		t.Fatal(err)
	}
	return SubmitRequest{IdempotencyKey: "fixture-1", Plan: Plan{RepositoryID: repo.ID, BaseSHA: sha, Approved: true, Model: "openrouter/z-ai/glm-5",
		Budget: Budget{MaxAttempts: 2, MaxRequests: 5, MaxTokens: 10000, MaxSpendMicros: 0, MaxSeconds: 60},
		Tasks:  []Task{{ID: "task-1", Instructions: "Add a fixture", Verify: [][]string{{"go", "test", "./..."}}}}}}
}

func TestAdmissionPersistenceAndIdempotency(t *testing.T) {
	ctx := context.Background()
	dir, sha := fixture(t)
	data := t.TempDir()
	store, err := Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	request := approved(t, store, dir, sha)
	first, err := store.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if first.State != "queued" || first.PlanHash == "" {
		t.Fatalf("unexpected admission: %+v", first)
	}
	retry, err := store.Submit(ctx, request)
	if err != nil || retry.ID != first.ID {
		t.Fatalf("retry: %v", err)
	}
	request.Priority = 1
	if _, err := store.Submit(ctx, request); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict: %v", err)
	}
	request.Priority = 0
	if err := store.transition(ctx, first.ID, "queued", "completed", "invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("illegal transition: %v", err)
	}
	if err := store.transition(ctx, first.ID, "queued", "blocked", "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := store.transition(ctx, first.ID, "queued", "preparing", "stale"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale transition: %v", err)
	}
	if _, err := store.db.Exec("UPDATE plans SET body_json='{}'"); err == nil {
		t.Fatal("plan update succeeded")
	}
	if _, err := store.db.Exec("UPDATE jobs SET base_sha='changed'"); err == nil {
		t.Fatal("approval update succeeded")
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
	if err != nil {
		t.Fatal(err)
	}
	if saved.State != "blocked" || saved.PlanHash != first.PlanHash || saved.Plan.Budget != request.Plan.Budget {
		t.Fatalf("restart lost state: %+v", saved)
	}
	jobs, err := store.Jobs(ctx)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("job list: %v %d", err, len(jobs))
	}
	var count int
	if err := store.db.QueryRow("SELECT count(*) FROM job_events WHERE job_id=?", first.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("audit events %d: %v", count, err)
	}
}

func TestRejectInvalidApproval(t *testing.T) {
	ctx := context.Background()
	dir, sha := fixture(t)
	store, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, test := range []struct {
		name   string
		mutate func(*SubmitRequest)
	}{
		{"unapproved", func(r *SubmitRequest) { r.Plan.Approved = false }},
		{"unknown model", func(r *SubmitRequest) { r.Plan.Model = "other/model" }},
		{"unknown repo", func(r *SubmitRequest) { r.Plan.RepositoryID = "missing" }},
		{"short SHA", func(r *SubmitRequest) { r.Plan.BaseSHA = "123" }},
		{"wrong SHA", func(r *SubmitRequest) { r.Plan.BaseSHA = "0123456789012345678901234567890123456789" }},
		{"negative spend", func(r *SubmitRequest) { r.Plan.Budget.MaxSpendMicros = -1 }},
		{"missing budget", func(r *SubmitRequest) { r.Plan.Budget.MaxRequests = 0 }},
		{"duplicate task", func(r *SubmitRequest) { r.Plan.Tasks = append(r.Plan.Tasks, r.Plan.Tasks[0]) }},
		{"missing checks", func(r *SubmitRequest) { r.Plan.Tasks[0].Verify = nil }},
		{"invalid ID", func(r *SubmitRequest) { r.IdempotencyKey = "../escape" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := approved(t, store, dir, sha)
			test.mutate(&request)
			if _, err := store.Submit(ctx, request); err == nil {
				t.Fatal("invalid approval admitted")
			}
		})
	}
	if _, err := store.Register(ctx, RegisterRequest{Source: filepath.Dir(dir), Ref: "refs/heads/main", Models: []string{"provider/model"}}); err == nil {
		t.Fatal("non-repo admitted")
	}
	if _, err := store.Register(ctx, RegisterRequest{Source: "https://user:pass@example.invalid/team/repo", Ref: "refs/heads/main", Models: []string{"provider/model"}}); err == nil {
		t.Fatal("credential URL admitted")
	}
	jobs, err := store.Jobs(ctx)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("invalid job persisted: %v", err)
	}
}

func TestConcurrentSubmissionAndLeaseConstraint(t *testing.T) {
	ctx := context.Background()
	dir, sha := fixture(t)
	data := t.TempDir()
	one, err := Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	two, err := Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	request := approved(t, one, dir, sha)
	var wg sync.WaitGroup
	results := make(chan Job, 8)
	failures := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		s := one
		if i%2 == 1 {
			s = two
		}
		go func() {
			defer wg.Done()
			job, err := s.Submit(ctx, request)
			if err != nil {
				failures <- err
				return
			}
			results <- job
		}()
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	var id string
	for job := range results {
		if id != "" && job.ID != id {
			t.Fatal("duplicate job")
		}
		id = job.ID
	}
	request.IdempotencyKey = "fixture-2"
	other, err := one.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	insert := `INSERT INTO leases(repository_id,job_id,worker_id,generation,heartbeat_at,expires_at) VALUES(?,?,?,?,?,?)`
	if _, err := one.db.Exec(insert, request.Plan.RepositoryID, id, "worker-1", 1, now(), now()); err != nil {
		t.Fatal(err)
	}
	if _, err := two.db.Exec(insert, request.Plan.RepositoryID, other.ID, "worker-2", 2, now(), now()); err == nil {
		t.Fatal("second active lease succeeded")
	}
	if _, err := one.db.Exec("UPDATE leases SET released_at=? WHERE job_id=?", now(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := two.db.Exec(insert, request.Plan.RepositoryID, other.ID, "worker-2", 2, now(), now()); err != nil {
		t.Fatal(err)
	}
}

func TestCanonicalOriginIdentity(t *testing.T) {
	for _, source := range []string{"https://github.com/Example/Repo.git", "git@github.com:Example/Repo.git", "ssh://git@github.com/Example/Repo.git"} {
		identity, ok := originIdentity(source)
		if !ok || identity != "https://github.com/example/repo" {
			t.Fatalf("identity: %s %t", identity, ok)
		}
	}
}
