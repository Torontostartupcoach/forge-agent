// Package cli is the Forge command-line entry point.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/diagnostics"
	"github.com/Torontostartupcoach/forge-agent/internal/logging"
)

const Version = "0.1.0-dev"

const help = `Forge — guarded autonomous coding agent

Usage:
  forge help
  forge version
  forge doctor [--json]

doctor validates configuration and checks the installed toolchain without
starting a model session. A compatible OpenCode CLI and Git are required
for toolchain readiness; Dex is optional.
`

// Run returns a conventional exit status. Config is validated only for
// commands that use it; help and version remain available during recovery.
func Run(ctx context.Context, args []string, output, errors io.Writer, lookup config.Lookup, probe diagnostics.Probe) int {
	log := logging.New(errors, logging.NewRedactor())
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
	default:
		return fail("usage", "unknown command; run forge help", 2)
	}
	return 0
}
