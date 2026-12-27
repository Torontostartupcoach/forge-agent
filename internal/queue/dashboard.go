package queue

import "context"

// Usage exposes the same accounting totals used by the live worker's budget gate.
func (s *Store) Usage(ctx context.Context, id string) (UsageTotals, error) {
	return usageTotals(ctx, s.db, id)
}

type JobEvent struct {
	From, To, Reason, At string
}

// Events returns recent durable state changes for the operator's activity view.
func (s *Store) Events(ctx context.Context, id string) ([]JobEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT from_state,to_state,reason,occurred_at FROM job_events WHERE job_id=? ORDER BY id DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []JobEvent
	for rows.Next() {
		var item JobEvent
		if err := rows.Scan(&item.From, &item.To, &item.Reason, &item.At); err != nil {
			return nil, err
		}
		events = append(events, item)
	}
	return events, rows.Err()
}
