package campaignpacks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

func TestPrepareSixApprovedContractsWithoutStartingWork(t *testing.T) {
	ctx := context.Background()
	s, err := queue.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root := filepath.Join(t.TempDir(), "starters")
	m, err := Prepare(ctx, s, root, "opencode/test-free")
	if err != nil {
		t.Fatal(err)
	}
	if m.Approved || len(m.Projects) != 6 {
		t.Fatal("starter preparation unexpectedly approved or incomplete")
	}
	if _, err = s.CreateCampaign(ctx, m); err == nil {
		t.Fatal("unapproved campaign accepted")
	}
	m.Approved = true
	if _, err = s.CreateCampaign(ctx, m); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.Jobs(ctx)
	if err != nil || len(jobs) != 0 {
		t.Fatal("prepare or approval started work before controller tick")
	}
	for _, p := range m.Projects {
		for _, task := range p.Plan.Tasks {
			for _, args := range task.Verify {
				for _, arg := range args {
					if len(arg) > 4096 {
						t.Fatal("oversized immutable check argument")
					}
				}
			}
		}
		// A validly staged but nonfunctional app must fail the protected contract,
		// not pass merely because a source tree and documentation exist.
		dir := filepath.Join(root, p.ID)
		if err = os.WriteFile(filepath.Join(dir, "app.py"), []byte("print('{}')\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = git(ctx, dir, "add", "app.py"); err != nil {
			t.Fatal(err)
		}
		args := p.Plan.Tasks[0].Verify[0]
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("%s empty implementation passed: %s", p.ID, b)
		}
	}
}
