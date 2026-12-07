package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// GeneratedTopics returns the stored AI-written topics of a skill in order.
func (s *Store) GeneratedTopics(ctx context.Context, skillID int) ([]catalog.Topic, error) {
	return generatedTopics(ctx, s.db, skillID)
}

// querier is the read side shared by *sql.DB and *sql.Tx.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func generatedTopics(ctx context.Context, q querier, skillID int) ([]catalog.Topic, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT topic_key, title, level, minutes, resource, requires
		 FROM generated_topics WHERE skill_id = ? ORDER BY position`, skillID)
	if err != nil {
		return nil, fmt.Errorf("listing generated topics: %w", err)
	}
	defer rows.Close()
	var out []catalog.Topic
	for rows.Next() {
		t := catalog.Topic{SkillID: skillID}
		var level int
		var req string
		if err := rows.Scan(&t.Key, &t.Title, &level, &t.Minutes, &t.Resource, &req); err != nil {
			return nil, fmt.Errorf("scanning generated topic: %w", err)
		}
		t.Level = profile.Level(level)
		if err := json.Unmarshal([]byte(req), &t.Requires); err != nil {
			return nil, fmt.Errorf("decoding requires of %q: %w", t.Key, err)
		}
		if len(t.Requires) == 0 {
			t.Requires = nil
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing generated topics: %w", err)
	}
	return out, nil
}

// SaveGeneratedTopics stores topics for a skill that has none. If another
// call filled the skill first, the stored set is kept and topics are dropped.
func (s *Store) SaveGeneratedTopics(ctx context.Context, skillID int, provider string, topics []catalog.Topic) error {
	_, err := s.FillGeneratedTopics(ctx, skillID, provider, topics)
	return err
}

// FillGeneratedTopics stores topics for a skill that has none and returns the
// persisted set. Concurrent fills keep the first winner: a later caller gets
// the winner's topics back, so racing regenerations agree on the keys.
func (s *Store) FillGeneratedTopics(ctx context.Context, skillID int, provider string, topics []catalog.Topic) ([]catalog.Topic, error) {
	// The pool opens write transactions with BEGIN IMMEDIATE, so the check
	// below and the insert cannot interleave with another fill.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("saving generated topics: %w", err)
	}
	defer tx.Rollback()
	existing, err := generatedTopics(ctx, tx, skillID)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		return existing, nil
	}
	now := fmtTime(time.Now())
	for i, t := range topics {
		req, err := json.Marshal(t.Requires)
		if err != nil {
			return nil, fmt.Errorf("encoding requires: %w", err)
		}
		if t.Requires == nil {
			req = []byte("[]")
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO generated_topics (skill_id, position, topic_key, title, level, minutes, resource, requires, provider, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			skillID, i, t.Key, t.Title, int(t.Level), t.Minutes, t.Resource, string(req), provider, now); err != nil {
			return nil, fmt.Errorf("inserting generated topic %q: %w", t.Key, err)
		}
	}
	persisted, err := generatedTopics(ctx, tx, skillID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("saving generated topics: %w", err)
	}
	return persisted, nil
}

// DeleteGeneratedTopics removes the stored topics of a skill; none is not an error.
func (s *Store) DeleteGeneratedTopics(ctx context.Context, skillID int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM generated_topics WHERE skill_id = ?`, skillID); err != nil {
		return fmt.Errorf("deleting generated topics: %w", err)
	}
	return nil
}
