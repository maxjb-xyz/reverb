package store

import (
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration0035_FollowsGoesDownAndUp(t *testing.T) {
	st := openMigrated(t)
	if _, err := st.DB().Exec(`INSERT INTO notifications (id, user_id, type, title, body, created_at) VALUES ('n', 'u', 'request_pending', 't', 'b', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(st.DB(), "migrations", 34); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`SELECT 1 FROM artist_follows`); err == nil {
		t.Fatal("artist_follows is still there")
	}
	if err := goose.Up(st.DB(), "migrations"); err != nil {
		t.Fatal(err)
	}
	var data string
	if err := st.DB().QueryRow(`SELECT data_json FROM notifications WHERE id = 'n'`).Scan(&data); err != nil || data != "" {
		t.Fatalf("data_json = %q %v", data, err)
	}
	if _, err := st.DB().Exec(`SELECT 1 FROM artist_follows`); err != nil {
		t.Fatal(err)
	}
}
