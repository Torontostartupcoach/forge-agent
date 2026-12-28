package queue

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var ErrNoJob = errors.New("no eligible job")

type Worker struct {
	ID         string
	credential string
}

type Lease struct {
	Job        Job
	Worker     Worker
	Generation int64
	Repository Repository
}

func newWorker() (Worker, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return Worker{}, err
	}
	return Worker{ID: hash(secret[:]), credential: hex.EncodeToString(secret[:])}, nil
}
func (s *Store) RegisterWorker(ctx context.Context) (Worker, error) {
	worker, err := newWorker()
	if err != nil {
		return Worker{}, err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO workers(id,credential_hash,registered_at) VALUES(?,?,?)", worker.ID, hash([]byte(worker.credential)), now())
	return worker, err
}

func (s *Store) RetireWorker(ctx context.Context, worker Worker) error {
	_, err := s.db.ExecContext(ctx, "UPDATE workers SET retired_at=? WHERE id=? AND credential_hash=?", now(), worker.ID, hash([]byte(worker.credential)))
	return err
}

func authenticate(ctx context.Context, tx *sql.Tx, worker Worker) error {
	var exists int
	err := tx.QueryRowContext(ctx, "SELECT count(*) FROM workers WHERE id=? AND credential_hash=? AND retired_at IS NULL", worker.ID, hash([]byte(worker.credential))).Scan(&exists)
	if err != nil {
		return err
	}
	if exists != 1 {
		return fmt.Errorf("%w: worker credential rejected", ErrConflict)
	}
	return nil
}

func event(ctx context.Context, tx *sql.Tx, id, from, to, reason, at string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO job_events(job_id,from_state,to_state,reason,occurred_at) VALUES(?,?,?,?,?)", id, from, to, reason, at)
	return err
}

func (s *Store) QueuePaused(ctx context.Context) (bool, error) {
	var paused bool
	err := s.db.QueryRowContext(ctx, "SELECT paused FROM queue_settings WHERE id=1").Scan(&paused)
	return paused, err
}

func (s *Store) SetPaused(ctx context.Context, paused bool) error {
	_, err := s.db.ExecContext(ctx, "UPDATE queue_settings SET paused=? WHERE id=1", paused)
	return err
}

// Claim atomically selects eligible simulation work, reserves one lane and
// transitions to preparing. A single controller owns the configured lane count.
func (s *Store) Claim(ctx context.Context, worker Worker, cap int, ttl time.Duration) (Lease, error) {
	return s.ClaimMode(ctx, worker, cap, ttl, "")
}

func (s *Store) ClaimMode(ctx context.Context, worker Worker, cap int, ttl time.Duration, model string) (Lease, error) {
	if cap < 1 || ttl <= 0 {
		return Lease{}, invalid("invalid lane cap or lease duration")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Lease{}, err
	}
	defer tx.Rollback()
	if err := authenticate(ctx, tx, worker); err != nil {
		return Lease{}, err
	}
	var paused bool
	if err := tx.QueryRowContext(ctx, "SELECT paused FROM queue_settings WHERE id=1").Scan(&paused); err != nil {
		return Lease{}, err
	}
	var active, owned int
	if err := tx.QueryRowContext(ctx, "SELECT count(*),count(CASE WHEN worker_id=? THEN 1 END) FROM leases WHERE released_at IS NULL", worker.ID).Scan(&active, &owned); err != nil {
		return Lease{}, err
	}
	if paused || active >= cap || owned > 0 {
		return Lease{}, ErrNoJob
	}
	at := now()
	job, err := scanJob(tx.QueryRowContext(ctx, jobSelect+` JOIN repositories r ON r.id=j.repository_id
      WHERE j.state IN ('queued','retry_wait') AND j.scheduled_at<=? AND r.enabled=1
        AND ((?='' AND json_extract(p.body_json,'$.simulation')=1) OR (?!='' AND json_extract(p.body_json,'$.live_execution')=1 AND json_extract(p.body_json,'$.model')=?))
        AND NOT EXISTS (SELECT 1 FROM leases l WHERE l.repository_id=j.repository_id AND l.released_at IS NULL)
      ORDER BY j.priority DESC,j.scheduled_at,j.created_at,j.id LIMIT 1`, at, model, model, model))
	if errors.Is(err, ErrNotFound) {
		return Lease{}, ErrNoJob
	}
	if err != nil {
		return Lease{}, err
	}
	var generation int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(generation),0)+1 FROM leases WHERE repository_id=?", job.RepositoryID).Scan(&generation); err != nil {
		return Lease{}, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO leases(repository_id,job_id,worker_id,generation,heartbeat_at,expires_at) VALUES(?,?,?,?,?,?)", job.RepositoryID, job.ID, worker.ID, generation, at, timestamp(time.Now().Add(ttl))); err != nil {
		return Lease{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state='preparing',reason='worker claimed approved job',updated_at=?,started_at=CASE WHEN started_at='' THEN ? ELSE started_at END WHERE id=?", at, at, job.ID); err != nil {
		return Lease{}, err
	}
	if err := event(ctx, tx, job.ID, job.State, "preparing", "worker claimed approved job", at); err != nil {
		return Lease{}, err
	}
	job, err = scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", job.ID))
	if err != nil {
		return Lease{}, err
	}
	var repository Repository
	var models string
	err = tx.QueryRowContext(ctx, "SELECT id,identity,source,ref,models_json,enabled,created_at FROM repositories WHERE id=?", job.RepositoryID).Scan(&repository.ID, &repository.Identity, &repository.Source, &repository.Ref, &models, &repository.Enabled, &repository.CreatedAt)
	if err != nil {
		return Lease{}, err
	}
	if err = json.Unmarshal([]byte(models), &repository.Models); err != nil {
		return Lease{}, err
	}
	if err := tx.Commit(); err != nil {
		return Lease{}, err
	}
	return Lease{Job: job, Worker: worker, Generation: generation, Repository: repository}, nil
}

