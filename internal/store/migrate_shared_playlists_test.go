package store

import (
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration0032_SharedPlaylists(t *testing.T) {
	st := openMigrated(t)
	db := st.DB()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string) (n int) {
		t.Helper()
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	exec(`INSERT INTO roles (id, name) VALUES ('r','R')`)
	exec(`INSERT INTO users (id, username, password_hash, role_id) VALUES ('u1','a','h','r'), ('u2','b','h','r')`)
	// Two people with the same import, which only the new schema allows.
	exec(`INSERT INTO synced_playlists (id, source, external_id, name, tracks_json, created_at, owner_user_id, sync_enabled)
	      VALUES ('p1','spotify','x','P','[]',1,'u1',1), ('p2','spotify','x','P','[]',2,'u2',1)`)
	exec(`INSERT INTO playlist_members VALUES ('p1','u2','viewer',1)`)

	if err := goose.DownTo(db, "migrations", 31); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM synced_playlists`); n != 2 {
		t.Fatalf("down kept %d playlists, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM synced_playlists WHERE id = 'p1' AND external_id = 'x' AND sync_enabled = 1`); n != 1 {
		t.Fatal("down changed the older playlist")
	}
	if _, err := db.Exec(`INSERT INTO synced_playlists (id, source, external_id, name, tracks_json, created_at) VALUES ('p3','spotify','x','P','[]',3)`); err == nil {
		t.Fatal("down didn't bring the unique index back")
	}

	if err := goose.UpTo(db, "migrations", 32); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM synced_playlists WHERE shared_everyone = 0 AND revision = 0`); n != 2 {
		t.Fatal("existing playlists must come out private")
	}
	if n := count(`SELECT COUNT(*) FROM playlist_members`); n != 0 {
		t.Fatal("existing playlists must come out private")
	}
	// Shares go with the playlist and with the person.
	exec(`INSERT INTO playlist_members VALUES ('p1','u2','viewer',1), ('p2','u1','collaborator',1)`)
	exec(`DELETE FROM synced_playlists WHERE id = 'p1'`)
	if n := count(`SELECT COUNT(*) FROM playlist_members`); n != 1 {
		t.Fatalf("%d shares left, want 1", n)
	}
	if _, err := db.Exec(`INSERT INTO playlist_members VALUES ('p2','u2','boss',1)`); err == nil {
		t.Fatal("unknown role accepted")
	}
}
