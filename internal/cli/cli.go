// Package cli is the Forge command-line entry point.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/diagnostics"
	"github.com/Torontostartupcoach/forge-agent/internal/logging"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

var Version = "0.1.0-dev"

const help = `Forge — guarded autonomous coding agent

Usage:
  forge help
  forge version
  forge doctor [--json]
  forge repo add <repository.json>
  forge submit <plan.json>
  forge campaign prepare <new-source-directory> <free-model>
  forge campaign create <manifest.json>
  forge campaign list | status <campaign-id>
  forge jobs list
  forge status <job-id>
  forge logs <job-id>
  forge proof <job-id>
  forge artifact <job-id> <sha256>
  forge jobs cancel <job-id>
  forge jobs recover <job-id> --confirm-stopped
  forge queue pause|resume|status
  forge serve [--fake|--opencode]
  forge controller | worker | health | worker-health (container runtime)

doctor validates configuration and checks the installed toolchain without
starting a model session. A compatible OpenCode CLI and Git are required
for toolchain readiness; Dex is optional.
`

// Run returns a conventional exit status. Config is validated only for
// commands that use it; help and version remain available during recovery.
func Run(ctx context.Context, args []string, output, errorOutput io.Writer, lookup config.Lookup, probe diagnostics.Probe) int {
	log := logging.New(errorOutput, logging.NewRedactor())
	fail := func(code, message string, status int) int {
		_ = log.Write(logging.Event{Level: "error", Code: code, Message: message})
		return status
	}
	if len(args) == 0 {
		fmt.Fprint(output, help)
		return 0
	}
	switch args[0] {
	case "help", "--help", "-h":
		if len(args) != 1 {
			return fail("usage", "help accepts no additional arguments", 2)
		}
		fmt.Fprint(output, help)
	case "version", "--version", "-v":
		if len(args) != 1 {
			return fail("usage", "version accepts no additional arguments", 2)
		}
		fmt.Fprintln(output, "forge "+Version)
	case "doctor":
		jsonOutput := len(args) == 2 && args[1] == "--json"
		if len(args) > 1 && !jsonOutput {
			return fail("usage", "usage: forge doctor [--json]", 2)
		}
		cfg, err := config.Load(lookup)
		if err != nil {
			return fail("invalid_config", err.Error(), 2)
		}
		report := diagnostics.Doctor(ctx, cfg, probe)
		if jsonOutput {
			encoder := json.NewEncoder(output)
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(report); err != nil {
				return fail("output_failed", "could not write doctor report", 1)
			}
		} else {
			for _, check := range report.Checks {
				fmt.Fprintf(output, "%-10s %-16s", check.Name, check.Status)
				if check.Version != "" {
					fmt.Fprintf(output, " %s", check.Version)
				}
				fmt.Fprintf(output, " — %s\n", check.Detail)
			}
			fmt.Fprintf(output, "Toolchain ready: %t\n", report.Ready)
		}
		if !report.Ready {
			return 1
		}
	case "controller", "worker", "health", "worker-health":
		if len(args) != 1 {
			return fail("usage", "container runtime command takes no arguments", 2)
		}
		cfg, err := config.Load(lookup)
		if err != nil {
			return fail("invalid_config", err.Error(), 2)
		}
		if err := containerCommand(ctx, args[0], output, cfg, lookup); err != nil {
			return fail("container_runtime", err.Error(), 1)
		}
	case "repo", "submit", "jobs", "status", "serve", "queue", "logs", "proof", "artifact", "campaign":
		cfg, err := config.Load(lookup)
		if err != nil {
			return fail("invalid_config", err.Error(), 2)
		}
		if err := queueCommand(ctx, args, output, cfg, lookup); err != nil {
			if errors.Is(err, queue.ErrInvalid) || errors.Is(err, queue.ErrConflict) || errors.Is(err, queue.ErrNotFound) {
				return fail("queue_input", err.Error(), 2)
			}
			return fail("queue_failed", "queue operation failed", 1)
		}
	default:
		return fail("usage", "unknown command; run forge help", 2)
	}
	return 0
}
