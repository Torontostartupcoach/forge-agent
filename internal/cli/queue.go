package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Torontostartupcoach/forge-agent/internal/campaignpacks"
	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/operator"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
	"github.com/Torontostartupcoach/forge-agent/internal/worker"
)

func queueCommand(ctx context.Context, args []string, out io.Writer, cfg config.Config, lookup config.Lookup) error {
	// Validate command shape before touching persistent state.
	switch args[0] {
	case "campaign":
		if !(len(args) == 2 && args[1] == "list") && !(len(args) == 3 && (args[1] == "create" || args[1] == "status")) && !(len(args) == 4 && args[1] == "prepare") {
			return queue.ErrInvalid
		}
	case "repo":
		if len(args) != 3 || args[1] != "add" {
			return fmt.Errorf("%w: usage: forge repo add <repository.json>", queue.ErrInvalid)
		}
	case "submit":
		if len(args) != 2 {
			return fmt.Errorf("%w: usage: forge submit <plan.json>", queue.ErrInvalid)
		}
	case "jobs":
		if !(len(args) == 2 && args[1] == "list") && !(len(args) == 3 && args[1] == "cancel") && !(len(args) == 4 && args[1] == "recover" && args[3] == "--confirm-stopped") {
			return fmt.Errorf("%w: usage: forge jobs list|cancel <id>|recover <id> --confirm-stopped", queue.ErrInvalid)
		}
	case "queue":
		if len(args) != 2 || (args[1] != "pause" && args[1] != "resume" && args[1] != "status") {
			return fmt.Errorf("%w: usage: forge queue pause|resume|status", queue.ErrInvalid)
		}
	case "status", "logs", "proof":
		if len(args) != 2 {
			return fmt.Errorf("%w: usage: forge status|logs|proof <job-id>", queue.ErrInvalid)
		}
	case "artifact":
		if len(args) != 3 {
			return fmt.Errorf("%w: usage: forge artifact <job-id> <sha256>", queue.ErrInvalid)
		}
	case "serve":
		if len(args) != 1 && !(len(args) == 2 && (args[1] == "--fake" || args[1] == "--opencode")) {
			return fmt.Errorf("%w: usage: forge serve [--fake|--opencode]", queue.ErrInvalid)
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
	case "campaign":
		switch args[1] {
		case "prepare":
			m, err := campaignpacks.Prepare(ctx, store, args[2], args[3])
			if err != nil {
				return err
			}
			return encode(m)
		case "create":
			var m queue.CampaignManifest
			if err := decodeFile(args[2], &m); err != nil {
				return err
			}
			c, err := store.CreateCampaign(ctx, m)
			if err != nil {
				return err
			}
			return encode(c)
		case "list":
			c, err := store.Campaigns(ctx)
			if err != nil {
				return err
			}
			return encode(c)
		case "status":
			c, err := store.Campaign(ctx, args[2])
			if err != nil {
				return err
			}
			return encode(c)
		}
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
		if args[1] == "cancel" {
			job, err := store.Cancel(ctx, args[2])
			if err != nil {
				return err
			}
			return encode(job)
		}
		if args[1] == "recover" {
			job, err := store.Recover(ctx, args[2], true)
			if err != nil {
				return err
			}
			return encode(job)
		}
		jobs, err := store.Jobs(ctx)
		if err != nil {
			return err
		}
		return encode(jobs)
	case "queue":
		if args[1] != "status" {
			if err := store.SetPaused(ctx, args[1] == "pause"); err != nil {
				return err
			}
		}
		paused, err := store.QueuePaused(ctx)
		if err != nil {
			return err
		}
		return encode(map[string]bool{"paused": paused})
	case "logs":
		logs, err := store.Logs(ctx, args[1])
		if err != nil {
			return err
		}
		return encode(logs)
	case "proof":
		proof, err := store.Proof(ctx, args[1])
		if err != nil {
			return err
		}
		return encode(proof)
	case "artifact":
		data, err := store.Artifact(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	case "status":
		job, err := store.Job(ctx, args[1])
		if err != nil {
			return err
		}
		return encode(job)
	case "serve":
		var executor worker.Executor
		liveModel := ""
		if len(args) == 2 {
			if args[1] == "--fake" {
				executor = worker.Fake{}
			} else {
				adapter, err := worker.NewOpenCode(ctx, cfg, lookup)
				if err != nil {
					return fmt.Errorf("%w: %s", queue.ErrInvalid, err.Error())
				}
				executor = adapter
				liveModel = cfg.Model
			}
		}
		token, err := operator.Token(cfg.DataDir)
		if err != nil {
			return err
		}
		serveCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var schedulerDone chan error
		campaignDone := make(chan struct{})
		go func() {
			defer close(campaignDone)
			store.RunCampaigns(serveCtx, func(err error) { fmt.Fprintln(out, "campaign reconciliation failed") })
		}()
		defer func() { cancel(); <-campaignDone }()
		err = operator.Serve(serveCtx, cfg.ListenAddr, store, token, func(address string) {
			fmt.Fprintf(out, "Forge API listening on http://%s (operator.token stored in data directory)\n", address)
			if len(args) == 2 {
				schedulerDone = make(chan error, 1)
				scheduler := worker.Scheduler{Store: store, DataDir: cfg.DataDir, Lanes: cfg.WorkerCount, Executor: executor, LiveModel: liveModel, Emit: func(event worker.Event) { _ = json.NewEncoder(out).Encode(event) }}
				go func() { schedulerDone <- scheduler.Run(serveCtx); cancel() }()
			}
		})
		cancel()
		if schedulerDone != nil {
			if workerErr := <-schedulerDone; workerErr != nil {
				return workerErr
			}
		}
		return err
	}
	return errors.New("unexpected queue command")
}
