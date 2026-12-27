package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/operator"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

func queueCommand(ctx context.Context, args []string, out io.Writer, cfg config.Config) error {
	// Validate command shape before touching persistent state.
	switch args[0] {
	case "repo":
		if len(args) != 3 || args[1] != "add" {
			return fmt.Errorf("%w: usage: forge repo add <repository.json>", queue.ErrInvalid)
		}
	case "submit":
		if len(args) != 2 {
			return fmt.Errorf("%w: usage: forge submit <plan.json>", queue.ErrInvalid)
		}
	case "jobs":
		if len(args) != 2 || args[1] != "list" {
			return fmt.Errorf("%w: usage: forge jobs list", queue.ErrInvalid)
		}
	case "status":
		if len(args) != 2 {
			return fmt.Errorf("%w: usage: forge status <job-id>", queue.ErrInvalid)
		}
	case "serve":
		if len(args) != 1 {
			return fmt.Errorf("%w: usage: forge serve", queue.ErrInvalid)
		}
	}
	store, err := queue.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer store.Close()
	encode := func(value any) error {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	}
	decodeFile := func(path string, target any) error {
		file, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("%w: cannot open JSON input", queue.ErrInvalid)
		}
		defer file.Close()
		return operator.Decode(file, target)
	}
	switch args[0] {
	case "repo":
		var request queue.RegisterRequest
		if err := decodeFile(args[2], &request); err != nil {
			return err
		}
		repository, err := store.Register(ctx, request)
		if err != nil {
			return err
		}
		return encode(repository)
	case "submit":
		var request queue.SubmitRequest
		if err := decodeFile(args[1], &request); err != nil {
			return err
		}
		job, err := store.Submit(ctx, request)
		if err != nil {
			return err
		}
		return encode(job)
	case "jobs":
		jobs, err := store.Jobs(ctx)
		if err != nil {
			return err
		}
		return encode(jobs)
	case "status":
		job, err := store.Job(ctx, args[1])
		if err != nil {
			return err
		}
		return encode(job)
	case "serve":
		token, err := operator.Token(cfg.DataDir)
		if err != nil {
			return err
		}
		return operator.Serve(ctx, cfg.ListenAddr, store, token, func(address string) {
			fmt.Fprintf(out, "Forge API listening on http://%s (operator.token stored in data directory)\n", address)
		})
	}
	return errors.New("unexpected queue command")
}
