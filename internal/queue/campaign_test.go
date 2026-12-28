package queue

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func liveCampaignPlan(t *testing.T, s *Store) Plan {
	t.Helper()
	dir, sha := fixture(t)
	repo, err := s.Register(context.Background(), RegisterRequest{Source: dir, Ref: "refs/heads/main", Models: []string{"opencode/test-free"}})
	if err != nil {
		t.Fatal(err)
	}
	return Plan{RepositoryID: repo.ID, BaseSHA: sha, Approved: true, LiveExecution: true, Model: "opencode/test-free", Budget: Budget{MaxAttempts: 4, MaxRequests: 10, MaxTokens: 10000, MaxSeconds: 120}, Tasks: []Task{{ID: "core", Instructions: "Test project", Verify: [][]string{{"true"}}}}}
}

func TestCampaignPersistsAndAdvancesIndependentWork(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	s, err := Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	m := CampaignManifest{Name: "test", Approved: true, Projects: []CampaignProject{
		{ID: "a", Plan: liveCampaignPlan(t, s)}, {ID: "b", Plan: liveCampaignPlan(t, s), After: []string{"a"}}, {ID: "c", Plan: liveCampaignPlan(t, s)},
	}}
	c, err := s.CreateCampaign(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.TickCampaigns(ctx, 5); err != nil {
		t.Fatal(err)
	}
	c, err = s.Campaign(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	first := c.Projects[0].JobID
	if first == "" || c.Projects[1].JobID != "" || c.Projects[2].JobID != "" {
		t.Fatal("queue order failed")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.TickCampaigns(ctx, 2); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.Jobs(ctx)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("duplicate admission: %d %v", len(jobs), err)
	}
	c, err = s.Campaign(ctx, c.ID)
	if err != nil || c.ObservedSeconds != 7 || c.WaitingSeconds != 7 || c.ActiveSeconds != 0 || c.PackagingSeconds != 0 {
		t.Fatal("observed time not persisted")
	}
	if _, err = s.Cancel(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err = s.TickCampaigns(ctx, 1); err != nil {
		t.Fatal(err)
	}
	c, err = s.Campaign(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Projects[0].State != "cancelled" || c.Projects[1].State != "blocked" || c.Projects[1].JobID != "" || c.Projects[2].JobID == "" {
		t.Fatalf("blocked dependency or independent continuation incorrect: %+v", c.Projects)
	}
	m.Projects[0].Plan.Budget.MaxSpendMicros = 1
	if _, err = s.CreateCampaign(ctx, m); !errors.Is(err, ErrInvalid) {
		t.Fatal("paid campaign accepted")
	}
}

func TestExclusiveLaneFencesAndRecoversKnownUsage(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := liveCampaignPlan(t, s)
	job, err := s.Submit(ctx, SubmitRequest{IdempotencyKey: "lane-recovery", Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.registerExclusiveLane(ctx, "lane1")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.ClaimMode(ctx, first, 1, time.Hour, p.Model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.registerExclusiveLane(ctx, "lane1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("unexpired worker replaced: %v", err)
	}
	if _, err = s.db.Exec("UPDATE leases SET expires_at=? WHERE job_id=?", timestamp(time.Now().Add(-time.Minute)), job.ID); err != nil {
		t.Fatal(err)
	}
	next, err := s.registerExclusiveLane(ctx, "lane1")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.ClaimMode(ctx, next, 1, time.Minute, p.Model)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Job.ID != job.ID || restored.Generation <= lease.Generation {
		t.Fatal("did not resume existing job generation")
	}
	if err = s.MarkRunning(ctx, lease); !errors.Is(err, ErrConflict) {
		t.Fatal("stale lease wasn't fenced")
	}
}

func TestCampaignArchiveRejectsUnsafeMembers(t *testing.T) {
	makeTar := func(name string, typ byte) []byte {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		for _, n := range []string{"app.py", "README.md", "LICENSE", name} {
			h := &tar.Header{Name: n, Mode: 0600, Size: 1, Typeflag: tar.TypeReg}
			if n == name && typ != tar.TypeReg {
				h.Typeflag = typ
				h.Size = 0
				h.Linkname = "/etc/passwd"
			}
			if err := w.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if h.Size > 0 {
				if _, err := w.Write([]byte("x")); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	if err := extractCampaignArchive(makeTar("extra.txt", tar.TypeReg), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		name string
		typ  byte
	}{{"../escape", tar.TypeReg}, {"link", tar.TypeSymlink}, {"app.py", tar.TypeReg}} {
		if err := extractCampaignArchive(makeTar(bad.name, bad.typ), t.TempDir()); err == nil {
			t.Fatalf("unsafe member accepted: %+v", bad)
		}
	}
}

func TestExclusiveLaneUnresolvedUsageStaysBlocked(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := liveCampaignPlan(t, s)
	j, err := s.Submit(ctx, SubmitRequest{IdempotencyKey: "pending-usage", Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.registerExclusiveLane(ctx, "lane1")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.ClaimMode(ctx, first, 1, time.Hour, p.Model)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkRunning(ctx, lease); err != nil {
		t.Fatal(err)
	}
	task, ordinal, err := s.BeginTask(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReserveModelRequest(ctx, lease, task.ID, ordinal, 100, 0, "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE leases SET expires_at=? WHERE job_id=?", timestamp(time.Now().Add(-time.Minute)), j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.registerExclusiveLane(ctx, "lane1"); err != nil {
		t.Fatal(err)
	}
	j, err = s.Job(ctx, j.ID)
	if err != nil || j.State != "blocked" || j.ErrorClass != "usage_unknown" {
		t.Fatalf("unresolved usage retried: %+v %v", j, err)
	}
	totals, err := s.Usage(ctx, j.ID)
	if err != nil || totals.Known {
		t.Fatal("unknown usage was silently settled")
	}
}
