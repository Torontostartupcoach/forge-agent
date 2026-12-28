package worker

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

// Test-only model substitute. This tests native orchestration and packaging,
// not live-model quality or the real campaign certification.
type campaignFixtureExecutor struct{}

func (campaignFixtureExecutor) Execute(ctx context.Context, repo string, attempt TaskAttempt, _ func(string)) Result {
	id, err := attempt.Meter.Reserve(ctx, 100, 0, "test-only")
	if err != nil {
		return Result{"policy_blocked", 1}
	}
	if err = attempt.Meter.Settle(ctx, id, "complete", 20, 10, 0); err != nil {
		return Result{"usage_unknown", 1}
	}
	for name, data := range map[string]string{"app.py": "print('fixture')\n", "README.md": "# Fixture\n", "LICENSE": "Test license fixture\n"} {
		if err = os.WriteFile(filepath.Join(repo, name), []byte(data), 0600); err != nil {
			return Result{"policy_blocked", 1}
		}
	}
	return Result{"success", 0}
}
func TestNativeCampaignPackagesAndTransitions(t *testing.T) {
	if _, err := exec.LookPath("gitleaks"); err != nil {
		t.Skip("pinned scanner not installed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	model := "opencode/test-free"
	m := queue.CampaignManifest{Name: "fixture-campaign", Approved: true, RequireDeployment: true}
	for _, id := range []string{"first", "second"} {
		dir, sha := testRepo(t)
		repo, err := store.Register(ctx, queue.RegisterRequest{Source: dir, Ref: "refs/heads/main", Models: []string{model}})
		if err != nil {
			t.Fatal(err)
		}
		p := queue.CampaignProject{ID: id, Plan: queue.Plan{RepositoryID: repo.ID, BaseSHA: sha, Approved: true, LiveExecution: true, Model: model, Budget: queue.Budget{MaxAttempts: 2, MaxRequests: 6, MaxTokens: 1000, MaxSeconds: 60}, Tasks: []queue.Task{{ID: "build", Instructions: "Fixture only", Verify: [][]string{{"python3", "-I", "app.py"}}}}}}
		if id == "second" {
			p.After = []string{"first"}
		}
		m.Projects = append(m.Projects, p)
	}
	c, err := store.CreateCampaign(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	scheduler := Scheduler{Store: store, DataDir: data, Lanes: 1, LiveModel: model, Executor: campaignFixtureExecutor{}, CleanupWorkspaces: true}
	go func() { done <- scheduler.Run(ctx) }()
	campaignDone := make(chan struct{})
	go func() { defer close(campaignDone); store.RunCampaigns(ctx, func(e error) { t.Log(e) }) }()
	defer func() {
		cancel()
		<-campaignDone
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		c, err = store.Campaign(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.State == "blocked" {
			t.Fatalf("campaign blocked: %+v", c.Projects)
		}
		if c.State == "completed" {
			break
		}
		for _, p := range c.Projects {
			if p.State == "deployment_pending" {
				if p.ID == "first" && c.Projects[1].JobID != "" {
					t.Fatal("second job admitted before first Docker receipt")
				}
				report := queue.DeploymentReport{PackageHash: p.PackageHash, ImageID: "sha256:" + strings.Repeat("a", 64), Passed: true, Restarted: true}
				if err := store.RecordDeployment(ctx, c.ID, p.ID, report); err != nil {
					t.Fatal(err)
				}
				if err := store.RecordDeployment(ctx, c.ID, p.ID, report); err != nil {
					t.Fatal("deployment receipt replay failed:", err)
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if c.State != "completed" {
		t.Fatalf("campaign never completed: %+v", c.Projects)
	}
	for _, p := range c.Projects {
		if p.PackageHash == "" || p.ReceiptHash == "" || p.ProofHash == "" || p.ResultSHA == "" || p.Usage == nil || !p.Usage.Known || p.Usage.SpendMicros != 0 {
			t.Fatalf("missing acceptance receipt: %+v", p)
		}
		payload, err := store.Artifact(ctx, p.JobID, p.PackageHash)
		if err != nil {
			t.Fatal(err)
		}
		reader := tar.NewReader(bytes.NewReader(payload))
		found := false
		for {
			h, e := reader.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				t.Fatal(e)
			}
			if h.Name == "app/app.py" {
				found = true
			}
		}
		if !found {
			t.Fatal("verified package missing app")
		}
	}
	jobs, err := store.Jobs(ctx)
	if err != nil || len(jobs) != 2 {
		t.Fatal("campaign created duplicate jobs")
	}
}
