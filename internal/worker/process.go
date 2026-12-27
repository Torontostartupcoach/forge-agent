package worker

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// command executes a subprocess in a separate process group. Cancellation
// terminates the entire group, including helpers that the command spawned.
func command(ctx context.Context, dir string, environment []string, output io.Writer, executable string, args ...string) error {
	return process(ctx, dir, environment, nil, output, io.Discard, executable, args...)
}

func process(ctx context.Context, dir string, environment []string, input io.Reader, output, stderr io.Writer, executable string, args ...string) error {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = dir
	cmd.Env = environment
	cmd.Stdin = input
	cmd.Stdout = output
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	err := cmd.Wait()
	// The task owns this group; stop any background children before the worker acknowledges exit.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	return err
}
