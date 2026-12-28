package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/config"
	"github.com/Torontostartupcoach/forge-agent/internal/operator"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
	"github.com/Torontostartupcoach/forge-agent/internal/worker"
)

func configuredLanes(cfg config.Config, lookup config.Lookup) ([]queue.Lane, error) {
	var lanes []queue.Lane
	for i := 1; i <= cfg.WorkerCount; i++ {
		socket, _ := lookup(fmt.Sprintf("FORGE_LANE_%d_SOCKET", i))
		model, _ := lookup(fmt.Sprintf("FORGE_LANE_%d_MODEL", i))
		if !filepath.IsAbs(socket) {
			return nil, fmt.Errorf("explicit lane socket required")
		}
		auto, _ := lookup("FORGE_AUTO_RECOVER")
		lanes = append(lanes, queue.Lane{Socket: socket, Model: model, AutoRecover: auto == "1" && model != ""})
	}
	return lanes, nil
}
func containerCommand(ctx context.Context, command string, out io.Writer, cfg config.Config, lookup config.Lookup) error {
	switch command {
	case "worker", "worker-health":
		socket, _ := lookup("FORGE_WORKER_SOCKET")
		if !filepath.IsAbs(socket) {
			return fmt.Errorf("explicit worker socket required")
		}
		remote := queue.NewRemote(socket, cfg.Model)
		if command == "worker-health" {
			check, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return remote.Health(check)
		}
		auto, _ := lookup("FORGE_AUTO_RECOVER")
		if auto == "1" && cfg.Model != "" {
			lock, err := os.Open(socket + ".lock")
			if err != nil {
				return err
			}
			defer lock.Close()
			if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				return fmt.Errorf("exclusive lane already occupied")
			}
			defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			remote.Exclusive = true
		}
		if cfg.WorkerCount != 1 {
			return fmt.Errorf("container worker must have one lane")
		}
		if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
			return err
		}
		var executor worker.Executor = worker.Fake{}
		if cfg.Model != "" {
			adapter, err := worker.NewOpenCode(ctx, cfg, lookup)
			if err != nil {
				return err
			}
			executor = adapter
		}
		fmt.Fprintln(out, "Forge worker ready")
		scheduler := worker.Scheduler{Store: remote, DataDir: cfg.DataDir, Lanes: 1, LiveModel: cfg.Model, CleanupWorkspaces: true, Executor: executor, Emit: func(event worker.Event) { _ = json.NewEncoder(out).Encode(event) }}
		return scheduler.Run(ctx)
	case "health":
		check, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		token, err := operator.Token(cfg.DataDir)
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(check, http.MethodGet, "http://"+cfg.ListenAddr+"/v1/health", nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return fmt.Errorf("controller health unavailable")
		}
		response.Body.Close()
		if response.StatusCode != 200 {
			return fmt.Errorf("controller unhealthy")
		}
		lanes, err := configuredLanes(cfg, lookup)
		if err != nil {
			return err
		}
		for _, lane := range lanes {
			if err := queue.NewRemote(lane.Socket, lane.Model).Health(check); err != nil {
				return err
			}
		}
		return nil
	case "controller":
		if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
			return err
		}
		lock, err := os.OpenFile(filepath.Join(cfg.DataDir, "controller.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return fmt.Errorf("controller already active")
		}
		defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		store, err := queue.Open(ctx, cfg.DataDir)
		if err != nil {
			return err
		}
		defer store.Close()
		token, err := operator.Token(cfg.DataDir)
		if err != nil {
			return err
		}
		lanes, err := configuredLanes(cfg, lookup)
		if err != nil {
			return err
		}
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		ready := make(chan struct{})
		laneDone := make(chan error, 1)
		go func() { laneDone <- store.ServeLanes(run, lanes, cfg.WorkerCount, func() { close(ready) }); cancel() }()
		select {
		case <-ready:
		case err := <-laneDone:
			return err
		case <-run.Done():
			return <-laneDone
		}
		campaignDone := make(chan struct{})
		go func() {
			defer close(campaignDone)
			store.RunCampaigns(run, func(err error) { fmt.Fprintln(out, "campaign reconciliation failed") })
		}()
		defer func() { cancel(); <-campaignDone }()
		err = operator.ServeContainer(run, cfg.ListenAddr, store, token, func(address string) {
			fmt.Fprintf(out, "Forge controller ready on %s (operator.token in data volume)\n", address)
		})
		cancel()
		laneErr := <-laneDone
		if err != nil {
			return err
		}
		return laneErr
	}
	return errors.New("unknown container command")
}
