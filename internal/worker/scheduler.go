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
	Store             queue.WorkerStore
	DataDir           string
	Lanes             int
	LiveModel         string
	CleanupWorkspaces bool
	Executor          Executor
	Emit              func(Event)
	mu                sync.Mutex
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
		lease, err := s.Store.ClaimMode(ctx, worker, s.Lanes, leaseTTL, s.LiveModel)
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

func (s *Scheduler) execute(parent context.Context, lease queue.Lease) (executionErr error) {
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
	repo, err := checkoutWorkspace(ctx, s.DataDir, lease, s.CleanupWorkspaces)
	if repo != "" && s.CleanupWorkspaces {
		defer func() {
			if err := removeWorkspace(filepath.Dir(repo)); err != nil {
				emit("", "workspace_cleanup_failed", "worker restart required")
				if executionErr == nil {
					executionErr = fmt.Errorf("worker workspace cleanup failed: %w", err)
				}
			}
		}()
	}
	if err == nil {
		err = restoreCheckpoint(ctx, s.Store, repo, lease)
		if err != nil {
			classification = "invalid_checkpoint"
		}
	}
	if err == nil {
		err = s.Store.MarkRunning(ctx, lease)
		if err == nil {
			target, classification = s.runTasks(ctx, lease, repo, emit)
			if target == "retry_wait" {
				backoff = time.Second
				if lease.Job.Plan.LiveExecution {
					switch classification {
					case "rate_limit":
						backoff = time.Minute
					case "transient", "idle_timeout":
						backoff = 15 * time.Second
					}
				}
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
	job, err := s.Store.WorkerJob(finishCtx, lease)
	if err == nil {
		emit("", "job_state", job.State)
	}
	return err
}

func (s *Scheduler) runTasks(ctx context.Context, lease queue.Lease, repo string, emit func(string, string, string)) (string, string) {
	job := lease.Job
	for i := job.CurrentTask; i < len(job.Plan.Tasks); i++ {
		task, ordinal, err := s.Store.BeginTask(ctx, lease)
		if err != nil {
			return "blocked", "budget_or_state_conflict"
		}
		attempt := TaskAttempt{Task: task, Ordinal: ordinal, Model: job.Plan.Model}
		if job.Plan.LiveExecution {
			attempt.Meter = &RequestMeter{
				Reserve: func(c context.Context, tokens, spend int64, source string) (int64, error) {
					return s.Store.ReserveModelRequest(c, lease, task.ID, ordinal, tokens, spend, source)
				},
				Settle: func(c context.Context, id int64, state string, input, output, spend int64) error {
					return s.Store.SettleModelRequest(c, lease, id, state, input, output, spend)
				},
			}
		}
		if ordinal > 1 {
			logs, err := s.Store.WorkerLogs(ctx, lease)
			if err != nil {
				return "blocked", "invalid_repair_evidence"
			}
			for _, previous := range logs.Attempts {
				if previous.TaskID == task.ID && previous.Ordinal == ordinal-1 {
					record := previous
					attempt.Previous = &record
				}
			}
			for _, previous := range logs.Evidence {
				if previous.TaskID == task.ID && previous.Ordinal == ordinal-1 {
					attempt.PreviousChecks = previous.Checks
				}
			}
			if attempt.Previous == nil {
				return "blocked", "invalid_repair_evidence"
			}
		}
		outcome := s.Executor.Execute(ctx, repo, attempt, func(kind string) { emit(task.ID, kind, "") })
		s.emit(Event{JobID: lease.Job.ID, Generation: lease.Generation, TaskID: task.ID, Type: "task_result", Detail: outcome.Class, ExitCode: &outcome.ExitCode})
		switch outcome.Class {
		case "success":
			if !job.Plan.RequiresVerification() {
				if err := s.Store.TaskSucceeded(ctx, lease, task.ID, ordinal); err != nil {
					return "blocked", "worker_state_conflict"
				}
				continue
			}
			if err := s.Store.MarkVerifying(ctx, lease); err != nil {
				return "blocked", "worker_state_conflict"
			}
			evidence, err := verifyTask(ctx, repo, job, i)
			if err != nil {
				return "blocked", "verification_setup_failed"
			}
			recordCtx := ctx
			stopRecord := func() {}
			if ctx.Err() != nil && evidence.classification != "" {
				recordCtx, stopRecord = context.WithTimeout(context.Background(), 5*time.Second)
			}
			recordErr := s.Store.RecordEvidence(recordCtx, lease, task.ID, ordinal, evidence.checks, evidence.commit, evidence.pack, evidence.diff)
			stopRecord()
			if recordErr != nil {
				return "blocked", "invalid_evidence"
			}
			if evidence.classification != "" {
				emit(task.ID, "verification_failed", evidence.classification)
				switch evidence.classification {
				case "verification_failed", "check_timeout", "interrupted":
					return "retry_wait", evidence.classification
				default:
					return "blocked", evidence.classification
				}
			}
			job.Checkpoint = evidence.commit
			job.CurrentTask = i + 1
			emit(task.ID, "verified_checkpoint", evidence.commit)
		case "transient", "rate_limit", "idle_timeout":
			return "retry_wait", outcome.Class
		case "policy_blocked", "ambiguous", "authentication_failed", "model_unavailable", "budget_exhausted", "usage_unknown", "malformed_event", "configuration_failed":
			return "blocked", outcome.Class
		case "interrupted":
			return "retry_wait", "interrupted"
		default:
			return "failed", "unexpected_executor_outcome"
		}
	}
	return "completed", ""
}
