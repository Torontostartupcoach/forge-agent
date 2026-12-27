package queue

import (
	"context"
	"time"
)

// WorkerStore is the narrow, lease-fenced contract used by both local and
// container workers. Only the controller opens the durable queue remotely.
type WorkerStore interface {
	RegisterWorker(context.Context) (Worker, error)
	RetireWorker(context.Context, Worker) error
	ClaimMode(context.Context, Worker, int, time.Duration, string) (Lease, error)
	Expire(context.Context) error
	Heartbeat(context.Context, Lease, time.Duration) (string, error)
	MarkRunning(context.Context, Lease) error
	BeginTask(context.Context, Lease) (Task, int, error)
	TaskSucceeded(context.Context, Lease, string, int) error
	MarkVerifying(context.Context, Lease) error
	RecordEvidence(context.Context, Lease, string, int, []CheckResult, string, []byte, []byte) error
	ReserveModelRequest(context.Context, Lease, string, int, int64, int64, string) (int64, error)
	SettleModelRequest(context.Context, Lease, int64, string, int64, int64, int64) error
	Finish(context.Context, Lease, string, string, time.Duration) error
	WorkerJob(context.Context, Lease) (Job, error)
	WorkerLogs(context.Context, Lease) (JobLogs, error)
	WorkerCheckpoint(context.Context, Lease) ([]byte, error)
}

func (s *Store) WorkerJob(ctx context.Context, lease Lease) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	if err := authenticate(ctx, tx, lease.Worker); err != nil {
		return Job{}, err
	}
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM leases WHERE job_id=? AND repository_id=? AND worker_id=? AND generation=?", lease.Job.ID, lease.Job.RepositoryID, lease.Worker.ID, lease.Generation).Scan(&exists); err != nil {
		return Job{}, err
	}
	if exists != 1 {
		return Job{}, ErrConflict
	}
	return scanJob(tx.QueryRowContext(ctx, jobSelect+" WHERE j.id=?", lease.Job.ID))
}

func (s *Store) activeWorkerJob(ctx context.Context, lease Lease) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	return fenced(ctx, tx, lease, false)
}
func (s *Store) WorkerLogs(ctx context.Context, lease Lease) (JobLogs, error) {
	job, err := s.activeWorkerJob(ctx, lease)
	if err != nil {
		return JobLogs{}, err
	}
	return s.Logs(ctx, job.ID)
}
func (s *Store) WorkerCheckpoint(ctx context.Context, lease Lease) ([]byte, error) {
	job, err := s.activeWorkerJob(ctx, lease)
	if err != nil {
		return nil, err
	}
	return s.CheckpointPack(ctx, job)
}
