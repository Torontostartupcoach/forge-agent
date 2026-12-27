// Package worker implements the trusted, local simulation worker lanes.
package worker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

var safeID = regexp.MustCompile(`^[a-f0-9]{64}$`)

func secureDirectory(parent, name string) (string, error) {
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("unsafe managed workspace")
	}
	return path, nil
}

func checkout(ctx context.Context, dataDir string, lease queue.Lease) (string, error) {
	return checkoutWorkspace(ctx, dataDir, lease, false)
}

func checkoutWorkspace(ctx context.Context, dataDir string, lease queue.Lease, cleanup bool) (result string, resultErr error) {
	if !safeID.MatchString(lease.Job.ID) || lease.Generation < 1 {
		return "", fmt.Errorf("invalid workspace identity")
	}
	source, err := queue.CheckoutSource(ctx, lease.Repository, lease.Job.BaseSHA)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	root, err = secureDirectory(root, "workspaces")
	if err != nil {
		return "", err
	}
	jobRoot, err := secureDirectory(root, lease.Job.ID)
	if err != nil {
		return "", err
	}
	// Never reuse a previous lease generation's filesystem.
	attempt := filepath.Join(jobRoot, strconv.FormatInt(lease.Generation, 10))
	if err := os.Mkdir(attempt, 0700); err != nil {
		return "", fmt.Errorf("new generation workspace unavailable")
	}
	// Only remove a generation created by this invocation; an existing
	// generation belongs to a different lease or an earlier attempt.
	if cleanup {
		defer func() {
			if resultErr != nil {
				if err := removeWorkspace(attempt); err != nil {
					resultErr = fmt.Errorf("checkout failed and workspace cleanup failed: %w", err)
				}
			}
		}()
	}
	home, err := secureDirectory(attempt, "home")
	if err != nil {
		return "", err
	}
	repo, err := secureDirectory(attempt, "repo")
	if err != nil {
		return "", err
	}
	environment := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"}
	git := func(output io.Writer, args ...string) error {
		flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "protocol.ext.allow=never", "-c", "submodule.recurse=false"}
		if filepath.IsAbs(source) {
			flags = append(flags, "-c", "protocol.file.allow=always")
		} else {
			flags = append(flags, "-c", "protocol.file.allow=never")
		}
		return command(ctx, repo, environment, output, "git", append(flags, args...)...)
	}
	initArgs := []string{"init", "--quiet"}
	if len(lease.Job.BaseSHA) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	if err := git(io.Discard, initArgs...); err != nil {
		return "", fmt.Errorf("isolated git init failed")
	}
	if err := git(io.Discard, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--depth=1", "--", source, lease.Job.BaseSHA); err != nil {
		return "", fmt.Errorf("approved commit fetch failed")
	}
	if err := git(io.Discard, "checkout", "--quiet", "--detach", "--no-recurse-submodules", lease.Job.BaseSHA); err != nil {
		return "", fmt.Errorf("approved commit checkout failed")
	}
	var output bytes.Buffer
	if err := git(&output, "rev-parse", "HEAD^{commit}"); err != nil || strings.TrimSpace(output.String()) != lease.Job.BaseSHA {
		return "", fmt.Errorf("checkout differs from approval")
	}
	if err := checkLinks(repo); err != nil {
		return "", err
	}
	return repo, nil
}

func checkLinks(repo string) error {
	return filepath.WalkDir(repo, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == filepath.Join(repo, ".git") && entry.IsDir() {
			return filepath.SkipDir
		}
		if entry.Type()&os.ModeSymlink == 0 {
			return nil
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("unresolved checkout symlink")
		}
		relative, err := filepath.Rel(repo, target)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return fmt.Errorf("checkout symlink escapes workspace")
		}
		return nil
	})
}

// removeWorkspace receives an already validated lease-generation directory.
// RemoveAll does not follow symlinks, and the parent is removed only if empty.
func removeWorkspace(attempt string) error {
	parent := filepath.Dir(attempt)
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil || resolved != parent {
		return fmt.Errorf("workspace parent changed before cleanup")
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	err = root.RemoveAll(filepath.Base(attempt))
	_ = root.Close()
	if err != nil {
		return err
	}
	_ = os.Remove(parent)
	return nil
}
