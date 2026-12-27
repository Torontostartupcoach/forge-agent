package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var ErrUsageUnknown = errors.New("model usage unknown")
var ErrBudgetExceeded = errors.New("model budget exhausted")

type UsageTotals struct {
	Requests            int   `json:"requests"`
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	Tokens              int64 `json:"tokens"`
	SpendMicros         int64 `json:"spend_micros"`
	ReservedTokens      int64 `json:"reserved_tokens"`
	ReservedSpendMicros int64 `json:"reserved_spend_micros"`
	Known               bool  `json:"known"`
}

type ModelRequest struct {
	ID             int64  `json:"id"`
	TaskID         string `json:"task_id"`
	Ordinal        int    `json:"ordinal"`
	Model          string `json:"model"`
	PriceSource    string `json:"price_source"`
	State          string `json:"state"`
	ReservedTokens int64  `json:"reserved_tokens"`
	ReservedSpend  int64  `json:"reserved_spend_micros"`
	InputTokens    *int64 `json:"input_tokens,omitempty"`
	OutputTokens   *int64 `json:"output_tokens,omitempty"`
	SpendMicros    *int64 `json:"spend_micros,omitempty"`
	StartedAt      string `json:"started_at"`
	EndedAt        string `json:"ended_at,omitempty"`
}

func modelRequests(ctx context.Context, db queryer, id string) ([]ModelRequest, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,task_id,ordinal,model,price_source,state,reserved_tokens,reserved_spend,input_tokens,output_tokens,spend_micros,started_at,coalesce(ended_at,'') FROM model_requests WHERE job_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelRequest
	for rows.Next() {
		var r ModelRequest
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Ordinal, &r.Model, &r.PriceSource, &r.State, &r.ReservedTokens, &r.ReservedSpend, &r.InputTokens, &r.OutputTokens, &r.SpendMicros, &r.StartedAt, &r.EndedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func usageTotals(ctx context.Context, db queryer, id string) (UsageTotals, error) {
	rows, err := modelRequests(ctx, db, id)
	if err != nil {
		return UsageTotals{}, err
	}
	usage := UsageTotals{Known: true}
	for _, r := range rows {
		if r.State != "unused" {
			usage.Requests++
		}
		switch r.State {
		case "complete", "rejected", "over_budget", "unused":
			if r.InputTokens == nil || r.OutputTokens == nil || r.SpendMicros == nil {
				return UsageTotals{}, fmt.Errorf("model request accounting incomplete")
			}
			usage.InputTokens += *r.InputTokens
			usage.OutputTokens += *r.OutputTokens
			usage.SpendMicros += *r.SpendMicros
			if r.State == "over_budget" {
				usage.Known = false
			}
		case "pending", "unknown":
			usage.Known = false
			usage.ReservedTokens += r.ReservedTokens
			usage.ReservedSpendMicros += r.ReservedSpend
		}
	}
	usage.Tokens = usage.InputTokens + usage.OutputTokens
	return usage, nil
}

// Reserve before any upstream request. Pending or unknown prior usage blocks
// further calls, including after a controller crash.
func (s *Store) ReserveModelRequest(ctx context.Context, lease Lease, taskID string, ordinal int, tokens, spend int64, source string) (int64, error) {
	if tokens < 1 || tokens > 10000000 || spend < 0 || len(source) == 0 || len(source) > 256 {
		return 0, invalid("invalid model reservation")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return 0, err
	}
	if !job.Plan.LiveExecution || job.State != "running" || job.CurrentTask >= len(job.Plan.Tasks) || job.Plan.Tasks[job.CurrentTask].ID != taskID {
		return 0, ErrConflict
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM attempts WHERE job_id=? AND task_id=? AND ordinal=? AND ended_at IS NULL", job.ID, taskID, ordinal).Scan(&active); err != nil {
		return 0, err
	}
	if active != 1 {
		return 0, ErrConflict
	}
	usage, err := usageTotals(ctx, tx, job.ID)
	if err != nil {
		return 0, err
	}
	var unresolved int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM model_requests WHERE job_id=? AND (state IN ('unknown','over_budget') OR (state='pending' AND generation!=?))", job.ID, lease.Generation).Scan(&unresolved); err != nil {
		return 0, err
	}
	if unresolved > 0 {
		return 0, ErrUsageUnknown
	}
	b := job.Plan.Budget
	if usage.Requests >= b.MaxRequests || tokens > b.MaxTokens-usage.Tokens-usage.ReservedTokens || spend > b.MaxSpendMicros-usage.SpendMicros-usage.ReservedSpendMicros {
		return 0, ErrBudgetExceeded
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO model_requests(job_id,task_id,ordinal,generation,model,price_source,reserved_tokens,reserved_spend,state,started_at) VALUES(?,?,?,?,?,?,?,?,'pending',?)`, job.ID, taskID, ordinal, lease.Generation, job.Plan.Model, source, tokens, spend, now())
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Store) SettleModelRequest(ctx context.Context, lease Lease, id int64, state string, input, output, spend int64) error {
	if state != "complete" && state != "rejected" && state != "unknown" && state != "unused" {
		return invalid("invalid request settlement")
	}
	if input < 0 || output < 0 || input > 10000000 || output > 10000000 || spend < 0 {
		return invalid("invalid reported model usage")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, true)
	if err != nil {
		return err
	}
	var reserved, reservedSpend int64
	err = tx.QueryRowContext(ctx, "SELECT reserved_tokens,reserved_spend FROM model_requests WHERE id=? AND job_id=? AND generation=? AND state='pending'", id, job.ID, lease.Generation).Scan(&reserved, &reservedSpend)
	if err == sql.ErrNoRows {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	var in, out, cost any
	if state != "unknown" {
		in, out, cost = input, output, spend
		if input+output > reserved || spend > reservedSpend {
			state = "over_budget"
		}
	}
	result, err := tx.ExecContext(ctx, "UPDATE model_requests SET state=?,input_tokens=?,output_tokens=?,spend_micros=?,ended_at=? WHERE id=? AND state='pending'", state, in, out, cost, now(), id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrConflict
	}
	return tx.Commit()
}

func (s *Store) ModelUsage(ctx context.Context, id string) (UsageTotals, error) {
	return usageTotals(ctx, s.db, id)
}
