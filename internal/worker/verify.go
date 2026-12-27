package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/logging"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

type capture struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (c *capture) Write(data []byte) (int, error) {
	remaining := c.limit - c.buffer.Len()
	if remaining < 0 {
		remaining = 0
	}
	if len(data) > remaining {
		c.truncated = true
		_, _ = c.buffer.Write(data[:remaining])
	} else {
		_, _ = c.buffer.Write(data)
	}
	return len(data), nil
}

func workerEnvironment(repo string) []string {
	home := filepath.Join(filepath.Dir(repo), "home")
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home,
		"TMPDIR=" + home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"}
}

func gitOperation(ctx context.Context, repo string, input io.Reader, limit int, args ...string) ([]byte, error) {
	out := &capture{limit: limit}
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "protocol.ext.allow=never",
		"-c", "protocol.file.allow=never", "-c", "submodule.recurse=false", "-c", "commit.gpgSign=false"}
	if err := process(ctx, repo, workerEnvironment(repo), input, out, io.Discard, "git", append(flags, args...)...); err != nil {
		return nil, err
	}
	if out.truncated {
		return nil, fmt.Errorf("Git artifact exceeds size limit")
	}
	return out.buffer.Bytes(), nil
}

func gitText(ctx context.Context, repo string, args ...string) (string, error) {
	output, err := gitOperation(ctx, repo, nil, 4096, args...)
	return strings.TrimSpace(string(output)), err
}

func restoreCheckpoint(ctx context.Context, store queue.WorkerStore, repo string, lease queue.Lease) error {
	job := lease.Job
	if !job.Plan.RequiresVerification() {
		return nil
	}
	pack, err := store.WorkerCheckpoint(ctx, lease)
	if err != nil {
		return err
	}
	if len(pack) == 0 {
		return nil
	}
	if _, err := gitOperation(ctx, repo, bytes.NewReader(pack), 4096, "index-pack", "--stdin"); err != nil {
		return err
	}
	if _, err := gitOperation(ctx, repo, nil, 4096, "merge-base", "--is-ancestor", job.BaseSHA, job.Checkpoint); err != nil {
		return err
	}
	if _, err := gitOperation(ctx, repo, nil, 4096, "checkout", "--detach", "--quiet", "--no-recurse-submodules", job.Checkpoint); err != nil {
		return err
	}
	head, err := gitText(ctx, repo, "rev-parse", "HEAD^{commit}")
	if err != nil || head != job.Checkpoint {
		return fmt.Errorf("restored checkpoint differs from recorded commit")
	}
	return checkLinks(repo)
}

func runCheck(ctx context.Context, repo string, spec queue.CheckSpec) queue.CheckResult {
	result := queue.CheckResult{TaskID: spec.TaskID, CommandHash: queue.CommandHash(spec.Args), ExitCode: 0}
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	output := &capture{limit: queue.MaxCheckOutput}
	err := process(checkCtx, repo, workerEnvironment(repo), nil, output, output, spec.Args[0], spec.Args[1:]...)
	result.Output = logging.NewRedactor().Text(strings.ToValidUTF8(output.buffer.String(), "�"))
	// Bound redacted output as well as raw output.
	if len(result.Output) > queue.MaxCheckOutput*2 {
		result.Output = strings.ToValidUTF8(result.Output[:queue.MaxCheckOutput*2], "")
		output.truncated = true
	}
	result.Truncated = output.truncated
	if err != nil {
		result.ExitCode = -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			result.ExitCode = exit.ExitCode()
		}
		switch {
		case ctx.Err() != nil:
			result.ErrorClass = "interrupted"
		case checkCtx.Err() != nil:
			result.ErrorClass = "check_timeout"
		case errors.As(err, &exit):
			result.ErrorClass = "verification_failed"
		default:
			result.ErrorClass = "command_unavailable"
		}
	}
	return result
}

type verificationResult struct {
	checks         []queue.CheckResult
	commit         string
	pack, diff     []byte
	classification string
}

func verifyTask(ctx context.Context, repo string, job queue.Job, index int) (verificationResult, error) {
	var result verificationResult
	if err := checkLinks(repo); err != nil {
		return result, err
	}
	parent, err := gitText(ctx, repo, "rev-parse", "HEAD^{commit}")
	if err != nil {
		return result, err
	}
	expectedParent := job.BaseSHA
	if job.Checkpoint != "" {
		expectedParent = job.Checkpoint
	}
	if parent != expectedParent {
		return result, fmt.Errorf("candidate parent differs from checkpoint")
	}
	if _, err := gitOperation(ctx, repo, nil, 4096, "add", "--all"); err != nil {
		return result, err
	}
	tree, err := gitText(ctx, repo, "write-tree")
	if err != nil {
		return result, err
	}
	for _, spec := range queue.ExpectedChecks(job.Plan, index) {
		check := runCheck(ctx, repo, spec)
		result.checks = append(result.checks, check)
		if check.ExitCode != 0 || check.ErrorClass != "" {
			result.classification = check.ErrorClass
			return result, nil
		}
	}
	// The exact staged tree must still be the tree the checks evaluated.
	// Tests may create ignored build outputs, but modifying tracked/index
	// contents or adding unexpected files invalidates the candidate.
	after, err := gitText(ctx, repo, "write-tree")
	head, headErr := gitText(ctx, repo, "rev-parse", "HEAD^{commit}")
	untracked, untrackedErr := gitText(ctx, repo, "ls-files", "--others", "--exclude-standard")
	_, dirtyErr := gitOperation(ctx, repo, nil, 4096, "diff", "--quiet", "--")
	if err != nil || headErr != nil || untrackedErr != nil || dirtyErr != nil || after != tree || head != parent || untracked != "" || checkLinks(repo) != nil {
		result.classification = "verification_mutated_candidate"
		result.checks[len(result.checks)-1].ErrorClass = result.classification
		return result, nil
	}
	if _, err := gitOperation(ctx, repo, nil, 4096, "-c", "user.name=Forge", "-c", "user.email=forge@example.invalid",
		"commit", "--quiet", "--no-gpg-sign", "--allow-empty", "-m", "forge: verified "+job.Plan.Tasks[index].ID); err != nil {
		result.classification = "checkpoint_failed"
		result.checks[len(result.checks)-1].ErrorClass = result.classification
		return result, nil
	}
	commit, err := gitText(ctx, repo, "rev-parse", "HEAD^{commit}")
	actualTree, treeErr := gitText(ctx, repo, "rev-parse", "HEAD^{tree}")
	if err != nil || treeErr != nil || actualTree != tree {
		result.classification = "checkpoint_failed"
		result.checks[len(result.checks)-1].ErrorClass = result.classification
		return result, nil
	}
	pack, err := gitOperation(ctx, repo, strings.NewReader(commit+"\n^"+job.BaseSHA+"\n"), queue.MaxArtifactBytes, "pack-objects", "--stdout", "--revs")
	if err != nil {
		result.classification = "checkpoint_failed"
		result.checks[len(result.checks)-1].ErrorClass = result.classification
		return result, nil
	}
	diff, err := gitOperation(ctx, repo, nil, queue.MaxArtifactBytes, "diff", "--binary", "--no-ext-diff", "--no-textconv", job.BaseSHA, commit, "--")
	if err != nil {
		result.classification = "checkpoint_failed"
		result.checks[len(result.checks)-1].ErrorClass = result.classification
		return result, nil
	}
	result.commit, result.pack, result.diff = commit, pack, diff
	return result, nil
}
