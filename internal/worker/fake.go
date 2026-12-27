package worker

import (
	"context"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

type Event struct {
	JobID      string `json:"job_id"`
	Generation int64  `json:"generation"`
	TaskID     string `json:"task_id,omitempty"`
	Type       string `json:"type"`
	Detail     string `json:"detail,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
}

// Executor returns a classified result. It receives no store or operator
// credential. Phase 3 ships only a deterministic simulation implementation.
type Result struct {
	Class    string
	ExitCode int
}

type Executor interface {
	Execute(context.Context, string, queue.Task, int, func(string)) Result
}

type Fake struct{}

func (Fake) Execute(ctx context.Context, _ string, task queue.Task, ordinal int, emit func(string)) Result {
	emit("simulation_started")
	delay := time.Duration(task.FakeDelayMS) * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return Result{"interrupted", 130}
	case <-timer.C:
	}
	switch task.FakeOutcome {
	case "blocked":
		return Result{"policy_blocked", 77}
	case "retry_always":
		return Result{"transient", 75}
	case "retry_once":
		if ordinal == 1 {
			return Result{"transient", 75}
		}
	}
	emit("simulation_succeeded")
	return Result{"success", 0}
}
