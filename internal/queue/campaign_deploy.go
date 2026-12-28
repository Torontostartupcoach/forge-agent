package queue

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Deployment files are Forge-owned, never taken from the candidate repository.
// The source is copied into a subdirectory so repository Docker configuration
// cannot change the build recipe.
const campaignDockerfile = `FROM python:3.13-slim-trixie@sha256:8ecf205d1da0963036b80808e1d91b2a92c6eb305ecf9e663b5b4934e33d0f1f
RUN mkdir -p /data /app && chown 10001:10001 /data
COPY --chown=10001:10001 app/ /app/
USER 10001:10001
WORKDIR /app
ENV FORGE_APP_HOST=0.0.0.0 PYTHONDONTWRITEBYTECODE=1
EXPOSE 8080
CMD ["python3","-I","/app/app.py","--db","/data/state.sqlite","serve","8080"]
`

const campaignCompose = `services:
  app:
    build:
      context: .
      dockerfile: Dockerfile
      network: none
    init: true
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    mem_limit: 256m
    pids_limit: 128
    tmpfs:
      - /tmp:size=32m,uid=10001,gid=10001,mode=0700
    ports:
      - "127.0.0.1:${FORGE_APP_PORT:-8080}:8080"
    volumes:
      - state:/data
    healthcheck:
      test: ["CMD","python3","-I","-c","import urllib.request; urllib.request.urlopen('http://127.0.0.1:8080/',timeout=2).close()"]
      interval: 5s
      timeout: 3s
      retries: 10
volumes:
  state:
`

const campaignInstall = `# Forge deployment

Extract the archive into a new directory and run docker compose up -d --build --wait.
Open http://127.0.0.1:8080 (set FORGE_APP_PORT to choose another local port).
Data is persisted in the named state volume. Use docker compose stop before
backing up the volume. docker compose down retains the volume; avoid down -v.
The app's own README is in app/README.md. This is a local-only application.
`

func deploymentBundle(root string) ([]byte, error) {
	var buffer packageBuffer
	w := tar.NewWriter(&buffer)
	write := func(name string, mode int64, body []byte) error {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := w.Write(body)
		return err
	}
	for _, file := range []struct{ name, contents string }{
		{"Dockerfile", campaignDockerfile}, {"compose.yaml", campaignCompose}, {"INSTALL.md", campaignInstall},
	} {
		if err := write(file.name, 0644, []byte(file.contents)); err != nil {
			return nil, err
		}
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		body, err := io.ReadAll(io.LimitReader(f, MaxArtifactBytes+1))
		if err != nil {
			return err
		}
		return write("app/"+filepath.ToSlash(relative), 0644, body)
	})
	if err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// DeploymentReport is submitted by the separately authorized host packager.
// The coding worker has neither the operator credential nor Docker access.
type DeploymentReport struct {
	PackageHash string `json:"package_hash"`
	ImageID     string `json:"image_id,omitempty"`
	Passed      bool   `json:"passed"`
	Restarted   bool   `json:"restarted"`
}

func (s *Store) RecordDeployment(ctx context.Context, campaignID, projectID string, report DeploymentReport) error {
	if len(report.PackageHash) != 64 || !commitSHA.MatchString(report.PackageHash) || (report.Passed && (!report.Restarted || !strings.HasPrefix(report.ImageID, "sha256:") || len(report.ImageID) != 71 || !commitSHA.MatchString(strings.TrimPrefix(report.ImageID, "sha256:")))) || (!report.Passed && (report.Restarted || report.ImageID != "")) {
		return ErrInvalid
	}
	c, err := s.Campaign(ctx, campaignID)
	if err != nil {
		return err
	}
	if !c.Manifest.RequireDeployment {
		return ErrConflict
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	for _, p := range c.Projects {
		if p.ID != projectID {
			continue
		}
		if p.PackageHash != report.PackageHash {
			return ErrConflict
		}
		if p.Deployment != nil {
			if *p.Deployment == report {
				return nil
			}
			return ErrConflict
		}
		if p.State != "deployment_pending" {
			return ErrConflict
		}
		message := ""
		if !report.Passed {
			message = "Docker deployment verification failed"
		}
		result, err := s.db.ExecContext(ctx, "UPDATE campaign_projects SET deployment_json=?,error=? WHERE campaign_id=? AND project_id=? AND package_hash=? AND deployment_json=''", string(body), message, campaignID, projectID, report.PackageHash)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return ErrConflict
		}
		return nil
	}
	return ErrNotFound
}
