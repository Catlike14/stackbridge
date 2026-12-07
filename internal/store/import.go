package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// ImportProfile writes a whole profile in one transaction: the profile with
// its skills, requirements, overrides, completions, progress, the study log
// and, when np is not nil, the path as version 1. On any error nothing is
// written. It sets p.ID, p.CreatedAt and p.StudyTime and returns the new
// profile id.
func (s *Store) ImportProfile(ctx context.Context, p *profile.Profile, reqs []catalog.Requirement,
	ov gap.Overrides, cs []path.Completion, np *path.Path,
	prog []path.Progress, log []path.StudyEntry) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("importing profile: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO profiles (name, years_experience, home_skill_id, goal_kind, goal_text, daily_minutes, study_time, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.YearsExperience, p.HomeSkillID, string(p.Goal.Kind), p.Goal.Text, p.DailyMinutes, studyTime(p.StudyTime), fmtTime(now))
	if err != nil {
		return 0, fmt.Errorf("inserting profile: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("reading profile id: %w", err)
	}
	if err := insertSkills(ctx, tx, id, p.Skills); err != nil {
		return 0, err
	}
	if err := replaceRequirements(ctx, tx, id, reqs); err != nil {
		return 0, err
	}
	if err := insertOverrides(ctx, tx, id, ov); err != nil {
		return 0, err
	}
	for _, c := range cs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO completions (profile_id, step_key, status, at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(profile_id, step_key) DO UPDATE SET status = excluded.status, at = excluded.at`,
			id, c.Key, string(c.Status), fmtTime(c.At)); err != nil {
			return 0, fmt.Errorf("inserting completion %q: %w", c.Key, writeErr(err))
		}
	}
	for _, pr := range prog {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO step_progress (profile_id, step_key, minutes, parts, updated_at) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(profile_id, step_key) DO UPDATE SET
			   minutes = excluded.minutes, parts = excluded.parts, updated_at = excluded.updated_at`,
			id, pr.Key, pr.Minutes, pr.Parts, fmtTime(pr.At)); err != nil {
			return 0, fmt.Errorf("inserting progress %q: %w", pr.Key, writeErr(err))
		}
	}
	for _, e := range log {
		if err := logStudy(ctx, tx, id, e); err != nil {
			return 0, err
		}
	}
	if np != nil {
		np.ProfileID = id
		if err := insertPath(ctx, tx, np, 0); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("importing profile: %w", err)
	}
	p.ID, p.CreatedAt, p.StudyTime = id, now, studyTime(p.StudyTime)
	return id, nil
}

// DeleteProfile removes a profile; its skills, requirements, overrides,
// paths, steps and completions go with it (foreign key cascades). An unknown
// id returns ErrNotFound.
func (s *Store) DeleteProfile(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM profiles WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting profile %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("deleting profile %d: %w", id, err)
	} else if n == 0 {
		return fmt.Errorf("deleting profile %d: %w", id, ErrNotFound)
	}
	return nil
}