func fenced(ctx context.Context, tx *sql.Tx, lease Lease, allowExpired bool) (Job, error) {
	if err := authenticate(ctx, tx, lease.Worker); err != nil {
		return Job{}, err
	}
	var expiry string
	err := tx.QueryRowContext(ctx, "SELECT expires_at FROM leases WHERE job_id=? AND repository_id=? AND worker_id=? AND generation=? AND released_at IS NULL", lease.Job.ID, lease.Job.RepositoryID, lease.Worker.ID, lease.Generation).Scan(&expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, fmt.Errorf("%w: stale worker lease", ErrConflict)
	}
	if err != nil {
		return Job{}, err
	}
	if !allowExpired && expiry <= now() {
		return Job{}, fmt.Errorf("%w: stale worker lease", ErrConflict)
	}
	return scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", lease.Job.ID))
}

func (s *Store) Heartbeat(ctx context.Context, lease Lease, ttl time.Duration) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE leases SET heartbeat_at=?,expires_at=? WHERE job_id=? AND generation=? AND released_at IS NULL", now(), timestamp(time.Now().Add(ttl)), job.ID, lease.Generation); err != nil {
		return "", err
	}
	return job.State, tx.Commit()
}

func (s *Store) MarkRunning(ctx context.Context, lease Lease) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return err
	}
	if job.State != "preparing" {
		return fmt.Errorf("%w: job cannot start", ErrConflict)
	}
	at := now()
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state='running',reason='isolated checkout ready',updated_at=? WHERE id=?", at, job.ID); err != nil {
		return err
	}
	if err := event(ctx, tx, job.ID, job.State, "running", "isolated checkout ready", at); err != nil {
		return err
	}
	return tx.Commit()
}

// BeginTask records each synthetic execution attempt before the executor runs.
// A job-wide request cap and a per-task attempt cap are checked durably.
func (s *Store) BeginTask(ctx context.Context, lease Lease) (Task, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, 0, err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return Task{}, 0, err
	}
	if job.State != "running" || job.CurrentTask >= len(job.Plan.Tasks) {
		return Task{}, 0, fmt.Errorf("%w: no runnable task", ErrConflict)
	}
	task := job.Plan.Tasks[job.CurrentTask]
	var ordinal int
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(ordinal),0)+1 FROM attempts WHERE job_id=? AND task_id=?", job.ID, task.ID).Scan(&ordinal); err != nil {
		return Task{}, 0, err
	}
	if ordinal > job.Plan.Budget.MaxAttempts || job.AttemptCount >= job.Plan.Budget.MaxRequests {
		return Task{}, 0, fmt.Errorf("%w: simulation attempt budget exhausted", ErrConflict)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO attempts(job_id,task_id,ordinal,model,started_at) VALUES(?,?,?,?,?)", job.ID, task.ID, ordinal, job.Plan.Model, now()); err != nil {
		return Task{}, 0, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET attempt_count=attempt_count+1,updated_at=? WHERE id=?", now(), job.ID); err != nil {
		return Task{}, 0, err
	}
	return task, ordinal, tx.Commit()
}

