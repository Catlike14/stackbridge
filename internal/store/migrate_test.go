package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
)

func migrationCount(t *testing.T) int {
	t.Helper()
	ms, err := loadMigrations()
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	return len(ms)
}

func TestMigrateFresh(t *testing.T) {
	s := open(t)
	got, err := s.SchemaVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := migrationCount(t); got != want || want == 0 {
		t.Errorf("SchemaVersion = %d, want %d", got, want)
	}
}

func TestMigrateV01Database(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "v01.db")
	old, err := os.ReadFile("testdata/v01_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		string(old),
		`INSERT INTO profiles VALUES (1, 'Ada', 5, 2, 'role', 'backend engineer', 60, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO profile_skills VALUES (1, 2, 4), (1, 9, 3)`,
		`INSERT INTO paths VALUES (1, 1, 1, 'rules', 'rules', NULL, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO steps VALUES (1, 0, 'k1', 2, 'T', 1, 30, 30, 'learn', 'r', 0, '', '[]', 0)`,
		`INSERT INTO completions VALUES (1, 'k1', 'done', '2026-01-02T00:00:00.000000000Z')`,
	}
	for _, q := range stmts {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seeding v0.1 database: %v\n%s", err, q)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, file)
	if err != nil {
		t.Fatalf("Open v0.1 database: %v", err)
	}
	defer s.Close()
	if v, err := s.SchemaVersion(ctx); err != nil || v != migrationCount(t) {
		t.Errorf("SchemaVersion = %d, %v, want %d", v, err, migrationCount(t))
	}
	p, err := s.Profile(ctx, 1)
	if err != nil || p.Name != "Ada" || len(p.Skills) != 2 {
		t.Errorf("Profile = %+v, %v", p, err)
	}
	pa, err := s.LatestPath(ctx, 1)
	if err != nil || len(pa.Steps) != 1 {
		t.Errorf("LatestPath = %+v, %v", pa, err)
	}
	cs, err := s.Completions(ctx, 1)
	if err != nil || len(cs) != 1 || cs[0].Status != path.Done {
		t.Errorf("Completions = %+v, %v", cs, err)
	}
}

func TestBackup(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	if err := s.SetCompletion(ctx, p.ID, path.Completion{Key: "k", Status: path.Done, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(ctx, dst); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	b, err := Open(ctx, dst)
	if err != nil {
		t.Fatalf("opening backup: %v", err)
	}
	defer b.Close()
	got, err := b.Profile(ctx, p.ID)
	if err != nil || got.Name != p.Name {
		t.Errorf("backup Profile = %+v, %v", got, err)
	}
	if err := s.Backup(ctx, dst); !errors.Is(err, ErrExists) {
		t.Errorf("second Backup err = %v, want ErrExists", err)
	}
}

func TestPing(t *testing.T) {
	s := open(t)
	if err := s.Ping(context.Background()); err != nil {
		t.Errorf("Ping: %v", err)
	}
}

func rawDB(t *testing.T, file string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOpenNewerSchema(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "new.db")
	if _, err := rawDB(t, file).ExecContext(ctx, `PRAGMA user_version = 999`); err != nil {
		t.Fatal(err)
	}
	_, err := Open(ctx, file)
	if err == nil || !strings.Contains(err.Error(), "newer than this binary") {
		t.Errorf("Open err = %v, want newer-schema error", err)
	}
}

func TestMigrateFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t, filepath.Join(t.TempDir(), "f.db"))
	ms := []migration{
		{n: 1, name: "0001_ok.sql", sql: `CREATE TABLE a (id INTEGER)`},
		{n: 2, name: "0002_bad.sql", sql: `CREATE TABLE b (id INTEGER); CREATE TABLE a (id INTEGER)`},
	}
	if err := migrateWith(ctx, db, ms); err == nil {
		t.Fatal("migrateWith succeeded with a broken migration")
	}
	var v int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil || v != 1 {
		t.Errorf("user_version = %d, %v, want 1", v, err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'b'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("partial table b exists: %d, %v", n, err)
	}
}

func TestApplyMigrationSkipsApplied(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t, filepath.Join(t.TempDir(), "s.db"))
	m := migration{n: 1, name: "0001_x.sql", sql: `CREATE TABLE a (id INTEGER)`}
	if err := applyMigration(ctx, db, m); err != nil {
		t.Fatal(err)
	}
	// A second process holding a stale version must not re-apply (CREATE would fail).
	if err := applyMigration(ctx, db, m); err != nil {
		t.Errorf("re-applying: %v", err)
	}
}

func TestBackupFileLeavesSourceUnmigrated(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "old.db")
	db := rawDB(t, src)
	if _, err := db.ExecContext(ctx, `CREATE TABLE a (id INTEGER); INSERT INTO a VALUES (7); PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copy.db")
	if err := BackupFile(ctx, src, dst); err != nil {
		t.Fatalf("BackupFile: %v", err)
	}
	var v int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil || v != 1 {
		t.Errorf("source user_version = %d, %v, want 1", v, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'profiles'`).Scan(&v); err != nil || v != 0 {
		t.Errorf("source was migrated: %d, %v", v, err)
	}
	cp := rawDB(t, dst)
	var n int
	if err := cp.QueryRowContext(ctx, `SELECT id FROM a`).Scan(&n); err != nil || n != 7 {
		t.Errorf("copy row = %d, %v", n, err)
	}
	if err := cp.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil || v != 1 {
		t.Errorf("copy user_version = %d, %v", v, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}

func TestBackupFileExistingTarget(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "s.db")
	if _, err := rawDB(t, src).ExecContext(ctx, `CREATE TABLE a (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "keep.db")
	if err := os.WriteFile(dst, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BackupFile(ctx, src, dst); !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "precious" {
		t.Errorf("target changed: %q", b)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}

func TestCopyExclusive(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst")
	if err := copyExclusive(src, dst); err != nil {
		t.Fatalf("copyExclusive: %v", err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "data" {
		t.Fatalf("dst = %q, %v", b, err)
	}
	if err := os.WriteFile(src, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyExclusive(src, dst); !errors.Is(err, ErrExists) {
		t.Fatalf("second copy err = %v, want ErrExists", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "data" {
		t.Fatalf("existing dst changed to %q", b)
	}
}

func TestMigrateBackfillsStudyLog(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "v3.db")
	// Build a v3 database: every migration before 0004, then old data.
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	v := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "0004") || e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join("migrations", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("applying %s: %v", e.Name(), err)
		}
		v++
	}
	if v != 3 {
		t.Fatalf("applied %d migrations, want 3", v)
	}
	for _, q := range []string{
		fmt.Sprintf("PRAGMA user_version = %d", v),
		`INSERT INTO profiles (id, name, years_experience, home_skill_id, goal_kind, goal_text, daily_minutes, created_at) VALUES (1, 'Ada', 5, 2, 'role', 'backend engineer', 60, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO completions VALUES (1, 'k1', 'done', '2026-01-02T00:00:00.000000000Z')`,
		`INSERT INTO completions VALUES (1, 'k2', 'skipped', '2026-01-03T00:00:00.000000000Z')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seeding v3 database: %v\n%s", err, q)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatalf("Open v3 database: %v", err)
	}
	defer s.Close()
	got, err := s.StudyLog(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []path.StudyEntry{
		{Key: "k1", Kind: path.StudyDone, At: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
		{Key: "k2", Kind: path.StudySkip, At: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)},
	}
	if len(got) != len(want) {
		t.Fatalf("StudyLog = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Kind != want[i].Kind || got[i].Minutes != 0 || !got[i].At.Equal(want[i].At) {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
