package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const workerMessageLimit = 64 << 20
const remoteLeaseTTL = 6 * time.Second

// The socket mount is the registration capability for a single trusted lane.
// Its model and overall concurrency limit are assigned by the controller.
type Lane struct {
	Socket, Model string
	AutoRecover   bool
}

type workerMessage struct {
	Exclusive                                                                                                     bool
	Action, WorkerID, Credential, JobID, RepositoryID, TaskID, Target, Classification, Commit, PriceSource, State string
	Generation, RequestID, Tokens, Spend, Input, Output                                                           int64
	Ordinal                                                                                                       int
	Backoff                                                                                                       time.Duration
	Checks                                                                                                        []CheckResult
	Pack, Diff                                                                                                    []byte
}
type workerReply struct {
	Error, Credential, State string
	Worker                   Worker
	Lease                    Lease
	Job                      Job
	Task                     Task
	Ordinal                  int
	RequestID                int64
	Logs                     JobLogs
	Pack                     []byte
}

// A lane may have at most one current worker registration. The controller's
// durable claim transaction still enforces the global cap and repo fencing.
type laneHandler struct {
	store         *Store
	model         string
	cap           int
	mu            sync.Mutex
	current       Worker
	exclusiveLane string
}

func (h *laneHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/worker" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "request content type", http.StatusBadRequest)
		return
	}
	var m workerMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, workerMessageLimit))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&m) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid worker request", http.StatusBadRequest)
		return
	}
	result, err := h.dispatch(r.Context(), m)
	if err != nil {
		switch {
		case errors.Is(err, ErrNoJob):
			result.Error = "no_job"
		case errors.Is(err, ErrConflict):
			result.Error = "conflict"
		case errors.Is(err, ErrInvalid):
			result.Error = "invalid"
		case errors.Is(err, ErrNotFound):
			result.Error = "not_found"
		case errors.Is(err, ErrUsageUnknown):
			result.Error = "usage_unknown"
		case errors.Is(err, ErrBudgetExceeded):
			result.Error = "budget_exceeded"
		default:
			result.Error = "operation_failed"
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
}

func (h *laneHandler) dispatch(ctx context.Context, m workerMessage) (workerReply, error) {
	var reply workerReply
	if m.Action == "health" {
		return reply, nil
	}
	w := Worker{ID: m.WorkerID, credential: m.Credential}
	if m.Action == "register" {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.exclusiveLane != "" {
			if !m.Exclusive {
				return reply, ErrInvalid
			}
			// The private lane must actually be occupied by a lock holder.
			// Only the trusted worker process has the mount and registration protocol.
			lock, err := os.Open(h.exclusiveLane + ".lock")
			if err != nil {
				return reply, err
			}
			locked := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if locked == nil {
				_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
				lock.Close()
				return reply, ErrConflict
			}
			lock.Close()
			if !errors.Is(locked, syscall.EWOULDBLOCK) && !errors.Is(locked, syscall.EAGAIN) {
				return reply, locked
			}
			worker, err := h.store.registerExclusiveLane(ctx, h.exclusiveLane)
			if err != nil {
				return reply, err
			}
			h.current = worker
			reply.Worker = worker
			reply.Credential = worker.credential
			return reply, nil
		}
		if m.Exclusive {
			return reply, ErrInvalid
		}
		if h.current.ID != "" {
			var active int
			if err := h.store.db.QueryRowContext(ctx, "SELECT count(*) FROM leases WHERE worker_id=? AND released_at IS NULL", h.current.ID).Scan(&active); err != nil {
				return reply, err
			}
			if active > 0 {
				return reply, ErrConflict
			}
			if err := h.store.RetireWorker(ctx, h.current); err != nil {
				return reply, err
			}
		}
		worker, err := h.store.RegisterWorker(ctx)
		if err != nil {
			return reply, err
		}
		h.current = worker
		reply.Worker = worker
		reply.Credential = worker.credential
		return reply, nil
	}
	if m.Action == "claim" {
		h.mu.Lock()
		defer h.mu.Unlock()
		// During controller restart an authenticated existing lane can resume
		// its registration. A different worker must register first.
		if h.current.ID != "" && h.current != w {
			return reply, ErrConflict
		}
		lease, err := h.store.ClaimMode(ctx, w, h.cap, remoteLeaseTTL, h.model)
		if err == nil || errors.Is(err, ErrNoJob) {
			h.current = w
		}
		reply.Lease = lease
		return reply, err
	}
	if m.Action == "retire" {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.current == w {
			h.current = Worker{}
		}
		return reply, h.store.RetireWorker(ctx, w)
	}
	lease := Lease{Job: Job{ID: m.JobID, RepositoryID: m.RepositoryID}, Worker: w, Generation: m.Generation}
	var err error
	switch m.Action {
	case "heartbeat":
		reply.State, err = h.store.Heartbeat(ctx, lease, remoteLeaseTTL)
	case "running":
		err = h.store.MarkRunning(ctx, lease)
	case "begin":
		reply.Task, reply.Ordinal, err = h.store.BeginTask(ctx, lease)
	case "task_succeeded":
		err = h.store.TaskSucceeded(ctx, lease, m.TaskID, m.Ordinal)
	case "verifying":
		err = h.store.MarkVerifying(ctx, lease)
	case "evidence":
		err = h.store.RecordEvidence(ctx, lease, m.TaskID, m.Ordinal, m.Checks, m.Commit, m.Pack, m.Diff)
	case "reserve":
		reply.RequestID, err = h.store.ReserveModelRequest(ctx, lease, m.TaskID, m.Ordinal, m.Tokens, m.Spend, m.PriceSource)
	case "settle":
		err = h.store.SettleModelRequest(ctx, lease, m.RequestID, m.State, m.Input, m.Output, m.Spend)
	case "finish":
		if m.Backoff < 0 || m.Backoff > time.Minute {
			return reply, ErrInvalid
		}
		err = h.store.Finish(ctx, lease, m.Target, m.Classification, m.Backoff)
	case "job":
		reply.Job, err = h.store.WorkerJob(ctx, lease)
	case "logs":
		reply.Logs, err = h.store.WorkerLogs(ctx, lease)
	case "checkpoint":
		reply.Pack, err = h.store.WorkerCheckpoint(ctx, lease)
	default:
		err = ErrInvalid
	}
	return reply, err
}

// ServeLanes owns the private Unix sockets and expiration sweeper. A worker
// mounts only its lane's socket directory read-only, never the queue volume.
func (s *Store) ServeLanes(ctx context.Context, lanes []Lane, cap int, ready func()) error {
	if len(lanes) < 1 || cap < 1 || cap > len(lanes) {
		return ErrInvalid
	}
	var servers []*http.Server
	var listeners []net.Listener
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
		for _, server := range servers {
			_ = server.Close()
		}
	}()
	seen := map[string]bool{}
	for _, lane := range lanes {
		if !filepath.IsAbs(lane.Socket) || seen[lane.Socket] || (lane.Model != "" && !validModel(lane.Model)) {
			return ErrInvalid
		}
		seen[lane.Socket] = true
		if info, err := os.Lstat(lane.Socket); err == nil {
			if info.Mode()&os.ModeSocket == 0 {
				return ErrInvalid
			}
			if c, err := net.DialTimeout("unix", lane.Socket, 100*time.Millisecond); err == nil {
				_ = c.Close()
				return ErrConflict
			}
			if err := os.Remove(lane.Socket); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		listener, err := net.Listen("unix", lane.Socket)
		if err != nil {
			return err
		}
		listeners = append(listeners, listener)
		if err := os.Chmod(lane.Socket, 0600); err != nil {
			return err
		}
		exclusiveLane := ""
		if lane.AutoRecover {
			lockPath := lane.Socket + ".lock"
			lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDONLY, 0600)
			if err != nil {
				return err
			}
			lock.Close()
			info, err := os.Lstat(lockPath)
			if err != nil || !info.Mode().IsRegular() {
				return ErrInvalid
			}
			exclusiveLane = lane.Socket
		}
		servers = append(servers, &http.Server{Handler: &laneHandler{store: s, model: lane.Model, cap: cap, exclusiveLane: exclusiveLane}, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10})
	}
	if err := s.Expire(ctx); err != nil {
		return err
	}
	failures := make(chan error, len(servers))
	for i, server := range servers {
		go func(server *http.Server, l net.Listener) { failures <- server.Serve(l) }(server, listeners[i])
	}
	ready()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ticker.C:
			if err := s.Expire(ctx); err != nil && ctx.Err() == nil {
				return err
			}
		}
	}
}

