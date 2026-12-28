package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// registerExclusiveLane is used only by trusted container workers holding an
// exclusive lifetime lock in the lane's shared read-only socket mount. A new
// holder proves the former Forge worker no longer owns that lane. Expiration,
// generation fencing, and known zero usage are still required before requeue.
func (s *Store) registerExclusiveLane(ctx context.Context, lane string) (Worker, error) {
	if err := s.Expire(ctx); err != nil {
		return Worker{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Worker{}, err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT worker_id FROM lane_owners WHERE lane=?", lane).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Worker{}, err
	}
	if previous != "" {
		var jobID, state, classification string
		err = tx.QueryRowContext(ctx, `SELECT j.id,j.state,j.error_class FROM leases l JOIN jobs j ON j.id=l.job_id WHERE l.worker_id=? AND l.released_at IS NULL`, previous).Scan(&jobID, &state, &classification)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Worker{}, err
		}
		if jobID != "" {
			if state != "blocked" || classification != "lease_expired" {
				return Worker{}, ErrConflict
			}
			usage, err := usageTotals(ctx, tx, jobID)
			if err != nil {
				return Worker{}, err
			}
			at := now()
			if _, err = tx.ExecContext(ctx, "UPDATE attempts SET ended_at=?,classification='lease_expired' WHERE job_id=? AND ended_at IS NULL", at, jobID); err != nil {
				return Worker{}, err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE leases SET released_at=? WHERE job_id=? AND worker_id=? AND released_at IS NULL", at, jobID, previous); err != nil {
				return Worker{}, err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM proofs WHERE job_id=?", jobID); err != nil {
				return Worker{}, err
			}
			if usage.Known && usage.SpendMicros == 0 {
				reason := "exclusive lane restarted; prior worker stopped; checkpoint retained"
				if _, err = tx.ExecContext(ctx, "UPDATE jobs SET state='queued',reason=?,updated_at=?,scheduled_at=?,error_class='' WHERE id=?", reason, at, at, jobID); err != nil {
					return Worker{}, err
				}
				if err = event(ctx, tx, jobID, "blocked", "queued", reason, at); err != nil {
					return Worker{}, err
				}
			} else {
				reason := "exclusive lane restarted; prior worker stopped; usage unresolved"
				if _, err = tx.ExecContext(ctx, "UPDATE jobs SET reason=?,updated_at=?,error_class='usage_unknown' WHERE id=?", reason, at, jobID); err != nil {
					return Worker{}, err
				}
				if err = event(ctx, tx, jobID, "blocked", "blocked", reason, at); err != nil {
					return Worker{}, err
				}
			}
		}
		if _, err = tx.ExecContext(ctx, "UPDATE workers SET retired_at=? WHERE id=?", now(), previous); err != nil {
			return Worker{}, err
		}
	}
	worker, err := newWorker()
	if err != nil {
		return Worker{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO workers(id,credential_hash,registered_at) VALUES(?,?,?)", worker.ID, hash([]byte(worker.credential)), now()); err != nil {
		return Worker{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO lane_owners(lane,worker_id) VALUES(?,?) ON CONFLICT(lane) DO UPDATE SET worker_id=excluded.worker_id", lane, worker.ID); err != nil {
		return Worker{}, err
	}
	if err = tx.Commit(); err != nil {
		return Worker{}, fmt.Errorf("record exclusive lane registration: %w", err)
	}
	return worker, nil
}
