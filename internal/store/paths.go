package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// SavePath stores p as the next version of its profile. The latest stored
// version must equal baseVersion (0 when none exists), otherwise ErrStale is
// returned. It sets p.ID and p.Version, and p.CreatedAt unless the caller
// already set it.
func (s *Store) SavePath(ctx context.Context, p *path.Path, baseVersion int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("saving path: %w", err)
	}
	defer tx.Rollback()

	if err := insertPath(ctx, tx, p, baseVersion); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("saving path: %w", err)
	}
	return nil
}

// insertPath writes p as version baseVersion+1 inside tx and sets p.ID,
// p.Version and p.CreatedAt (unless set). The caller commits.
func insertPath(ctx context.Context, tx *sql.Tx, p *path.Path, baseVersion int) error {
	var latest int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM paths WHERE profile_id = ?`, p.ProfileID).Scan(&latest); err != nil {
		return fmt.Errorf("reading latest version: %w", err)
	}
	if latest != baseVersion {
		return ErrStale
	}
	now := p.CreatedAt.UTC()
	if p.CreatedAt.IsZero() {
		now = time.Now().UTC()
	}
	var finish any
	if !p.PlannedFinish.IsZero() {
		finish = fmtTime(p.PlannedFinish)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO paths (profile_id, version, source, provider, planned_finish, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		p.ProfileID, baseVersion+1, p.Source, p.Provider, finish, fmtTime(now))
	if err != nil {
		if sqliteCode(err) == codeConstraintUnique {
			return ErrStale
		}
		return fmt.Errorf("inserting path: %w", writeErr(err))
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("reading path id: %w", err)
	}
	for i, st := range p.Steps {
		req, err := json.Marshal(st.Requires)
		if err != nil {
			return fmt.Errorf("encoding requires: %w", err)
		}
		if st.Requires == nil {
			req = []byte("[]")
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO steps (path_id, position, step_key, skill_id, title, level, base_minutes, minutes,
			   mode, reason, evidence_skill_id, resource, requires, stack_specific)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, i, st.Key, st.SkillID, st.Title, int(st.Level), st.BaseMinutes, st.Minutes,
			string(st.Mode), st.Reason, st.EvidenceSkillID, st.Resource, string(req), st.StackSpecific); err != nil {
			return fmt.Errorf("inserting step %q: %w", st.Key, err)
		}
	}
	p.ID, p.Version, p.CreatedAt = id, baseVersion+1, now
	return nil
}

// LatestPath returns the newest path of a profile with completions applied.
func (s *Store) LatestPath(ctx context.Context, profileID int64) (path.Path, error) {
	return s.loadPath(ctx, profileID,
		`WHERE profile_id = ? ORDER BY version DESC LIMIT 1`, profileID)
}

// PathVersion returns one stored version of a profile's path with completions applied.
func (s *Store) PathVersion(ctx context.Context, profileID int64, version int) (path.Path, error) {
	return s.loadPath(ctx, profileID,
		`WHERE profile_id = ? AND version = ?`, profileID, version)
}

func (s *Store) loadPath(ctx context.Context, profileID int64, where string, args ...any) (path.Path, error) {
	var p path.Path
	var finish sql.NullString
	var created string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, profile_id, version, source, provider, planned_finish, created_at FROM paths `+where, args...).
		Scan(&p.ID, &p.ProfileID, &p.Version, &p.Source, &p.Provider, &finish, &created)
	if err != nil {
		return path.Path{}, fmt.Errorf("reading path: %w", notFound(err))
	}
	if p.CreatedAt, err = parseTime(created); err != nil {
		return path.Path{}, err
	}
	if finish.Valid {
		if p.PlannedFinish, err = parseTime(finish.String); err != nil {
			return path.Path{}, err
		}
	}
	if p.Steps, err = s.steps(ctx, p.ID); err != nil {
		return path.Path{}, err
	}
	cs, err := s.Completions(ctx, profileID)
	if err != nil {
		return path.Path{}, err
	}
	p.Steps = path.WithProgress(p.Steps, cs)
	prog, err := s.Progress(ctx, profileID)
	if err != nil {
		return path.Path{}, err
	}
	for i := range p.Steps {
		p.Steps[i].DoneMinutes = prog[p.Steps[i].Key].Minutes
		p.Steps[i].PartsDone = prog[p.Steps[i].Key].Parts
	}
	return p, nil
}

func (s *Store) steps(ctx context.Context, pathID int64) ([]path.Step, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT step_key, skill_id, title, level, base_minutes, minutes, mode, reason,
		        evidence_skill_id, resource, requires, stack_specific
		 FROM steps WHERE path_id = ? ORDER BY position`, pathID)
	if err != nil {
		return nil, fmt.Errorf("listing steps: %w", err)
	}
	defer rows.Close()
	var out []path.Step
	for rows.Next() {
		var st path.Step
		var level int
		var mode, req string
		if err := rows.Scan(&st.Key, &st.SkillID, &st.Title, &level, &st.BaseMinutes, &st.Minutes, &mode,
			&st.Reason, &st.EvidenceSkillID, &st.Resource, &req, &st.StackSpecific); err != nil {
			return nil, fmt.Errorf("scanning step: %w", err)
		}
		st.Level, st.Mode, st.Status = profile.Level(level), path.Mode(mode), path.Todo
		if err := json.Unmarshal([]byte(req), &st.Requires); err != nil {
			return nil, fmt.Errorf("decoding requires of %q: %w", st.Key, err)
		}
		if len(st.Requires) == 0 {
			st.Requires = nil
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// SetCompletion records the status of a step; Todo removes the record.
func (s *Store) SetCompletion(ctx context.Context, profileID int64, c path.Completion) error {
	var err error
	if c.Status == path.Todo {
		_, err = s.db.ExecContext(ctx,
			`DELETE FROM completions WHERE profile_id = ? AND step_key = ?`, profileID, c.Key)
	} else {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO completions (profile_id, step_key, status, at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(profile_id, step_key) DO UPDATE SET status = excluded.status, at = excluded.at`,
			profileID, c.Key, string(c.Status), fmtTime(c.At))
	}
	if err != nil {
		return fmt.Errorf("setting completion %q: %w", c.Key, writeErr(err))
	}
	return nil
}

// Completions returns the recorded step statuses of a profile, ordered by key.
func (s *Store) Completions(ctx context.Context, profileID int64) ([]path.Completion, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT step_key, status, at FROM completions WHERE profile_id = ? ORDER BY step_key`, profileID)
	if err != nil {
		return nil, fmt.Errorf("listing completions: %w", err)
	}
	defer rows.Close()
	var out []path.Completion
	for rows.Next() {
		var c path.Completion
		var status, at string
		if err := rows.Scan(&c.Key, &status, &at); err != nil {
			return nil, fmt.Errorf("scanning completion: %w", err)
		}
		c.Status = path.Status(status)
		if c.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