func (s *Store) TaskSucceeded(ctx context.Context, lease Lease, taskID string, ordinal int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return err
	}
	if job.Plan.RequiresVerification() || job.State != "running" || job.CurrentTask >= len(job.Plan.Tasks) || job.Plan.Tasks[job.CurrentTask].ID != taskID {
		return fmt.Errorf("%w: task state changed", ErrConflict)
	}
	at := now()
	result, err := tx.ExecContext(ctx, "UPDATE attempts SET ended_at=?,classification='simulated_success',usage_json='{}' WHERE job_id=? AND task_id=? AND ordinal=? AND ended_at IS NULL", at, job.ID, taskID, ordinal)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("%w: attempt state changed", ErrConflict)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET current_task=current_task+1,updated_at=?,reason='simulated task completed' WHERE id=?", at, job.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// Finish is called only after the worker's child process group is stopped.
// Expired leases may be released by their original authenticated owner, but
// cannot publish success, retry or advance the job.
func (s *Store) Finish(ctx context.Context, lease Lease, target, classification string, backoff time.Duration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, true)
	if err != nil {
		return err
	}
	at := now()
	var expiry string
	if err := tx.QueryRowContext(ctx, "SELECT expires_at FROM leases WHERE job_id=? AND generation=? AND released_at IS NULL", job.ID, lease.Generation).Scan(&expiry); err != nil {
		return err
	}
	if expiry <= at || job.State == "blocked" {
		target = "blocked"
		classification = "lease_expired"
	} else if job.State == "cancelling" {
		target = "cancelled"
		classification = "cancelled"
	}
	if job.Plan.LiveExecution {
		usage, err := usageTotals(ctx, tx, job.ID)
		if err != nil {
			return err
		}
		if !usage.Known && target != "cancelled" && classification != "lease_expired" && classification != "budget_exhausted" {
			target = "blocked"
			classification = "usage_unknown"
		}
	}
	switch target {
	case "completed":
		if job.State != "running" || (!job.Plan.Simulation && !job.Plan.LiveExecution) || job.CurrentTask != len(job.Plan.Tasks) {
			return fmt.Errorf("%w: simulation tasks incomplete", ErrConflict)
		}
	case "retry_wait", "blocked", "failed", "cancelled":
		if target == "retry_wait" && (!transitions[job.State][target] || (job.AttemptCount >= job.Plan.Budget.MaxRequests && !(job.Plan.RequiresVerification() && job.CurrentTask == len(job.Plan.Tasks)))) {
			target = "blocked"
			classification = "budget_exhausted"
		}
	default:
		return invalid("invalid worker outcome")
	}
	if target == "retry_wait" {
		var ordinal int
		if job.CurrentTask >= len(job.Plan.Tasks) && !job.Plan.RequiresVerification() {
			target = "blocked"
			classification = "budget_exhausted"
		} else if job.CurrentTask < len(job.Plan.Tasks) {
			if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(ordinal),0) FROM attempts WHERE job_id=? AND task_id=?", job.ID, job.Plan.Tasks[job.CurrentTask].ID).Scan(&ordinal); err != nil {
				return err
			} else if ordinal >= job.Plan.Budget.MaxAttempts {
				target = "blocked"
				classification = "budget_exhausted"
			}
		}
	}
	reason := classification
	if target == "completed" {
		if job.Plan.LiveExecution {
			reason = "live implementation verified; proof recorded"
		} else if job.Plan.RequiresVerification() {
			reason = "verified simulation completed; proof recorded"
		} else {
			reason = "simulation completed; no model or verification commands executed"
		}
		classification = ""
	}
	if _, err := tx.ExecContext(ctx, "UPDATE attempts SET ended_at=?,classification=? WHERE job_id=? AND ended_at IS NULL", at, reason, job.ID); err != nil {
		return err
	}
	if job.Plan.RequiresVerification() && (target == "completed" || target == "blocked" || target == "failed" || target == "cancelled") {
		proofJob := job
		proofJob.State = target
		proofJob.Reason = reason
		packet, proofErr := s.packet(ctx, tx, proofJob, target == "completed")
		if target == "completed" && expiry <= now() {
			target = "blocked"
			classification = "lease_expired"
			reason = "lease expired during proof verification"
		} else if proofErr != nil && target == "completed" {
			target = "blocked"
			classification = "invalid_evidence"
			reason = "final proof verification failed"
		} else if proofErr == nil {
			body, err := json.Marshal(packet)
			if err != nil {
				return err
			}
			digest, err := s.putArtifact(job.ID, body)
			if err != nil {
				return err
			}
			path, err := s.artifactPath(job.ID, digest)
			if err != nil {
				return err
			}
			refs, err := json.Marshal(packet.Evidence)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO proofs(job_id,base_sha,result_sha,artifact_path,artifact_hash,checks_json,created_at) VALUES(?,?,?,?,?,?,?)
              ON CONFLICT(job_id) DO UPDATE SET result_sha=excluded.result_sha,artifact_path=excluded.artifact_path,artifact_hash=excluded.artifact_hash,checks_json=excluded.checks_json,created_at=excluded.created_at`, job.ID, job.BaseSHA, packet.ResultSHA, path, digest, string(refs), at); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state=?,reason=?,error_class=?,updated_at=?,scheduled_at=? WHERE id=?", target, reason, classification, at, timestamp(time.Now().Add(backoff)), job.ID); err != nil {
		return err
	}
	if err := event(ctx, tx, job.ID, job.State, target, reason, at); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE leases SET released_at=? WHERE job_id=? AND generation=? AND released_at IS NULL", at, job.ID, lease.Generation); err != nil {
		return err
	}
	return tx.Commit()
}

// Expiry fences work and preserves the active reservation until a stopped
// worker acknowledges exit or an operator confirms the old process is gone.
func (s *Store) Expire(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now()
	rows, err := tx.QueryContext(ctx, `SELECT j.id,j.state FROM jobs j JOIN leases l ON l.job_id=j.id
      WHERE l.released_at IS NULL AND l.expires_at<=? AND j.state!='blocked'`, at)
	if err != nil {
		return err
	}
	var expired [][2]string
	for rows.Next() {
		var p [2]string
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			rows.Close()
			return err
		}
		expired = append(expired, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range expired {
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state='blocked',reason='lease expired; confirm prior worker stopped',error_class='lease_expired',updated_at=? WHERE id=?", at, p[0]); err != nil {
			return err
		}
		if err := event(ctx, tx, p[0], p[1], "blocked", "lease expired; confirm prior worker stopped", at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Cancel(ctx context.Context, id string) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	job, err := scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", id))
	if err != nil {
		return Job{}, err
	}
	target := "cancelled"
	switch job.State {
	case "preparing", "running", "verifying", "cancelling":
		target = "cancelling"
	case "queued", "retry_wait", "blocked":
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM leases WHERE job_id=? AND released_at IS NULL", id).Scan(&active); err != nil {
			return Job{}, err
		}
		if active > 0 {
			return Job{}, fmt.Errorf("%w: confirm expired worker stopped before cancellation", ErrConflict)
		}
	case "cancelled":
		return job, nil
	default:
		return Job{}, fmt.Errorf("%w: job is terminal", ErrConflict)
	}
	at := now()
	if _, err := tx.ExecContext(ctx, "DELETE FROM proofs WHERE job_id=?", id); err != nil {
		return Job{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state=?,reason='operator cancellation',updated_at=? WHERE id=?", target, at, id); err != nil {
		return Job{}, err
	}
	if err := event(ctx, tx, id, job.State, target, "operator cancellation", at); err != nil {
		return Job{}, err
	}
	job, err = scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", id))
	if err != nil {
		return Job{}, err
	}
	return job, tx.Commit()
}

func (s *Store) Recover(ctx context.Context, id string, confirmed bool) (Job, error) {
	if !confirmed {
		return Job{}, invalid("explicit confirmation of stopped worker required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	job, err := scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", id))
	if err != nil {
		return Job{}, err
	}
	if job.State != "blocked" || job.ErrorClass != "lease_expired" || (!job.Plan.Simulation && !job.Plan.LiveExecution) {
		return Job{}, fmt.Errorf("%w: job is not eligible for expired lease recovery", ErrConflict)
	}
	at := now()
	if _, err := tx.ExecContext(ctx, "UPDATE attempts SET ended_at=?,classification='lease_expired' WHERE job_id=? AND ended_at IS NULL", at, id); err != nil {
		return Job{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE leases SET released_at=? WHERE job_id=? AND released_at IS NULL", at, id); err != nil {
		return Job{}, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM proofs WHERE job_id=?", id); err != nil {
		return Job{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state='queued',reason='operator confirmed prior worker stopped',updated_at=?,scheduled_at=?,error_class='' WHERE id=?", at, at, id); err != nil {
		return Job{}, err
	}
	if err := event(ctx, tx, id, "blocked", "queued", "operator confirmed prior worker stopped", at); err != nil {
		return Job{}, err
	}
	job, err = scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", id))
	if err != nil {
		return Job{}, err
	}
	return job, tx.Commit()
}
