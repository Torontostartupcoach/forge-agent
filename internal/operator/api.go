// Package operator exposes the authenticated local queue API.
package operator

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

const maxBody = 1 << 20

// Decode enforces the same bounded strict JSON contract for local CLI and API.
func Decode(reader io.Reader, target any) error {
	limited := &io.LimitedReader{R: reader, N: maxBody + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: invalid JSON input", queue.ErrInvalid)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF || limited.N == 0 {
		return fmt.Errorf("%w: require one JSON object within 1 MiB", queue.ErrInvalid)
	}
	return nil
}

func Handler(store *queue.Store, token string) http.Handler {
	mux := http.NewServeMux()
	dashboard := Dashboard(store, token)
	mux.HandleFunc("POST /v1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		var manifest queue.CampaignManifest
		if err := Decode(r.Body, &manifest); err != nil {
			respond(w, nil, err)
			return
		}
		campaign, err := store.CreateCampaign(r.Context(), manifest)
		respond(w, campaign, err)
	})
	mux.HandleFunc("GET /v1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		campaigns, err := store.Campaigns(r.Context())
		respond(w, campaigns, err)
	})
	mux.HandleFunc("GET /v1/campaigns/{id}", func(w http.ResponseWriter, r *http.Request) {
		campaign, err := store.Campaign(r.Context(), r.PathValue("id"))
		respond(w, campaign, err)
	})

	mux.HandleFunc("POST /v1/campaigns/{id}/projects/{project}/deployment", func(w http.ResponseWriter, r *http.Request) {
		var report queue.DeploymentReport
		if err := Decode(r.Body, &report); err != nil {
			respond(w, nil, err)
			return
		}
		err := store.RecordDeployment(r.Context(), r.PathValue("id"), r.PathValue("project"), report)
		respond(w, map[string]bool{"recorded": err == nil}, err)
	})

	mux.HandleFunc("POST /v1/repositories", func(w http.ResponseWriter, r *http.Request) {
		var request queue.RegisterRequest
		if err := Decode(r.Body, &request); err != nil {
			respond(w, nil, err)
			return
		}
		repo, err := store.Register(r.Context(), request)
		respond(w, repo, err)
	})
	mux.HandleFunc("POST /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		var request queue.SubmitRequest
		if err := Decode(r.Body, &request); err != nil {
			respond(w, nil, err)
			return
		}
		job, err := store.Submit(r.Context(), request)
		respond(w, job, err)
	})
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := store.Jobs(r.Context())
		respond(w, jobs, err)
	})
	mux.HandleFunc("GET /v1/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		job, err := store.Job(r.Context(), r.PathValue("id"))
		respond(w, job, err)
	})
	mux.HandleFunc("GET /v1/jobs/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		logs, err := store.Logs(r.Context(), r.PathValue("id"))
		respond(w, logs, err)
	})
	mux.HandleFunc("GET /v1/jobs/{id}/proof", func(w http.ResponseWriter, r *http.Request) {
		proof, err := store.Proof(r.Context(), r.PathValue("id"))
		respond(w, proof, err)
	})
	mux.HandleFunc("GET /v1/jobs/{id}/artifacts/{digest}", func(w http.ResponseWriter, r *http.Request) {
		data, err := store.Artifact(r.Context(), r.PathValue("id"), r.PathValue("digest"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
	mux.HandleFunc("GET /v1/queue", func(w http.ResponseWriter, r *http.Request) {
		paused, err := store.QueuePaused(r.Context())
		respond(w, map[string]bool{"paused": paused}, err)
	})
	mux.HandleFunc("POST /v1/queue/{action}", func(w http.ResponseWriter, r *http.Request) {
		action := r.PathValue("action")
		if action != "pause" && action != "resume" {
			respond(w, nil, queue.ErrNotFound)
			return
		}
		err := store.SetPaused(r.Context(), action == "pause")
		respond(w, map[string]bool{"paused": action == "pause"}, err)
	})
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		job, err := store.Cancel(r.Context(), r.PathValue("id"))
		respond(w, job, err)
	})
	mux.HandleFunc("POST /v1/jobs/{id}/recover", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ConfirmedStopped bool `json:"confirmed_stopped"`
		}
		if err := Decode(r.Body, &input); err != nil {
			respond(w, nil, err)
			return
		}
		job, err := store.Recover(r.Context(), r.PathValue("id"), input.ConfirmedStopped)
		respond(w, job, err)
	})
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]string{"status": "ok"}, nil)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, dashboardRoot, http.StatusSeeOther)
			return
		}
		if r.URL.Path == "/dashboard" {
			http.Redirect(w, r, dashboardRoot, http.StatusSeeOther)
			return
		}
		if strings.HasPrefix(r.URL.Path, dashboardRoot) {
			dashboard.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		mux.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, value any, err error) {
	code := http.StatusOK
	if err != nil {
		message := "queue operation failed"
		switch {
		case errors.Is(err, queue.ErrInvalid):
			code = http.StatusBadRequest
			message = err.Error()
		case errors.Is(err, queue.ErrNotFound):
			code = http.StatusNotFound
			message = "not found"
		case errors.Is(err, queue.ErrConflict):
			code = http.StatusConflict
			message = err.Error()
		default:
			code = http.StatusInternalServerError
		}
		value = map[string]string{"error": message}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

// Token creates a random operator credential using a private, atomic file.
func Token(directory string) (string, error) {
	path := filepath.Join(directory, "operator.token")
	read := func() (string, error) {
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return "", fmt.Errorf("operator token must be a private regular file")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		value := strings.TrimSpace(string(raw))
		decoded, err := hex.DecodeString(value)
		if err != nil || len(decoded) != 32 {
			return "", fmt.Errorf("invalid operator token file")
		}
		return value, nil
	}
	if value, err := read(); err == nil {
		return value, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	value := hex.EncodeToString(random[:])
	file, err := os.CreateTemp(directory, ".operator-token-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(value + "\n"); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Link(file.Name(), path); err != nil && !os.IsExist(err) {
		return "", err
	}
	return read()
}

func Serve(ctx context.Context, address string, store *queue.Store, token string, ready func(string)) error {
	return serve(ctx, address, store, token, ready, false)
}

// ServeContainer listens on the container interface; Compose publishes it only to host loopback.
func ServeContainer(ctx context.Context, address string, store *queue.Store, token string, ready func(string)) error {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	return serve(ctx, net.JoinHostPort("0.0.0.0", port), store, token, ready, true)
}

func serve(ctx context.Context, address string, store *queue.Store, token string, ready func(string), container bool) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	if !container && !listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		return fmt.Errorf("API must bind to loopback")
	}
	server := &http.Server{Handler: Handler(store, token), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 35 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	ready(listener.Addr().String())
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	select {
	case err := <-stopped:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		err := <-stopped
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
