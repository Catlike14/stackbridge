package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
)

// RecordRun appends an agent run to the log.
func (s *Store) RecordRun(ctx context.Context, r agent.Run) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO agent_runs (feature, provider, outcome, error_class, detail, latency_ms, at, input_tokens, output_tokens)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Feature, r.Provider, string(r.Outcome), r.ErrorClass, r.Detail,
		r.Latency.Milliseconds(), fmtTime(r.At), r.Usage.InputTokens, r.Usage.OutputTokens)
	if err != nil {
		return fmt.Errorf("recording run: %w", err)
	}
	return nil
}

// Runs returns up to limit runs, newest first.
func (s *Store) Runs(ctx context.Context, limit int) ([]agent.Run, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, feature, provider, outcome, error_class, detail, latency_ms, at, input_tokens, output_tokens
		 FROM agent_runs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	defer rows.Close()
	var out []agent.Run
	for rows.Next() {
		var r agent.Run
		var outcome, at string
		var ms int64
		if err := rows.Scan(&r.ID, &r.Feature, &r.Provider, &outcome, &r.ErrorClass, &r.Detail, &ms, &at, &r.Usage.InputTokens, &r.Usage.OutputTokens); err != nil {
			return nil, fmt.Errorf("scanning run: %w", err)
		}
		r.Outcome = agent.Outcome(outcome)
		r.Latency = time.Duration(ms) * time.Millisecond
		if r.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	return out, nil
}
