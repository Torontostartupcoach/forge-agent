// Package campaignpacks provides the original, immutable community starter
// briefs and acceptance contracts included with Forge.
package campaignpacks

import (
	"context"
	"embed"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

//go:embed packs LICENSE
var content embed.FS
var ids = []string{"document-studio", "inventory-review", "readiness-assessment", "sentinel-inspector", "cafe-project-board", "seo-improvement"}

func check(id, mode string, contract, harness []byte) []string {
	code := "import base64,sys;n=int(sys.argv[1]);h=base64.b64decode(''.join(sys.argv[2:2+n]));sys.argv=['forge-check']+sys.argv[2+n:];exec(compile(h,'<forge harness>','exec'))"
	chunks := func(data []byte) []string {
		encoded := base64.StdEncoding.EncodeToString(data)
		var parts []string
		for len(encoded) > 0 {
			n := min(len(encoded), 3000)
			parts = append(parts, encoded[:n])
			encoded = encoded[n:]
		}
		return parts
	}
	parts := chunks(harness)
	command := []string{"python3", "-I", "-c", code, fmt.Sprint(len(parts))}
	command = append(command, parts...)
	command = append(command, mode, id)
	return append(command, chunks(contract)...)
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	b, e := cmd.Output()
	return strings.TrimSpace(string(b)), e
}

// Prepare creates six new local repositories and a manifest for explicit
// operator approval. It never submits a model job.
func Prepare(ctx context.Context, s *queue.Store, root, model string) (queue.CampaignManifest, error) {
	m := queue.CampaignManifest{Name: "community-builds-v1", TargetSeconds: 86400, RequireDeployment: true}
	canonical, err := filepath.Abs(root)
	if err != nil {
		return m, err
	}
	if !strings.HasPrefix(model, "opencode/") || !strings.HasSuffix(model, "-free") {
		return m, queue.ErrInvalid
	}
	if err = os.Mkdir(canonical, 0700); err != nil {
		return m, fmt.Errorf("prepare requires a new source directory: %w", err)
	}
	harness, err := content.ReadFile("packs/harness.py")
	if err != nil {
		return m, err
	}
	license, err := content.ReadFile("LICENSE")
	if err != nil {
		return m, err
	}
	for _, id := range ids {
		dir := filepath.Join(canonical, id)
		if err = os.Mkdir(dir, 0700); err != nil {
			return m, err
		}
		guide, err := content.ReadFile("packs/" + id + "/guide.md")
		if err != nil {
			return m, err
		}
		contract, err := content.ReadFile("packs/" + id + "/contract.py")
		if err != nil {
			return m, err
		}
		if err = os.WriteFile(filepath.Join(dir, "README.md"), guide, 0600); err != nil {
			return m, err
		}
		if err = os.WriteFile(filepath.Join(dir, "LICENSE"), license, 0600); err != nil {
			return m, err
		}
		if err = os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("__pycache__/\n*.sqlite\n*.sqlite-*\n"), 0600); err != nil {
			return m, err
		}
		if _, err = git(ctx, dir, "init", "-q", "-b", "main"); err != nil {
			return m, err
		}
		if _, err = git(ctx, dir, "add", "."); err != nil {
			return m, err
		}
		if _, err = git(ctx, dir, "-c", "user.name=Forge starter", "-c", "user.email=forge@example.invalid", "commit", "-qm", "Approved community starter"); err != nil {
			return m, err
		}
		sha, err := git(ctx, dir, "rev-parse", "HEAD")
		if err != nil {
			return m, err
		}
		repo, err := s.Register(ctx, queue.RegisterRequest{Source: dir, Ref: "refs/heads/main", Models: []string{model}})
		if err != nil {
			return m, err
		}
		cliCheck := check(id, "cli", contract, harness)
		webCheck := check(id, "web", contract, harness)
		browserCheck := check(id, "browser", contract, harness)
		// The instructions tell the model the complete contract. The independent
		// assertions are compiled from embedded Forge resources, never project files.
		plan := queue.Plan{RepositoryID: repo.ID, BaseSHA: sha, Approved: true, LiveExecution: true, Model: model, Budget: queue.Budget{MaxAttempts: 5, MaxRequests: 80, MaxTokens: 16000000, MaxSeconds: 21600, MaxSpendMicros: 0}, Tasks: []queue.Task{
			{ID: "core", Instructions: "Implement CLI/API and persistence for all workflows in README.md. Follow this approved contract: " + string(guide), Verify: [][]string{cliCheck}},
			{ID: "web", Instructions: "Implement real HTTP interface and interactive UI described in README.md; preserve CLI behavior. Use standard library only.", Verify: [][]string{webCheck, browserCheck}},
			{ID: "release", Instructions: "Complete factual README quickstart, workflow examples, storage/backup/restore and own tests. Re-run all independent contract requirements. Add no runtime dependencies.", Verify: [][]string{{"python3", "-I", "-c", "from pathlib import Path; assert Path('README.md').is_file(); assert Path('LICENSE').is_file()"}}},
		}}
		m.Projects = append(m.Projects, queue.CampaignProject{ID: id, Plan: plan})
	}
	return m, nil
}
