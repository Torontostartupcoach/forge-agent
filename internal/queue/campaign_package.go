package queue

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type packageBuffer struct{ bytes.Buffer }

func (b *packageBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > MaxArtifactBytes {
		return 0, fmt.Errorf("package exceeds artifact limit")
	}
	return b.Buffer.Write(p)
}

// Package verified source without executing any project code in the controller.
// The read-only clean-install contract is run by the worker before the final
// checkpoint; extraction here verifies archive paths and required release files.
func (s *Store) packageCampaignProject(ctx context.Context, id string) (string, string, string, string, error) {
	job, err := s.Job(ctx, id)
	if err != nil {
		return "", "", "", "", err
	}
	proof, err := s.Proof(ctx, id)
	if err != nil {
		return "", "", "", "", err
	}
	p := proof.Packet
	if !p.Complete || p.Simulation || p.ResultSHA != job.Checkpoint || p.SpendMicros != 0 || p.Usage == nil || !p.Usage.Known || p.Usage.Requests == 0 || len(p.Evidence) == 0 {
		return "", "", "", "", fmt.Errorf("incomplete live campaign proof")
	}
	last := p.Evidence[len(p.Evidence)-1]
	pack, err := s.Artifact(ctx, id, last.PackHash)
	if err != nil {
		return "", "", "", "", err
	}
	repo, err := s.Repository(ctx, job.RepositoryID)
	if err != nil {
		return "", "", "", "", err
	}
	source, err := CheckoutSource(ctx, repo, job.BaseSHA)
	if err != nil || !filepath.IsAbs(source) {
		return "", "", "", "", fmt.Errorf("package source unavailable")
	}
	tmp, err := os.MkdirTemp(s.directory, "campaign-package-")
	if err != nil {
		return "", "", "", "", err
	}
	defer os.RemoveAll(tmp)
	gitDir := filepath.Join(tmp, "repo")
	if err = os.Mkdir(gitDir, 0700); err != nil {
		return "", "", "", "", err
	}
	run := func(input io.Reader, out io.Writer, args ...string) error {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "protocol.ext.allow=never", "-c", "protocol.file.allow=always", "-c", "submodule.recurse=false"}, args...)...)
		cmd.Dir = gitDir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
		cmd.Stdin = input
		cmd.Stdout = out
		cmd.Stderr = io.Discard
		return cmd.Run()
	}
	init := []string{"init", "--bare", "--quiet"}
	if len(job.BaseSHA) == 64 {
		init = append(init, "--object-format=sha256")
	}
	if err = run(nil, io.Discard, init...); err != nil {
		return "", "", "", "", err
	}
	if err = run(nil, io.Discard, "fetch", "--quiet", "--no-tags", "--depth=1", "--", source, job.BaseSHA); err != nil {
		return "", "", "", "", err
	}
	if err = run(bytes.NewReader(pack), io.Discard, "index-pack", "--stdin"); err != nil {
		return "", "", "", "", err
	}
	if err = run(nil, io.Discard, "merge-base", "--is-ancestor", job.BaseSHA, p.ResultSHA); err != nil {
		return "", "", "", "", err
	}
	var archive packageBuffer
	if err = run(nil, &archive, "archive", "--format=tar", p.ResultSHA); err != nil {
		return "", "", "", "", err
	}
	root := filepath.Join(tmp, "source")
	if err = os.Mkdir(root, 0700); err != nil {
		return "", "", "", "", err
	}
	if err = extractCampaignArchive(archive.Bytes(), root); err != nil {
		return "", "", "", "", err
	}
	// Gitleaks is a trusted runtime dependency; an unavailable scanner blocks
	// acceptance rather than silently omitting the release-source secret check.
	scanCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	config := filepath.Join(tmp, "gitleaks.toml")
	if err = os.WriteFile(config, []byte("[extend]\nuseDefault = true\n"), 0600); err != nil {
		return "", "", "", "", err
	}
	scan := exec.CommandContext(scanCtx, "gitleaks", "dir", "--redact=100", "--no-banner", "--config", config, "--gitleaks-ignore-path", tmp, "--ignore-gitleaks-allow", "--max-archive-depth", "1", root)
	scan.Dir = tmp
	scan.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "LC_ALL=C"}
	scan.Stdout = io.Discard
	scan.Stderr = io.Discard
	if err = scan.Run(); err != nil {
		return "", "", "", "", fmt.Errorf("package secret scan failed or unavailable")
	}
	bundle, err := deploymentBundle(root)
	if err != nil {
		return "", "", "", "", err
	}
	digest, err := s.putArtifact(id, bundle)
	if err != nil {
		return "", "", "", "", err
	}
	type fileReceipt struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Bytes  int    `json:"bytes"`
	}
	var files []fileReceipt
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, fileReceipt{relative, hash(body), len(body)})
		return nil
	})
	if err != nil {
		return "", "", "", "", err
	}
	// Machine-readable source receipt. The project contracts use the pinned
	// stdlib profile; deployment/runtime CVEs remain a separate image gate.
	components := []map[string]any{}
	for _, file := range files {
		components = append(components, map[string]any{"type": "file", "name": file.Path, "hashes": []map[string]string{{"alg": "SHA-256", "content": file.SHA256}}})
	}
	bom := map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
		"metadata":   map[string]any{"component": map[string]any{"type": "application", "name": "Forge campaign source", "version": p.ResultSHA, "hashes": []map[string]string{{"alg": "SHA-256", "content": digest}}}},
		"components": components}
	receipt := map[string]any{
		"source_sbom": bom, "sbom_scope": "packaged source files; runtime dependencies assessed separately",
		"schema": 1, "job_id": id, "source_commit": p.ResultSHA, "base_commit": p.BaseSHA, "plan_hash": p.PlanHash,
		"proof_sha256": proof.ArtifactHash, "package_sha256": digest, "format": "forge-python-compose-tar", "source_archive_sha256": hash(archive.Bytes()), "files": files,
		"secret_scan": "gitleaks-pass", "model": p.Model, "usage": p.Usage,
		"installation_evidence":        "approved final task CLI, HTTP and Chromium checks in proof; pinned Docker Compose recipe",
		"runtime_vulnerability_review": "separate deployment image gate; actual image build is not established by source acceptance",
	}
	body, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return "", "", "", "", err
	}
	receiptHash, err := s.putArtifact(id, body)
	if err != nil {
		return "", "", "", "", err
	}
	return proof.ArtifactHash, digest, receiptHash, p.ResultSHA, nil
}

func extractCampaignArchive(data []byte, dir string) error {
	r := tar.NewReader(bytes.NewReader(data))
	seen := map[string]bool{}
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		// Git tar archives include a global PAX comment with the commit ID.
		if h.Typeflag == tar.TypeXGlobalHeader {
			if len(h.PAXRecords) != 1 || !commitSHA.MatchString(h.PAXRecords["comment"]) {
				return fmt.Errorf("unsupported global archive metadata")
			}
			continue
		}
		name := strings.TrimSuffix(h.Name, "/")
		if !ValidFixturePath(name) || seen[name] || filepath.Base(name) == ".gitattributes" || strings.HasPrefix(filepath.Base(name), ".gitleaks") {
			return fmt.Errorf("unsafe or duplicate package path")
		}
		seen[name] = true
		target := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err = os.MkdirAll(target, 0700); err != nil {
				return err
			}
		case tar.TypeReg:
			if h.Size < 0 || h.Size > MaxArtifactBytes {
				return fmt.Errorf("invalid package member size")
			}
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(f, r, h.Size)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("unsupported source package member")
		}
	}
	for _, file := range []string{"README.md", "LICENSE", "app.py"} {
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("missing required package file %s", file)
		}
	}
	return nil
}
