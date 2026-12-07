package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// CreateProfile inserts p and sets its ID and CreatedAt.
func (s *Store) CreateProfile(ctx context.Context, p *profile.Profile) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("creating profile: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO profiles (name, years_experience, home_skill_id, goal_kind, goal_text, daily_minutes, study_time, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.YearsExperience, p.HomeSkillID, string(p.Goal.Kind), p.Goal.Text, p.DailyMinutes, studyTime(p.StudyTime), fmtTime(now))
	if err != nil {
		return fmt.Errorf("inserting profile: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("reading profile id: %w", err)
	}
	if err := insertSkills(ctx, tx, id, p.Skills); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("creating profile: %w", err)
	}
	p.ID, p.CreatedAt, p.StudyTime = id, now, studyTime(p.StudyTime)
	return nil
}

func insertSkills(ctx context.Context, tx *sql.Tx, id int64, skills []profile.SkillLevel) error {
	for _, sk := range skills {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO profile_skills (profile_id, skill_id, level) VALUES (?, ?, ?)`,
			id, sk.SkillID, int(sk.Level)); err != nil {
			return fmt.Errorf("inserting skill %d: %w", sk.SkillID, err)
		}
	}
	return nil
}

// studyTime returns t, or the default when t is empty.
func studyTime(t string) string {
	if t == "" {
		return profile.DefaultStudyTime
	}
	return t
}

// UpdateProfile replaces the stored name, experience, home skill, daily
// minutes, study time (kept when p.StudyTime is empty) and skills of p.ID. The goal is not touched: use SetGoal, so a
// profile edit cannot undo a goal change made meanwhile.
func (s *Store) UpdateProfile(ctx context.Context, p profile.Profile) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("updating profile: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE profiles SET name = ?, years_experience = ?, home_skill_id = ?,
		 daily_minutes = ?, study_time = COALESCE(NULLIF(?, ''), study_time) WHERE id = ?`,
		p.Name, p.YearsExperience, p.HomeSkillID, p.DailyMinutes, p.StudyTime, p.ID)
	if err != nil {
		return fmt.Errorf("updating profile: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("updating profile: %w", err)
	} else if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_skills WHERE profile_id = ?`, p.ID); err != nil {
		return fmt.Errorf("clearing skills: %w", err)
	}
	if err := insertSkills(ctx, tx, p.ID, p.Skills); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("updating profile: %w", err)
	}
	return nil
}

const profileCols = `id, name, years_experience, home_skill_id, goal_kind, goal_text, daily_minutes, study_time, created_at`

type scanner interface{ Scan(dest ...any) error }

func scanProfile(row scanner) (profile.Profile, error) {
	var p profile.Profile
	var kind, created string
	if err := row.Scan(&p.ID, &p.Name, &p.YearsExperience, &p.HomeSkillID, &kind, &p.Goal.Text, &p.DailyMinutes, &p.StudyTime, &created); err != nil {
		return profile.Profile{}, err
	}
	p.Goal.Kind = profile.GoalKind(kind)
	var err error
	p.CreatedAt, err = parseTime(created)
	return p, err
}

func (s *Store) skills(ctx context.Context, id int64) ([]profile.SkillLevel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT skill_id, level FROM profile_skills WHERE profile_id = ? ORDER BY skill_id`, id)
	if err != nil {
		return nil, fmt.Errorf("listing skills: %w", err)
	}
	defer rows.Close()
	var out []profile.SkillLevel
	for rows.Next() {
		var sk profile.SkillLevel
		var l int
		if err := rows.Scan(&sk.SkillID, &l); err != nil {
			return nil, fmt.Errorf("scanning skill: %w", err)
		}
		sk.Level = profile.Level(l)
		out = append(out, sk)
	}
	return out, rows.Err()
}

// Profile returns the profile with the given id, or ErrNotFound.
func (s *Store) Profile(ctx context.Context, id int64) (profile.Profile, error) {
	p, err := scanProfile(s.db.QueryRowContext(ctx, `SELECT `+profileCols+` FROM profiles WHERE id = ?`, id))
	if err != nil {
		return profile.Profile{}, fmt.Errorf("reading profile %d: %w", id, notFound(err))
	}
	if p.Skills, err = s.skills(ctx, id); err != nil {
		return profile.Profile{}, err
	}
	return p, nil
}

// Profiles returns all profiles ordered by id.
func (s *Store) Profiles(ctx context.Context) ([]profile.Profile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+profileCols+` FROM profiles ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("listing profiles: %w", err)
	}
	var out []profile.Profile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scanning profile: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing profiles: %w", err)
	}
	for i := range out {
		if out[i].Skills, err = s.skills(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Requirements returns the stored goal requirements in their saved order.
func (s *Store) Requirements(ctx context.Context, profileID int64) ([]catalog.Requirement, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT skill_id, level FROM requirements WHERE profile_id = ? ORDER BY position`, profileID)
	if err != nil {
		return nil, fmt.Errorf("listing requirements: %w", err)
	}
	defer rows.Close()
	var out []catalog.Requirement
	for rows.Next() {
		var r catalog.Requirement
		var l int
		if err := rows.Scan(&r.SkillID, &l); err != nil {
			return nil, fmt.Errorf("scanning requirement: %w", err)
		}
		r.Level = profile.Level(l)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRequirements replaces the goal requirements of a profile.
func (s *Store) SetRequirements(ctx context.Context, profileID int64, rs []catalog.Requirement) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("setting requirements: %w", err)
	}
	defer tx.Rollback()
	if err := replaceRequirements(ctx, tx, profileID, rs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("setting requirements: %w", err)
	}
	return nil
}

