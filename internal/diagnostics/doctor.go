// Package diagnostics checks the local toolchain without running a coding job.
package diagnostics

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/toolchain"
)

type Probe interface {
	LookPath(string) (string, error)
	Run(context.Context, string, ...string) (string, error)
}

type Check struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
	Source  string `json:"source,omitempty"`
	Detail  string `json:"detail"`
}

type Report struct {
	Ready  bool    `json:"ready"`
	Checks []Check `json:"checks"`
}

var versionPattern = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+)$`)
var gitVersionPattern = regexp.MustCompile(`^git version ([0-9]+\.[0-9]+\.[0-9]+)(?:[ .].*)?$`)

func parseVersion(output, name string) string {
	line := strings.TrimSpace(output)
	line = strings.TrimPrefix(line, name+" ")
	match := versionPattern.FindStringSubmatch(line)
	if len(match) == 2 {
		return match[1]
	}
	return ""
}

func Doctor(ctx context.Context, cfg config.Config, probe Probe) Report {
	checks := []Check{{
		Name: "config", Status: "ok", Detail: "Configuration validated.",
	}}
	git := Check{Name: "git", Status: "needs_attention", Detail: "Install Git and make it available on PATH."}
	if path, err := probe.LookPath("git"); err == nil {
		if output, err := probe.Run(ctx, path, "--version"); err == nil {
			match := gitVersionPattern.FindStringSubmatch(strings.TrimSpace(output))
			if len(match) == 2 {
				git.Status, git.Version, git.Detail = "ok", match[1], "Git is executable."
			}
		}
	}
	checks = append(checks, git)

	pinned := toolchain.OpenCodeVersion()
	managed := filepath.Join(cfg.ToolDir, "opencode", pinned, "opencode")
	openCode := Check{Name: "opencode", Status: "needs_attention",
		Detail: "Install the pinned OpenCode " + pinned + " using scripts/install-opencode.sh."}
	path, source, err := resolveTool(probe, cfg.OpenCodePath, managed, "opencode")
	if err == nil {
		openCode.Source = source
		if output, err := probe.Run(ctx, path, "--version"); err == nil {
			openCode.Version = parseVersion(output, "opencode")
			switch {
			case openCode.Version != pinned:
				openCode.Detail = "Version is not the verified pin; use the Forge-managed release."
			default:
				help, err := probe.Run(ctx, path, "run", "--help")
				if err == nil && supportsOpenCode(help) {
					openCode.Status, openCode.Detail = "ok", "Pinned CLI exposes the isolated-server, JSON, model and archived-session flags."
				} else {
					openCode.Detail = "Pinned binary did not expose the required CLI capabilities."
				}
			}
		} else {
			openCode.Detail = "OpenCode version probe failed."
		}
	}
	checks = append(checks, openCode)

	dex := Check{Name: "dex", Status: "optional", Detail: "Dex is optional; use an operator-installed, verified source build. Adapter compatibility is not yet established."}
	if path, source, err := resolveTool(probe, cfg.DexPath, "", "dex"); err == nil {
		dex.Source = source
		if output, err := probe.Run(ctx, path, "--version"); err == nil {
			dex.Version = parseVersion(output, "dex")
		}
	}
	checks = append(checks, dex)
	model := Check{Name: "model", Status: "optional", Detail: "No model selected; live jobs require an approved model and budget."}
	if cfg.Model != "" {
		model.Detail = "Model route configured; live connectivity and budget checks are separate."
	}
	checks = append(checks, model)

	return Report{Ready: git.Status == "ok" && openCode.Status == "ok", Checks: checks}
}

func resolveTool(probe Probe, configured, managed, name string) (string, string, error) {
	if configured != "" {
		path, err := probe.LookPath(configured)
		return path, "configured", err
	}
	if managed != "" {
		if path, err := probe.LookPath(managed); err == nil {
			return path, "managed", nil
		}
	}
	path, err := probe.LookPath(name)
	return path, "PATH", err
}

func supportsOpenCode(help string) bool {
	for _, flag := range []string{"--standalone", "--format", "--model", "--archived"} {
		if !strings.Contains(help, flag) {
			return false
		}
	}
	return strings.Contains(help, "json")
}

type SystemProbe struct{}

func (SystemProbe) LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// Run isolates probes from the developer's OpenCode profile and provider
// credentials. Only version/help are called; no model session is launched.
func (SystemProbe) Run(parent context.Context, executable string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	home, err := os.MkdirTemp("", "forge-doctor-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	for _, dir := range []string{"config", "data", "cache", "state", "tmp"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0700); err != nil {
			return "", err
		}
	}
	// Resolve a relative configured executable before switching to the probe dir.
	executable, err = filepath.Abs(executable)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = home
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"TMPDIR=" + filepath.Join(home, "tmp"), "LC_ALL=C",
	}
	output := &boundedOutput{limit: 128 << 10}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		// Do not expose raw subprocess errors, invocation paths or output.
		return "", fmt.Errorf("tool probe failed")
	}
	return output.buffer.String(), nil
}

type boundedOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (b *boundedOutput) Write(data []byte) (int, error) {
	remaining := b.limit - b.buffer.Len()
	if len(data) > remaining {
		return 0, fmt.Errorf("tool probe output exceeded limit")
	}
	return b.buffer.Write(data)
}
