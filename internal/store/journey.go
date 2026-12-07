package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
)

// AddProgress adds minutes to the progress of a step and counts one more
// part, creating the record on first use. It returns the stored progress.
func (s *Store) AddProgress(ctx context.Context, profileID int64, key string, minutes int, at time.Time) (path.Progress, error) {
	var pr path.Progress
	var updated string
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO step_progress (profile_id, step_key, minutes, parts, updated_at) VALUES (?, ?, ?, 1, ?)
		 ON CONFLICT(profile_id, step_key) DO UPDATE SET
		   minutes = minutes + excluded.minutes, parts = parts + 1, updated_at = excluded.updated_at
		 RETURNING step_key, minutes, parts, updated_at`,
		profileID, key, minutes, fmtTime(at)).Scan(&pr.Key, &pr.Minutes, &pr.Parts, &updated)
	if err != nil {
		return path.Progress{}, fmt.Errorf("adding progress %q: %w", key, writeErr(err))
	}
	if pr.At, err = parseTime(updated); err != nil {
		return path.Progress{}, err
	}
	return pr, nil
}

// ClearProgress removes the progress of a step. A missing record is not an error.
func (s *Store) ClearProgress(ctx context.Context, profileID int64, key string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM step_progress WHERE profile_id = ? AND step_key = ?`, profileID, key); err != nil {
		return fmt.Errorf("clearing progress %q: %w", key, err)
	}
	return nil
}

// Progress returns the progress records of a profile by step key.
func (s *Store) Progress(ctx context.Context, profileID int64) (map[string]path.Progress, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT step_key, minutes, parts, updated_at FROM step_progress WHERE profile_id = ?`, profileID)
	if err != nil {
		return nil, fmt.Errorf("listing progress: %w", err)
	}
	defer rows.Close()
	out := map[string]path.Progress{}
	for rows.Next() {
		var pr path.Progress
		var at string
		if err := rows.Scan(&pr.Key, &pr.Minutes, &pr.Parts, &at); err != nil {
			return nil, fmt.Errorf("scanning progress: %w", err)
		}
		if pr.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out[pr.Key] = pr
	}
	return out, rows.Err()
}

// LogStudy appends one entry to the study log of a profile.
func (s *Store) LogStudy(ctx context.Context, profileID int64, e path.StudyEntry) error {
	return logStudy(ctx, s.db, profileID, e)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func logStudy(ctx context.Context, db execer, profileID int64, e path.StudyEntry) error {
	if _, err := db.ExecContext(ctx,
		`INSERT INTO study_log (profile_id, step_key, kind, minutes, at) VALUES (?, ?, ?, ?, ?)`,
		profileID, e.Key, string(e.Kind), e.Minutes, fmtTime(e.At)); err != nil {
		return fmt.Errorf("logging study %q: %w", e.Key, writeErr(err))
	}
	return nil
}

// DeleteStudyDone removes the done entries of a step; part and skip entries stay.
func (s *Store) DeleteStudyDone(ctx context.Context, profileID int64, key string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM study_log WHERE profile_id = ? AND step_key = ? AND kind = ?`,
		profileID, key, string(path.StudyDone)); err != nil {
		return fmt.Errorf("deleting done entries %q: %w", key, err)
	}
	return nil
}

// StudyLog returns the study log of a profile ordered by time, oldest first.
func (s *Store) StudyLog(ctx context.Context, profileID int64) ([]path.StudyEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT step_key, kind, minutes, at FROM study_log WHERE profile_id = ? ORDER BY at, id`, profileID)
	if err != nil {
		return nil, fmt.Errorf("listing study log: %w", err)
	}
	defer rows.Close()
	var out []path.StudyEntry
	for rows.Next() {
		var e path.StudyEntry
		var kind, at string
		if err := rows.Scan(&e.Key, &kind, &e.Minutes, &at); err != nil {
			return nil, fmt.Errorf("scanning study entry: %w", err)
		}
		e.Kind = path.StudyKind(kind)
		if e.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PathVersions returns up to limit stored path versions of a profile, newest
// first, with their steps. Completions and progress are not applied.
func (s *Store) PathVersions(ctx context.Context, profileID int64, limit int) ([]path.Path, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, profile_id, version, source, provider, planned_finish, created_at
		 FROM paths WHERE profile_id = ? ORDER BY version DESC LIMIT ?`, profileID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing path versions: %w", err)
	}
	var out []path.Path
	for rows.Next() {
		var p path.Path
		var finish sql.NullString
		var created string
		if err := rows.Scan(&p.ID, &p.ProfileID, &p.Version, &p.Source, &p.Provider, &finish, &created); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scanning path version: %w", err)
		}
		if p.CreatedAt, err = parseTime(created); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if finish.Valid {
			if p.PlannedFinish, err = parseTime(finish.String); err != nil {
				_ = rows.Close()
				return nil, err
			}
		}
		out = append(out, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing path versions: %w", err)
	}
	for i := range out {
		if out[i].Steps, err = s.steps(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func newCalendarToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating calendar token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CalendarToken returns the calendar subscription token of a profile,
// creating it on first use. An unknown profile returns ErrNotFound.
func (s *Store) CalendarToken(ctx context.Context, profileID int64) (string, error) {
	var tok sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT calendar_token FROM profiles WHERE id = ?`, profileID).Scan(&tok)
	if err != nil {
		return "", fmt.Errorf("reading calendar token: %w", notFound(err))
	}
	if tok.Valid {
		return tok.String, nil
	}
	fresh, err := newCalendarToken()
	if err != nil {
		return "", err
	}
	// Only set it when still empty, so concurrent first calls agree.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE profiles SET calendar_token = ? WHERE id = ? AND calendar_token IS NULL`, fresh, profileID); err != nil {
		return "", fmt.Errorf("storing calendar token: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT calendar_token FROM profiles WHERE id = ?`, profileID).Scan(&tok); err != nil {
		return "", fmt.Errorf("reading calendar token: %w", notFound(err))
	}
	return tok.String, nil
}

// RotateCalendarToken replaces the calendar token of a profile with a new
// one; the old token stops working. An unknown profile returns ErrNotFound.
func (s *Store) RotateCalendarToken(ctx context.Context, profileID int64) (string, error) {
	fresh, err := newCalendarToken()
	if err != nil {
		return "", err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET calendar_token = ? WHERE id = ?`, fresh, profileID)
	if err != nil {
		return "", fmt.Errorf("rotating calendar token: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", fmt.Errorf("rotating calendar token: %w", err)
	} else if n == 0 {
		return "", fmt.Errorf("rotating calendar token of profile %d: %w", profileID, ErrNotFound)
	}
	return fresh, nil
}

// ProfileByCalendarToken returns the profile that owns a calendar token, or ErrNotFound.
func (s *Store) ProfileByCalendarToken(ctx context.Context, token string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM profiles WHERE calendar_token = ?`, token).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("looking up calendar token: %w", err)
	}
	return id, nil
}
