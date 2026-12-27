package queue

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

var sourcePath = regexp.MustCompile(`^/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+$`)

func canonicalURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || u.Port() != "" ||
		!sourcePath.MatchString(strings.TrimSuffix(u.Path, "/")) {
		return "", false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return "", false
		}
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if u.Host == "github.com" {
		u.Path = strings.ToLower(u.Path)
	}
	return u.String(), true
}

func originIdentity(origin string) (string, bool) {
	if strings.HasPrefix(origin, "git@github.com:") {
		origin = "https://github.com/" + strings.TrimPrefix(origin, "git@github.com:")
	} else if strings.HasPrefix(origin, "ssh://git@github.com/") {
		origin = "https://github.com/" + strings.TrimPrefix(origin, "ssh://git@github.com/")
	}
	return canonicalURL(origin)
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "protocol.ext.allow=never", "-c", "protocol.file.allow=never"}, args...)...)
	if dir == "" {
		dir = "/"
	}
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"}
	output, err := cmd.Output()
	if err != nil {
		return "", invalid("Git repository/ref could not be verified")
	}
	return strings.TrimSpace(string(output)), nil
}

func canonicalRepository(ctx context.Context, request RegisterRequest) (RegisterRequest, string, error) {
	if (!strings.HasPrefix(request.Ref, "refs/heads/") && !strings.HasPrefix(request.Ref, "refs/tags/")) ||
		len(request.Ref) > 256 {
		return request, "", invalid("ref must be an explicit refs/heads or refs/tags name")
	}
	if _, err := git(ctx, "", "check-ref-format", request.Ref); err != nil {
		return request, "", err
	}
	if len(request.Models) == 0 || len(request.Models) > 100 {
		return request, "", invalid("require approved models")
	}
	request.Models = slices.Clone(request.Models)
	slices.Sort(request.Models)
	for i, model := range request.Models {
		if !validModel(model) || (i > 0 && model == request.Models[i-1]) {
			return request, "", invalid("invalid or duplicate approved model")
		}
	}
	if remote, ok := canonicalURL(request.Source); ok {
		if strings.HasPrefix(remote, "https://github.com/") {
			request.Source = remote
		}
		return request, remote, nil
	}
	if !filepath.IsAbs(request.Source) || slices.Contains(strings.Split(request.Source, string(filepath.Separator)), "..") {
		return request, "", invalid("source must be an absolute Git checkout path or credential-free HTTPS Git URL")
	}
	path, err := filepath.EvalSymlinks(request.Source)
	if err != nil {
		return request, "", invalid("repository path does not exist")
	}
	if err := approvedSourcePath(path); err != nil {
		return request, "", err
	}
	root, err := git(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil {
		return request, "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil || root != path {
		return request, "", invalid("source must name the repository root")
	}
	common, err := git(ctx, root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return request, "", err
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return request, "", invalid("Git common directory is invalid")
	}
	if err := approvedSourcePath(common); err != nil {
		return request, "", err
	}
	request.Source = root
	identity := "local:" + common
	if origin, err := git(ctx, root, "config", "--local", "--get", "remote.origin.url"); err == nil {
		if remote, ok := originIdentity(origin); ok {
			identity = remote
		}
	}
	return request, identity, nil
}

func validateBase(ctx context.Context, repository Repository, sha string) error {
	if _, ok := canonicalURL(repository.Source); ok {
		// Remote approval pins the advertised ref tip. Never clone or run a model during intake.
		refs, err := git(ctx, "", "ls-remote", "--exit-code", "--", repository.Source, repository.Ref, repository.Ref+"^{}")
		if err != nil {
			return err
		}
		tip := ""
		for _, line := range strings.Split(refs, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == repository.Ref+"^{}" {
				tip = fields[0]
				break
			}
			if len(fields) == 2 && fields[1] == repository.Ref {
				tip = fields[0]
			}
		}
		if tip != sha {
			return invalid("base SHA does not match the approved remote ref tip")
		}
		return nil
	}
	// Recheck the registered identity in case the path was replaced.
	_, identity, err := canonicalRepository(ctx, repository.RegisterRequest)
	if err != nil || identity != repository.Identity {
		return invalid("registered repository identity changed")
	}
	tip, err := git(ctx, repository.Source, "rev-parse", "--verify", repository.Ref+"^{commit}")
	if err != nil || tip != sha {
		return invalid("base SHA does not match the approved local ref tip")
	}
	return nil
}

// CheckoutSource revalidates authorization and rejects dirty local sources.
// A pinned commit may remain valid after the registered branch advances.
func CheckoutSource(ctx context.Context, repository Repository, sha string) (string, error) {
	if !repository.Enabled || !commitSHA.MatchString(sha) {
		return "", invalid("repository or base is not approved")
	}
	if _, ok := canonicalURL(repository.Source); ok {
		return repository.Source, nil
	}
	registered, identity, err := canonicalRepository(ctx, repository.RegisterRequest)
	if err != nil || registered.Source != repository.Source || identity != repository.Identity {
		return "", invalid("registered repository identity changed")
	}
	dirty, err := git(ctx, repository.Source, "status", "--porcelain", "--untracked-files=all")
	if err != nil || dirty != "" {
		return "", invalid("registered local repository must be clean")
	}
	commit, err := git(ctx, repository.Source, "rev-parse", "--verify", sha+"^{commit}")
	if err != nil || commit != sha {
		return "", invalid("approved commit no longer available")
	}
	return repository.Source, nil
}

// Container deployments use a dedicated source volume. Resolve both the work
// tree and common Git directory before allowing any local repository access.
func approvedSourcePath(path string) error {
	root := os.Getenv("FORGE_SOURCE_ROOT")
	if root == "" {
		return nil
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) == "/" {
		return invalid("invalid configured source directory")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return invalid("configured source directory unavailable")
	}
	rel, err := filepath.Rel(resolved, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return invalid("local repository must be inside the configured source directory")
	}
	return nil
}
