package queue

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

//go:embed migration2.sql
var migration2 string

//go:embed migration3.sql
var migration3 string

//go:embed migration4.sql
var migration4 string

//go:embed migration5.sql
var migration5 string

//go:embed migration6.sql
var migration6 string

//go:embed migration7.sql
var migration7 string

type Store struct {
	db        *sql.DB
	directory string
}

func Open(ctx context.Context, directory string) (*Store, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(directory, "forge.sqlite"))
	if err != nil {
		return nil, err
	}
	// Ensure the database is private before SQLite opens it.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout%285000%29&_pragma=foreign_keys%281%29&_pragma=journal_mode%28WAL%29&_txlock=immediate"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &Store{db: db, directory: filepath.Dir(path)}
	if err := store.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize queue: %w", err)
	}
	return store, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > 7 {
		return fmt.Errorf("unsupported database schema version %d", version)
	}
	if version == 0 {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
		version = 1
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, migration2); err != nil {
			return err
		}
		version = 2
	}
	if version == 2 {
		if _, err := tx.ExecContext(ctx, migration3); err != nil {
			return err
		}
		version = 3
	}
	if version == 3 {
		if _, err := tx.ExecContext(ctx, migration4); err != nil {
			return err
		}
		version = 4
	}
	if version == 4 {
		if _, err := tx.ExecContext(ctx, migration5); err != nil {
			return err
		}
		version = 5
	}
	if version == 5 {
		if _, err := tx.ExecContext(ctx, migration6); err != nil {
			return err
		}
		version = 6
	}
	if version == 6 {
		if _, err := tx.ExecContext(ctx, migration7); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=7"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func now() string                      { return timestamp(time.Now()) }
func timestamp(value time.Time) string { return value.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func (s *Store) Register(ctx context.Context, input RegisterRequest) (Repository, error) {
	request, identity, err := canonicalRepository(ctx, input)
	if err != nil {
		return Repository{}, err
	}
	repo := Repository{ID: hash([]byte(identity)), Identity: identity, RegisterRequest: request, Enabled: true, CreatedAt: now()}
	models, err := json.Marshal(repo.Models)
	if err != nil {
		return Repository{}, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO repositories(id,identity,source,ref,models_json,enabled,created_at)
        VALUES(?,?,?,?,?,1,?) ON CONFLICT(identity) DO NOTHING`, repo.ID, repo.Identity, repo.Source, repo.Ref, string(models), repo.CreatedAt)
	if err != nil {
		return Repository{}, err
	}
	saved, err := s.Repository(ctx, repo.ID)
	if err != nil {
		return Repository{}, err
	}
	previous, _ := json.Marshal(saved.RegisterRequest)
	requested, _ := json.Marshal(repo.RegisterRequest)
	if string(previous) != string(requested) {
		return Repository{}, fmt.Errorf("%w: repository already registered with different approval", ErrConflict)
	}
	return saved, nil
}

func (s *Store) Repository(ctx context.Context, id string) (Repository, error) {
	var repo Repository
	var models string
	err := s.db.QueryRowContext(ctx, `SELECT id,identity,source,ref,models_json,enabled,created_at
        FROM repositories WHERE id=?`, id).Scan(&repo.ID, &repo.Identity, &repo.Source, &repo.Ref, &models, &repo.Enabled, &repo.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Repository{}, ErrNotFound
	}
	if err != nil {
		return Repository{}, err
	}
	err = json.Unmarshal([]byte(models), &repo.Models)
	return repo, err
}

const jobSelect = `SELECT j.id,j.repository_id,j.plan_hash,j.base_sha,j.state,j.reason,j.priority,
    j.created_at,j.updated_at,j.scheduled_at,j.current_task,j.checkpoint,j.attempt_count,j.error_class,j.started_at,p.body_json
    FROM jobs j JOIN plans p ON p.hash=j.plan_hash`

type scanner interface{ Scan(...any) error }

func scanJob(row scanner) (Job, error) {
	var job Job
	var body string
	err := row.Scan(&job.ID, &job.RepositoryID, &job.PlanHash, &job.BaseSHA, &job.State, &job.Reason, &job.Priority,
		&job.CreatedAt, &job.UpdatedAt, &job.ScheduledAt, &job.CurrentTask, &job.Checkpoint, &job.AttemptCount, &job.ErrorClass, &job.StartedAt, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	if hash([]byte(body)) != job.PlanHash {
		return Job{}, fmt.Errorf("stored plan hash mismatch")
	}
	err = json.Unmarshal([]byte(body), &job.Plan)
	return job, err
}

func (s *Store) Submit(ctx context.Context, request SubmitRequest) (Job, error) {
	repo, err := s.Repository(ctx, request.Plan.RepositoryID)
	if err != nil {
		return Job{}, err
	}
	if err := validateSubmission(request, repo); err != nil {
		return Job{}, err
	}
	body, planHash, err := planJSON(request.Plan)
	if err != nil {
		return Job{}, err
	}
	// A retry of the exact approval must work after the ref advances.
	existing, err := scanJob(s.db.QueryRowContext(ctx, jobSelect+" WHERE j.idempotency_key=?", request.IdempotencyKey))
	if err == nil {
		return matchSubmission(existing, planHash, request.Priority)
	}
	if !errors.Is(err, ErrNotFound) {
		return Job{}, err
	}
	if err := validateBase(ctx, repo, request.Plan.BaseSHA); err != nil {
		return Job{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	existing, err = scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.idempotency_key=?", request.IdempotencyKey))
	if err == nil {
		return matchSubmission(existing, planHash, request.Priority)
	}
	if !errors.Is(err, ErrNotFound) {
		return Job{}, err
	}
	timestamp := now()
	id := hash([]byte(request.IdempotencyKey))
	if _, err = tx.ExecContext(ctx, `INSERT INTO plans(hash,repository_id,body_json,approved_at) VALUES(?,?,?,?)
        ON CONFLICT(hash) DO NOTHING`, planHash, repo.ID, string(body), timestamp); err != nil {
		return Job{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO jobs(id,repository_id,plan_hash,idempotency_key,base_sha,state,reason,priority,created_at,updated_at,scheduled_at)
        VALUES(?,?,?,?,?,'queued','approved and queued',?,?,?,?)`, id, repo.ID, planHash, request.IdempotencyKey, request.Plan.BaseSHA, request.Priority, timestamp, timestamp, timestamp); err != nil {
		return Job{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO job_events(job_id,from_state,to_state,reason,occurred_at) VALUES(?,'','queued','approved and queued',?)`, id, timestamp); err != nil {
		return Job{}, err
	}
	job, err := scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", id))
	if err != nil {
		return Job{}, err
	}
	return job, tx.Commit()
}

func matchSubmission(job Job, planHash string, priority int) (Job, error) {
	if job.PlanHash != planHash || job.Priority != priority {
		return Job{}, fmt.Errorf("%w: idempotency key already used for a different approval", ErrConflict)
	}
	return job, nil
}

func (s *Store) Job(ctx context.Context, id string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", id))
}

func (s *Store) Jobs(ctx context.Context) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, jobSelect+" ORDER BY j.priority DESC,j.created_at,j.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

var transitions = map[string]map[string]bool{
	"queued":     {"preparing": true, "blocked": true, "cancelled": true},
	"preparing":  {"running": true, "retry_wait": true, "blocked": true, "cancelling": true, "failed": true},
	"running":    {"verifying": true, "retry_wait": true, "blocked": true, "cancelling": true, "failed": true},
	"verifying":  {"running": true, "retry_wait": true, "blocked": true, "cancelling": true, "failed": true, "completed": true},
	"retry_wait": {"queued": true, "preparing": true, "blocked": true, "cancelled": true},
	"blocked":    {"queued": true, "cancelled": true},
	"cancelling": {"cancelled": true, "blocked": true, "failed": true},
}

// transition is internal until lease fencing and worker verification are built.
func (s *Store) transition(ctx context.Context, id, from, to, reason string) error {
	if !transitions[from][to] || reason == "" || len(reason) > 1024 {
		return invalid("illegal job state transition or missing reason")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	timestamp := now()
	result, err := tx.ExecContext(ctx, "UPDATE jobs SET state=?,reason=?,updated_at=? WHERE id=? AND state=?", to, reason, timestamp, id, from)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("%w: job state changed", ErrConflict)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO job_events(job_id,from_state,to_state,reason,occurred_at) VALUES(?,?,?,?,?)", id, from, to, reason, timestamp); err != nil {
		return err
	}
	return tx.Commit()
}
