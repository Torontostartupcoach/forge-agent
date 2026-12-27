package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

const leaseTTL = 6 * time.Second
const pollInterval = 200 * time.Millisecond

type Scheduler struct {
	Store    *queue.Store
	DataDir  string
	Lanes    int
	Executor Executor
	Emit     func(Event)
	mu       sync.Mutex
}

func (s *Scheduler) emit(event Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Emit != nil {
		s.Emit(event)
	}
}

// Run owns the one local scheduler lock. Each lane has a private credential;
// the fake executor receives only its job-specific checkout and task.
func (s *Scheduler) Run(ctx context.Context) error {
	if s.Lanes < 1 || s.Lanes > 64 || s.Executor == nil {
		return fmt.Errorf("invalid simulation scheduler configuration")
	}
	lock, err := os.OpenFile(filepath.Join(s.DataDir, "scheduler.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("scheduler already active")
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := s.Store.Expire(runCtx); err != nil {
		return err
	}
	var wg sync.WaitGroup
	failures := make(chan error, s.Lanes+1)
	for i := 0; i < s.Lanes; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.lane(runCtx); err != nil && !errors.Is(err, context.Canceled) {
				failures <- err
				cancel()
			}
		}()
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	var result error
loop:
	for {
		select {
		case <-runCtx.Done():
			break loop
		case err := <-failures:
			result = err
			cancel()
			break loop
		case <-ticker.C:
			if err := s.Store.Expire(runCtx); err != nil && runCtx.Err() == nil {
				result = err
				cancel()
				break loop
			}
		}
	}
	cancel()
	wg.Wait()
	if result == nil {
		select {
		case result = <-failures:
		default:
		}
	}
	return result
}

func (s *Scheduler) lane(ctx context.Context) error {
	worker, err := s.Store.RegisterWorker(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Store.RetireWorker(cleanup, worker)
	}()
	for ctx.Err() == nil {
		lease, err := s.Store.Claim(ctx, worker, s.Lanes, leaseTTL)
		if errors.Is(err, queue.ErrNoJob) {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(pollInterval):
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := s.execute(ctx, lease); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) execute(parent context.Context, lease queue.Lease) error {
	started, err := time.Parse(time.RFC3339Nano, lease.Job.StartedAt)
	if err != nil {
		return err
	}
	deadline := started.Add(time.Duration(lease.Job.Plan.Budget.MaxSeconds) * time.Second)
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatCtx.Done():
				return
			case <-ticker.C:
				heartbeatRequest, stop := context.WithTimeout(heartbeatCtx, 2*time.Second)
				state, err := s.Store.Heartbeat(heartbeatRequest, lease, leaseTTL)
				stop()
				if err != nil || state == "cancelling" || state == "blocked" {
					cancel()
					return
				}
			}
		}
	}()
	emit := func(task, kind, detail string) {
		s.emit(Event{JobID: lease.Job.ID, Generation: lease.Generation, TaskID: task, Type: kind, Detail: detail})
	}
	emit("", "claimed", "")
	target, classification := "blocked", "checkout_failed"
	backoff := time.Duration(0)
	repo, err := checkout(ctx, s.DataDir, lease)
	if err == nil {
		err = s.Store.MarkRunning(ctx, lease)
		if err == nil {
			target, classification = s.runTasks(ctx, lease, repo, emit)
			if target == "retry_wait" {
				backoff = time.Second
			}
		} else {
			classification = "worker_state_conflict"
		}
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			target, classification = "blocked", "duration_exhausted"
		} else {
			target, classification = "retry_wait", "interrupted"
			backoff = time.Second
		}
	}
	stopHeartbeat()
	<-heartbeatDone
	// The context that cancelled the executor must not prevent durable
	// acknowledgement. All child commands have already returned.
	finishCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	err = s.Store.Finish(finishCtx, lease, target, classification, backoff)
	if errors.Is(err, queue.ErrConflict) {
		emit("", "lease_fenced", "stale acknowledgement rejected")
		return nil
	}
	if err != nil {
		return err
	}
	job, err := s.Store.Job(finishCtx, lease.Job.ID)
	if err == nil {
		emit("", "job_state", job.State)
	}
	return err
}

func (s *Scheduler) runTasks(ctx context.Context, lease queue.Lease, repo string, emit func(string, string, string)) (string, string) {
	for i := lease.Job.CurrentTask; i < len(lease.Job.Plan.Tasks); i++ {
		task, ordinal, err := s.Store.BeginTask(ctx, lease)
		if err != nil {
			return "blocked", "budget_or_state_conflict"
		}
		outcome := s.Executor.Execute(ctx, repo, task, ordinal, func(kind string) { emit(task.ID, kind, "") })
		s.emit(Event{JobID: lease.Job.ID, Generation: lease.Generation, TaskID: task.ID, Type: "task_result", Detail: outcome.Class, ExitCode: &outcome.ExitCode})
		switch outcome.Class {
		case "success":
			if err := s.Store.TaskSucceeded(ctx, lease, task.ID, ordinal); err != nil {
				return "blocked", "worker_state_conflict"
			}
		case "transient":
			return "retry_wait", "transient"
		case "policy_blocked":
			return "blocked", "policy_blocked"
		case "interrupted":
			return "retry_wait", "interrupted"
		default:
			return "failed", "unexpected_executor_outcome"
		}
	}
	return "completed", ""
}
