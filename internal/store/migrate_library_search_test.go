package store

import (
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMigration0030_KeepsTheIndexBothWays: an existing library index survives
// the upgrade, and the downgrade.
func TestMigration0030_KeepsTheIndexBothWays(t *testing.T) {
	st := openMigrated(t)
	count := func() (n int) {
		t.Helper()
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM library_tracks`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := goose.DownTo(st.DB(), "migrations", 29); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO library_tracks (library_track_id, title, epoch) VALUES ('a', 'A', 1), ('b', 'B', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(st.DB(), "migrations"); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("%d tracks after the upgrade, want 2", n)
	}
	var seq, complete int
	if err := st.DB().QueryRow(`SELECT seq, complete FROM library_index_state`).Scan(&seq, &complete); err != nil || seq != 0 || complete != 0 {
		t.Fatalf("state = %d %d %v", seq, complete, err)
	}
	if err := goose.DownTo(st.DB(), "migrations", 29); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("%d tracks after the downgrade, want 2", n)
	}
}