type Remote struct {
	client    *http.Client
	model     string
	Exclusive bool
}

func NewRemote(socket, model string) *Remote {
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second}
	return &Remote{client: &http.Client{Transport: transport, Timeout: 35 * time.Second}, model: model}
}
func (r *Remote) call(ctx context.Context, m workerMessage) (workerReply, error) {
	var result workerReply
	body, err := json.Marshal(m)
	if err != nil {
		return result, err
	}
	if len(body) > workerMessageLimit {
		return result, ErrInvalid
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://forge-worker/worker", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := r.client.Do(request)
	if err != nil {
		return result, fmt.Errorf("worker transport unavailable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return result, fmt.Errorf("worker transport returned %d", response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, workerMessageLimit)).Decode(&result); err != nil {
		return result, err
	}
	var replyErr error
	switch result.Error {
	case "":
	case "no_job":
		replyErr = ErrNoJob
	case "conflict":
		replyErr = ErrConflict
	case "invalid":
		replyErr = ErrInvalid
	case "not_found":
		replyErr = ErrNotFound
	case "usage_unknown":
		replyErr = ErrUsageUnknown
	case "budget_exceeded":
		replyErr = ErrBudgetExceeded
	default:
		replyErr = errors.New("remote queue operation failed")
	}
	return result, replyErr
}
func wm(action string, w Worker) workerMessage {
	return workerMessage{Action: action, WorkerID: w.ID, Credential: w.credential}
}
func lm(action string, l Lease) workerMessage {
	m := wm(action, l.Worker)
	m.JobID = l.Job.ID
	m.RepositoryID = l.Job.RepositoryID
	m.Generation = l.Generation
	return m
}
func (r *Remote) Health(ctx context.Context) error {
	_, err := r.call(ctx, workerMessage{Action: "health"})
	return err
}
func (r *Remote) RegisterWorker(ctx context.Context) (Worker, error) {
	p, e := r.call(ctx, workerMessage{Action: "register", Exclusive: r.Exclusive})
	p.Worker.credential = p.Credential
	return p.Worker, e
}
func (r *Remote) RetireWorker(ctx context.Context, w Worker) error {
	_, e := r.call(ctx, wm("retire", w))
	return e
}
func (r *Remote) ClaimMode(ctx context.Context, w Worker, cap int, ttl time.Duration, model string) (Lease, error) {
	if r.model != model {
		return Lease{}, ErrInvalid
	}
	p, e := r.call(ctx, wm("claim", w))
	p.Lease.Worker = w
	if e == nil && ((model == "" && !p.Lease.Job.Plan.Simulation) || (model != "" && (!p.Lease.Job.Plan.LiveExecution || p.Lease.Job.Plan.Model != model))) {
		return Lease{}, ErrConflict
	}
	return p.Lease, e
}
func (r *Remote) Expire(ctx context.Context) error { return r.Health(ctx) }
func (r *Remote) Heartbeat(ctx context.Context, l Lease, ttl time.Duration) (string, error) {
	p, e := r.call(ctx, lm("heartbeat", l))
	return p.State, e
}
func (r *Remote) MarkRunning(ctx context.Context, l Lease) error {
	_, e := r.call(ctx, lm("running", l))
	return e
}
func (r *Remote) BeginTask(ctx context.Context, l Lease) (Task, int, error) {
	p, e := r.call(ctx, lm("begin", l))
	return p.Task, p.Ordinal, e
}
func (r *Remote) TaskSucceeded(ctx context.Context, l Lease, t string, o int) error {
	m := lm("task_succeeded", l)
	m.TaskID = t
	m.Ordinal = o
	_, e := r.call(ctx, m)
	return e
}
func (r *Remote) MarkVerifying(ctx context.Context, l Lease) error {
	_, e := r.call(ctx, lm("verifying", l))
	return e
}
func (r *Remote) RecordEvidence(ctx context.Context, l Lease, t string, o int, c []CheckResult, commit string, pack, diff []byte) error {
	m := lm("evidence", l)
	m.TaskID = t
	m.Ordinal = o
	m.Checks = c
	m.Commit = commit
	m.Pack = pack
	m.Diff = diff
	_, e := r.call(ctx, m)
	return e
}
func (r *Remote) ReserveModelRequest(ctx context.Context, l Lease, t string, o int, tokens, spend int64, source string) (int64, error) {
	m := lm("reserve", l)
	m.TaskID = t
	m.Ordinal = o
	m.Tokens = tokens
	m.Spend = spend
	m.PriceSource = source
	p, e := r.call(ctx, m)
	return p.RequestID, e
}
func (r *Remote) SettleModelRequest(ctx context.Context, l Lease, id int64, state string, input, output, spend int64) error {
	m := lm("settle", l)
	m.RequestID = id
	m.State = state
	m.Input = input
	m.Output = output
	m.Spend = spend
	_, e := r.call(ctx, m)
	return e
}
func (r *Remote) Finish(ctx context.Context, l Lease, target, class string, backoff time.Duration) error {
	m := lm("finish", l)
	m.Target = target
	m.Classification = class
	m.Backoff = backoff
	_, e := r.call(ctx, m)
	return e
}
func (r *Remote) WorkerJob(ctx context.Context, l Lease) (Job, error) {
	p, e := r.call(ctx, lm("job", l))
	return p.Job, e
}
func (r *Remote) WorkerLogs(ctx context.Context, l Lease) (JobLogs, error) {
	p, e := r.call(ctx, lm("logs", l))
	return p.Logs, e
}
func (r *Remote) WorkerCheckpoint(ctx context.Context, l Lease) ([]byte, error) {
	p, e := r.call(ctx, lm("checkpoint", l))
	return p.Pack, e
}

var _ WorkerStore = (*Remote)(nil)
var _ WorkerStore = (*Store)(nil)
