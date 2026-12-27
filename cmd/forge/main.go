package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/Torontostartupcoach/forge-agent/internal/cli"
	"github.com/Torontostartupcoach/forge-agent/internal/diagnostics"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.LookupEnv, diagnostics.SystemProbe{})
	stop()
	os.Exit(code)
}
