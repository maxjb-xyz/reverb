package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func pragma(t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, name string) string {
	t.Helper()
	var v string
	if err := q.QueryRowContext(context.Background(), "PRAGMA "+name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

func TestOpenSetsPragmasOnEveryConnection(t *testing.T) {
	st := openMigrated(t)
	// Hold several connections at once so the pool must open new ones.
	for i := 0; i < 4; i++ {
		c, err := st.DB().Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for name, want := range map[string]string{
			"journal_mode": "wal", "synchronous": "1", "busy_timeout": "5000", "foreign_keys": "1",
		} {
			if got := pragma(t, c, name); got != want {
				t.Errorf("conn %d: %s = %q, want %q", i, name, got, want)
			}
		}
	}
}

func TestWritesDontWaitForAnOpenRead(t *testing.T) {
	st := openMigrated(t)
	ctx := context.Background()
	rows, err := st.DB().QueryContext(ctx, "SELECT name FROM sqlite_master")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	rows.Next() // the read is now under way
	if err := st.SetLibraryVersion(ctx, 3); err != nil {
		t.Fatalf("write during a read: %v", err)
	}
}

func TestOpenInMemory(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	// Each connection to :memory: is its own database.
	st.DB().SetMaxOpenConns(1)
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryVersion(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(":memory:"); err == nil {
		t.Fatal("a file named :memory: was created")
	}
}

func TestCloseLeavesOneFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("%s still there after Close (err %v)", suffix, err)
		}
	}
}

// A background job can still hold a connection at shutdown. The main file must
// be complete all the same, since that is what people copy.
func TestCloseWithBusyConnectionStillFillsMainFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	held, err := st.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := st.SetLibraryVersion(context.Background(), 9); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if got := copiedVersion(t, path, filepath.Join(dir, "copy.db")); got != 9 {
		t.Fatalf("library_version in the copied file = %d, want 9", got)
	}
}

func TestPreMigrationBackupIsCompleteWithWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryVersion(context.Background(), 4); err != nil {
		t.Fatal(err) // still only in the -wal file
	}
	latest := latestMigrationVersion()
	if err := goose.DownTo(st.DB(), "migrations", latest-1); err != nil {
		t.Fatal(err)
	}
	cur, err := goose.GetDBVersion(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(path + ".pre-migrate-v*.bak")
	if len(matches) != 1 {
		t.Fatalf("backups = %v, want one for v%d", matches, cur)
	}
	if got := copiedVersion(t, matches[0], filepath.Join(t.TempDir(), "copy.db")); got != 4 {
		t.Fatalf("library_version in the backup = %d, want 4", got)
	}
}

// copiedVersion copies just src, without any -wal file, and reads it.
func copiedVersion(t *testing.T, src, dst string) int64 {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := st.LibraryVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}
