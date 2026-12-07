package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// GeneratedTopics returns the stored AI-written topics of a skill in order.
func (s *Store) GeneratedTopics(ctx context.Context, skillID int) ([]catalog.Topic, error) {
	rows, err := s.db.QueryContext(ctx,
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

// SaveGeneratedTopics replaces the stored topics of a skill in one transaction.
func (s *Store) SaveGeneratedTopics(ctx context.Context, skillID int, provider string, topics []catalog.Topic) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("saving generated topics: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM generated_topics WHERE skill_id = ?`, skillID); err != nil {
		return fmt.Errorf("clearing generated topics: %w", err)
	}
	now := fmtTime(time.Now())
	for i, t := range topics {
		req, err := json.Marshal(t.Requires)
		if err != nil {
			return fmt.Errorf("encoding requires: %w", err)
		}
		if t.Requires == nil {
			req = []byte("[]")
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO generated_topics (skill_id, position, topic_key, title, level, minutes, resource, requires, provider, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			skillID, i, t.Key, t.Title, int(t.Level), t.Minutes, t.Resource, string(req), provider, now); err != nil {
			return fmt.Errorf("inserting generated topic %q: %w", t.Key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("saving generated topics: %w", err)
	}
	return nil
}

// DeleteGeneratedTopics removes the stored topics of a skill; none is not an error.
func (s *Store) DeleteGeneratedTopics(ctx context.Context, skillID int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM generated_topics WHERE skill_id = ?`, skillID); err != nil {
		return fmt.Errorf("deleting generated topics: %w", err)
	}
	return nil
}
