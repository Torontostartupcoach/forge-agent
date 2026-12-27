package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

type TaskAttempt struct {
	Task           queue.Task
	Ordinal        int
	Previous       *queue.AttemptRecord
	PreviousChecks []queue.CheckResult
	Model          string
	Meter          *RequestMeter
}
type Executor interface {
	Execute(context.Context, string, TaskAttempt, func(string)) Result
}

type Fake struct{}

func (Fake) Execute(ctx context.Context, repo string, attempt TaskAttempt, emit func(string)) Result {
	task, ordinal := attempt.Task, attempt.Ordinal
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
	case "ambiguous":
		return Result{"ambiguous", 77}
	case "rate_limit":
		return Result{"rate_limit", 75}
	case "idle_timeout":
		return Result{"idle_timeout", 124}
	case "retry_always":
		return Result{"transient", 75}
	case "retry_once":
		if ordinal == 1 {
			return Result{"transient", 75}
		}
	}
	if task.FakeWrite != nil {
		if err := writeFixture(repo, *task.FakeWrite, ordinal); err != nil {
			return Result{"policy_blocked", 77}
		}
	}
	emit("simulation_succeeded")
	return Result{"success", 0}
}

func writeFixture(repo string, fixture queue.FakeWrite, ordinal int) error {
	if !queue.ValidFixturePath(fixture.Path) {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	parts := strings.Split(fixture.Path, string(filepath.Separator))
	for i := 1; i < len(parts); i++ {
		parent := filepath.Join(parts[:i]...)
		if err := root.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() {
			return os.ErrInvalid
		}
	}
	if info, err := root.Lstat(fixture.Path); err == nil {
		if !info.Mode().IsRegular() {
			return os.ErrInvalid
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	content := fixture.Content
	if ordinal == 1 && fixture.FirstContent != nil {
		content = *fixture.FirstContent
	}
	file, err := root.OpenFile(fixture.Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
