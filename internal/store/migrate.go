package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ErrExists is returned by Backup when the destination file already exists.
var ErrExists = errors.New("store: file already exists")

//go:embed migrations/*.sql
var migrationFS embed.FS

// migration is one numbered schema step; its number is the user_version it
// leaves the database at.
type migration struct {
	n    int
	name string
	sql  string
}

// loadMigrations reads the embedded migrations in file-name order and checks
// that they are numbered 1..N without gaps.
func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("reading migrations: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []migration
	for i, e := range entries {
		prefix, _, _ := strings.Cut(e.Name(), "_")
		n, err := strconv.Atoi(prefix)
		if err != nil || n != i+1 {
			return nil, fmt.Errorf("migration %q: want number %04d", e.Name(), i+1)
		}
		b, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("reading migration %q: %w", e.Name(), err)
		}
		out = append(out, migration{n: n, name: e.Name(), sql: string(b)})
	}
	return out, nil
}

// migrate applies every migration newer than the database's user_version, each
// in its own transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	ms, err := loadMigrations()
	if err != nil {
		return err
	}
	return migrateWith(ctx, db, ms)
}

func migrateWith(ctx context.Context, db *sql.DB, ms []migration) error {
	var current int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&current); err != nil {
		return fmt.Errorf("reading schema version: %w", err)
	}
	if current > len(ms) {
		return fmt.Errorf("database schema version %d is newer than this binary supports (%d)", current, len(ms))
	}
	for _, m := range ms[current:] {
		if err := applyMigration(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

// applyMigration runs m in one transaction. It re-reads user_version inside the
// transaction (writers are serialized by _txlock=immediate) so two processes
// opening the same file never apply a migration twice.
//
// Migrations that rebuild a table must switch foreign_keys off outside the
// transaction (PRAGMA is a no-op inside one); this runner does not support that yet.
func applyMigration(ctx context.Context, db *sql.DB, m migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("applying %s: %w", m.name, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var v int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return fmt.Errorf("applying %s: reading version: %w", m.name, err)
	}
	if v >= m.n {
		return nil
	}
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return fmt.Errorf("applying %s: %w", m.name, err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, m.n)); err != nil {
		return fmt.Errorf("applying %s: setting version: %w", m.name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("applying %s: %w", m.name, err)
	}
	return nil
}

// SchemaVersion returns the number of the last applied migration.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	return v, nil
}

// Ping reports whether the database answers queries.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("pinging database: %w", err)
	}
	return nil
}

// Backup writes a consistent copy of the database to dst. It fails with
// ErrExists if dst already exists.
func (s *Store) Backup(ctx context.Context, dst string) error {
	return vacuumTo(ctx, s.db, dst)
}

// BackupFile copies the database file src to dst without opening it through
// Open: the source is opened read-only and is never migrated, so its schema
// version is left as it is. It fails with ErrExists if dst already exists.
func BackupFile(ctx context.Context, src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	q := url.Values{}
	q.Add("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	dsn := (&url.URL{Scheme: "file", Opaque: escapePath(src), RawQuery: q.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("opening database read-only: %w", err)
	}
	defer db.Close()
	return vacuumTo(ctx, db, dst)
}

// vacuumTo publishes a copy of db at dst atomically: VACUUM INTO a temporary
// file in dst's directory, then hard-link it to dst (which fails if dst exists)
// and remove the temporary file. On any error only the temporary file is removed.
func vacuumTo(ctx context.Context, db *sql.DB, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, dst)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("checking backup destination: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".backup-*.tmp")
	if err != nil {
		return fmt.Errorf("creating temporary backup file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing temporary backup file: %w", err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return fmt.Errorf("backing up to %s: %w", dst, err)
	}
	if err := os.Link(tmp, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s", ErrExists, dst)
		}
		// Some filesystems (FAT, exFAT, some network and FUSE mounts) have no
		// hard links; fall back to an exclusive create and a copy.
		if err := copyExclusive(tmp, dst); err != nil {
			return fmt.Errorf("publishing backup %s: %w", dst, err)
		}
	}
	return nil
}

// copyExclusive copies src to a new file dst, failing with ErrExists if dst
// already exists. A partial dst is removed on error.
func copyExclusive(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s", ErrExists, dst)
	}
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