// SetGoal stores the goal of a profile and replaces its requirements in one
// transaction. Other profile fields, such as skills, are not touched. It
// returns ErrNotFound for an unknown profile.
func (s *Store) SetGoal(ctx context.Context, profileID int64, g profile.Goal, rs []catalog.Requirement) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("setting goal: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE profiles SET goal_kind = ?, goal_text = ? WHERE id = ?`, string(g.Kind), g.Text, profileID)
	if err != nil {
		return fmt.Errorf("setting goal: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("setting goal: %w", err)
	} else if n == 0 {
		return fmt.Errorf("setting goal of profile %d: %w", profileID, ErrNotFound)
	}
	if err := replaceRequirements(ctx, tx, profileID, rs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("setting goal: %w", err)
	}
	return nil
}

func replaceRequirements(ctx context.Context, tx *sql.Tx, profileID int64, rs []catalog.Requirement) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM requirements WHERE profile_id = ?`, profileID); err != nil {
		return fmt.Errorf("clearing requirements: %w", err)
	}
	for i, r := range rs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO requirements (profile_id, position, skill_id, level) VALUES (?, ?, ?, ?)`,
			profileID, i, r.SkillID, int(r.Level)); err != nil {
			return fmt.Errorf("inserting requirement: %w", writeErr(err))
		}
	}
	return nil
}

// Overrides returns the gap overrides of a profile, sorted by skill id.
func (s *Store) Overrides(ctx context.Context, profileID int64) (gap.Overrides, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, skill_id, level FROM gap_overrides WHERE profile_id = ? ORDER BY skill_id`, profileID)
	if err != nil {
		return gap.Overrides{}, fmt.Errorf("listing overrides: %w", err)
	}
	defer rows.Close()
	var ov gap.Overrides
	for rows.Next() {
		var kind string
		var id, l int
		if err := rows.Scan(&kind, &id, &l); err != nil {
			return gap.Overrides{}, fmt.Errorf("scanning override: %w", err)
		}
		if kind == "add" {
			ov.Add = append(ov.Add, catalog.Requirement{SkillID: id, Level: profile.Level(l)})
		} else {
			ov.Remove = append(ov.Remove, id)
		}
	}
	return ov, rows.Err()
}

// SetOverrides replaces the gap overrides of a profile.
func (s *Store) SetOverrides(ctx context.Context, profileID int64, ov gap.Overrides) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("setting overrides: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM gap_overrides WHERE profile_id = ?`, profileID); err != nil {
		return fmt.Errorf("clearing overrides: %w", err)
	}
	if err := insertOverrides(ctx, tx, profileID, ov); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("setting overrides: %w", err)
	}
	return nil
}

// AddOverride sets the "add" override of one skill and drops its "remove"
// override, in one transaction, without reading or rewriting other overrides.
func (s *Store) AddOverride(ctx context.Context, profileID int64, r catalog.Requirement) error {
	return s.swapOverride(ctx, profileID, r.SkillID, "remove",
		`INSERT INTO gap_overrides (profile_id, kind, skill_id, level) VALUES (?, 'add', ?, ?)
		 ON CONFLICT(profile_id, kind, skill_id) DO UPDATE SET level = excluded.level`,
		profileID, r.SkillID, int(r.Level))
}

// RemoveOverride sets the "remove" override of one skill and drops its "add"
// override, in one transaction, without reading or rewriting other overrides.
func (s *Store) RemoveOverride(ctx context.Context, profileID int64, skillID int) error {
	return s.swapOverride(ctx, profileID, skillID, "add",
		`INSERT INTO gap_overrides (profile_id, kind, skill_id, level) VALUES (?, 'remove', ?, 0)
		 ON CONFLICT(profile_id, kind, skill_id) DO NOTHING`,
		profileID, skillID)
}

// swapOverride deletes the opposite-kind override of a skill and runs upsert.
func (s *Store) swapOverride(ctx context.Context, profileID int64, skillID int, opposite, upsert string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("setting override: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM gap_overrides WHERE profile_id = ? AND kind = ? AND skill_id = ?`,
		profileID, opposite, skillID); err != nil {
		return fmt.Errorf("clearing override: %w", err)
	}
	if _, err := tx.ExecContext(ctx, upsert, args...); err != nil {
		return fmt.Errorf("inserting override: %w", writeErr(err))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("setting override: %w", err)
	}
	return nil
}

func insertOverrides(ctx context.Context, tx *sql.Tx, profileID int64, ov gap.Overrides) error {
	for _, r := range ov.Add {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO gap_overrides (profile_id, kind, skill_id, level) VALUES (?, 'add', ?, ?)
			 ON CONFLICT(profile_id, kind, skill_id) DO UPDATE SET level = excluded.level`,
			profileID, r.SkillID, int(r.Level)); err != nil {
			return fmt.Errorf("inserting override: %w", writeErr(err))
		}
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ov.Remove))) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO gap_overrides (profile_id, kind, skill_id, level) VALUES (?, 'remove', ?, 0)`,
			profileID, id); err != nil {
			return fmt.Errorf("inserting override: %w", writeErr(err))
		}
	}
	return nil
}
