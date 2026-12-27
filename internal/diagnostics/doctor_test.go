package diagnostics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/toolchain"
)

type fakeProbe struct {
	paths  map[string]string
	output map[string]string
}

func (p fakeProbe) LookPath(name string) (string, error) {
	if path, ok := p.paths[name]; ok {
		return path, nil
	}
	return "", errors.New("not found")
}

func (p fakeProbe) Run(_ context.Context, path string, args ...string) (string, error) {
	if value, ok := p.output[path+" "+strings.Join(args, " ")]; ok {
		return value, nil
	}
	return "", errors.New("probe unavailable")
}

func TestDoctorFixture(t *testing.T) {
	help, err := os.ReadFile("testdata/opencode-v2-help.txt")
	if err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join("tools", "opencode", toolchain.OpenCodeVersion(), "opencode")
	p := fakeProbe{paths: map[string]string{"git": "git-bin", managed: "new-cli", "opencode": "old-cli", "dex": "dex-bin"},
		output: map[string]string{
			"git-bin --version":  "git version 2.49.0",
			"new-cli --version":  "opencode v" + toolchain.OpenCodeVersion(),
			"new-cli run --help": string(help),
			"old-cli --version":  "1.18.32",
			"dex-bin --version":  "dex 0.4.9",
		}}
	cfg := config.Config{ToolDir: "tools"}
	report := Doctor(context.Background(), cfg, p)
	if !report.Ready || report.Checks[2].Source != "managed" || report.Checks[3].Status != "optional" {
		t.Fatalf("expected verified managed toolchain: %#v", report)
	}
	delete(p.paths, managed)
	report = Doctor(context.Background(), cfg, p)
	if report.Ready || report.Checks[2].Version != "1.18.32" {
		t.Fatalf("legacy version must be surfaced as incompatible with pin: %#v", report)
	}
	p.paths[managed] = "new-cli"
	p.output["new-cli run --help"] = "--format json --model --archived"
	if Doctor(context.Background(), cfg, p).Ready {
		t.Fatal("missing standalone support must fail")
	}
	delete(p.paths, "git")
	if Doctor(context.Background(), cfg, p).Ready {
		t.Fatal("missing Git must fail")
	}
	// An explicit override never silently falls back to the managed binary.
	cfg.OpenCodePath = "missing"
	report = Doctor(context.Background(), cfg, p)
	if report.Ready || report.Checks[2].Source != "" {
		t.Fatal("unexpected fallback")
	}
}

func TestSystemProbeIsolatesHome(t *testing.T) {
	t.Setenv("FORGE_PROBE_SENTINEL", "not-for-subprocess")
	script := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n[ -z \"$FORGE_PROBE_SENTINEL\" ] && [ \"$HOME\" = \"$PWD\" ] && [ -d \"$XDG_CONFIG_HOME\" ] && printf isolated"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := (SystemProbe{}).Run(context.Background(), script, "--version")
	if err != nil || output != "isolated" {
		t.Fatalf("probe isolation failed: %v", err)
	}
}
