package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/store"
)

func lifecycleStore(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/life.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	s := NewService(st.Q(), time.Now)
	if err := s.EnsureSeed(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, st
}

func mustUser(t *testing.T, s *Service, name, role string) string {
	t.Helper()
	id, err := s.CreateUser(context.Background(), name, "pw123456", role)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustSession(t *testing.T, s *Service, uid string) string {
	t.Helper()
	tok, err := s.CreateSession(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestAdminSetPasswordEndsAllSessions(t *testing.T) {
	s, _ := lifecycleStore(t)
	ctx := context.Background()
	bob, ann := mustUser(t, s, "bob", "role-user"), mustUser(t, s, "ann", "role-user")
	b1, b2, a1 := mustSession(t, s, bob), mustSession(t, s, bob), mustSession(t, s, ann)

	changed := s.AccessChanged()
	if err := s.AdminSetPassword(ctx, bob, "short"); err == nil {
		t.Fatal("weak password accepted")
	}
	if _, err := s.Check(ctx, b1); err != nil || closed(changed) {
		t.Fatalf("a refused reset must change nothing: %v", err)
	}
	if err := s.AdminSetPassword(ctx, bob, "newpw123456"); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{b1, b2} {
		if _, err := s.Check(ctx, tok); !errors.Is(err, ErrSessionEnded) {
			t.Fatalf("bob's session survived a reset: %v", err)
		}
	}
	if _, err := s.Check(ctx, a1); err != nil {
		t.Fatalf("ann's session ended too: %v", err)
	}
	if !closed(changed) {
		t.Fatal("no announcement")
	}
	if _, err := s.Login(ctx, "bob", "newpw123456"); err != nil {
		t.Fatal(err)
	}
}

func TestDisablingEndsSessionsForGood(t *testing.T) {
	s, _ := lifecycleStore(t)
	ctx := context.Background()
	bob := mustUser(t, s, "bob", "role-user")
	tok := mustSession(t, s, bob)
	changed := s.AccessChanged()
	if err := s.SetUserDisabled(ctx, bob, true); err != nil {
		t.Fatal(err)
	}
	if !closed(changed) {
		t.Fatal("no announcement")
	}
	if err := s.SetUserDisabled(ctx, bob, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Check(ctx, tok); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("re-enabling revived the session: %v", err)
	}
}

func TestAccessChangesAreAnnounced(t *testing.T) {
	s, _ := lifecycleStore(t)
	ctx := context.Background()
	if _, err := s.SetupOwner(ctx, "owner", "pw123456"); err != nil {
		t.Fatal(err)
	}
	bob := mustUser(t, s, "bob", "role-user")
	tok := mustSession(t, s, bob)
	cu, err := s.Check(ctx, tok)
	if err != nil {
		t.Fatal(err)
	}
	for name, fn := range map[string]func() error{
		"logout":      func() error { return s.Logout(ctx, mustSession(t, s, bob)) },
		"logout all":  func() error { return s.LogoutAll(ctx, bob, tok) },
		"end session": func() error { return s.EndSession(ctx, bob, cu.SessionID) },
		"user role":   func() error { return s.UpdateUserRole(ctx, bob, "role-requester") },
		"role caps":   func() error { return s.UpdateRole(ctx, "role-requester", "Requester", []string{CapRequest}) },
	} {
		ch := s.AccessChanged()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !closed(ch) {
			t.Errorf("%s: not announced", name)
		}
	}
}

func TestCheckDoesNotCountAsUse(t *testing.T) {
	s, q, now, uid := clockedService(t)
	tok := mustSession(t, s, uid)
	*now = now.Add(48 * time.Hour)
	if _, err := s.Check(context.Background(), tok); err != nil {
		t.Fatal(err)
	}
	if q.userTouches.Load()+q.sessionTouches.Load()+q.renewals.Load() != 0 {
		t.Fatal("Check wrote to the database")
	}
	*now = now.Add(sessionTTL)
	if _, err := s.Check(context.Background(), tok); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("expired session: %v", err)
	}
}

// userRows gives userID a row everywhere the schema can name a user.
func userRows(t *testing.T, conn *sql.DB, userID string) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(s string) string { return s + "-" + userID }
	exec(`INSERT OR IGNORE INTO catalog_entity (id, kind, created_at) VALUES ('trk_1','track',1)`)
	exec(`INSERT INTO sessions (id, token_hash, user_id, expires_at) VALUES (?,?,?,?)`, id("s"), id("hash"), userID, 1<<40)
	exec(`INSERT INTO requests (id, requested_by, decided_by, source, external_id, title, artist, status) VALUES (?,?,?,'spotify','x','T','A','pending')`, id("r"), userID, userID)
	exec(`INSERT INTO download_jobs (id, dedup_key, initiated_by) VALUES (?,?,?)`, id("j"), id("j"), userID)
	exec(`INSERT INTO invites (id, code, created_by, used_by, used_at) VALUES (?,?,?,?,1)`, id("used"), id("used"), userID, userID)
	exec(`INSERT INTO invites (id, code, created_by) VALUES (?,?,?)`, id("open"), id("open"), userID)
	exec(`INSERT INTO notifications (id, user_id, type, title, body, created_at) VALUES (?,?,'t','t','b',1)`, id("n"), userID)
	exec(`INSERT INTO plays (id, user_id, catalog_id, played_at, ms_played, created_at) VALUES (?,?,'trk_1',1,1,1)`, id("p"), userID)
	exec(`INSERT INTO listen_events (id, user_id, catalog_id, started_at, ms_played, outcome, created_at) VALUES (?,?,'trk_1',1,1,'completed',1)`, id("l"), userID)
	exec(`INSERT INTO client_receipts (user_id, kind, client_id, ref_id, created_at) VALUES (?,'play','c','p',1)`, userID)
	exec(`INSERT INTO taste_signals (id, user_id, kind, created_at) VALUES (?,?,'download',1)`, id("ts"), userID)
	exec(`INSERT INTO taste_feedback (user_id, target_kind, target_key, created_at) VALUES (?,'track','k',1)`, userID)
	exec(`INSERT INTO scrobble_link (user_id, provider, session_key, created_at) VALUES (?,'lastfm','k',1)`, userID)
	exec(`INSERT INTO scrobble_queue (id, user_id, provider, title, artist, played_at, created_at) VALUES (?,?,'lastfm','T','A',1,1)`, id("q"), userID)
	exec(`INSERT INTO mixes (id, user_id, kind, name, recipe, created_at, updated_at) VALUES (?,?,'custom','M','{}',1,1)`, id("m"), userID)
	exec(`INSERT INTO discover_prefs (user_id, updated_at) VALUES (?,1)`, userID)
	exec(`INSERT INTO discover_items (id, user_id, week, position, title, artist, created_at) VALUES (?,?,'2027-W01',1,'T','A',1)`, id("d"), userID)
	exec(`INSERT INTO synced_playlists (id, source, external_id, name, tracks_json, created_at, owner_user_id) VALUES (?,'local',?,'P','[]',1,?)`, id("pl"), id("pl"), userID)
	exec(`INSERT INTO settings (key, value) VALUES (?,'{}')`, "playback:"+userID)
	link := fmt.Sprintf(`{"reverbUserId":%q,"discordId":%q}`, userID, id("disc"))
	exec(`INSERT INTO settings (key, value) VALUES (?,?)`, "discord:user:"+userID, link)
	exec(`INSERT INTO settings (key, value) VALUES (?,?)`, "discord:link:"+id("disc"), link)
}

// columnsNamingUsers lists the "table.column" pairs that hold a user id: every
// foreign key to users and every column called user_id. Those with ON DELETE
// CASCADE are left out, because SQLite clears them.
func columnsNamingUsers(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	rows, err := conn.Query(`
		SELECT m.name || '.' || f."from" FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f."table" = 'users' AND f.on_delete <> 'CASCADE'
		UNION
		SELECT m.name || '.' || c.name FROM sqlite_master m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND c.name = 'user_id' AND NOT EXISTS (
			SELECT 1 FROM pragma_foreign_key_list(m.name) f
			WHERE f."from" = c.name AND f."table" = 'users' AND f.on_delete = 'CASCADE')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func countRows(t *testing.T, conn *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestDeleteUserLeavesNoTrace(t *testing.T) {
	s, st := lifecycleStore(t)
	ctx := context.Background()
	conn := st.DB()
	owner, err := s.SetupOwner(ctx, "owner", "pw123456")
	if err != nil {
		t.Fatal(err)
	}
	bob, ann := mustUser(t, s, "bob", "role-user"), mustUser(t, s, "ann", "role-user")
	userRows(t, conn, bob)
	userRows(t, conn, ann)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`UPDATE requests SET decided_by = ? WHERE requested_by = ?`, bob, ann)
	mustExec(`INSERT INTO settings (key, value) VALUES ('discord:link:unlinked','')`)

	cols := columnsNamingUsers(t, conn)
	before := map[string]int{}
	for _, c := range cols {
		table, col, _ := strings.Cut(c, ".")
		if countRows(t, conn, "SELECT COUNT(*) FROM "+table+" WHERE "+col+" = ?", bob) == 0 {
			t.Errorf("%s names a user but this test puts nothing there: add it to userRows, and to user_delete.sql", c)
		}
		before[c] = countRows(t, conn, "SELECT COUNT(*) FROM "+table+" WHERE "+col+" = ?", ann)
	}

	// Ann was told about Bob's request.
	mustExec(`INSERT INTO notifications (id, user_id, type, title, body, request_id, created_at) VALUES ('about-bob',?,'t','t','b',?,1)`, ann, "r-"+bob)

	changed := s.AccessChanged()
	if err := s.DeleteUser(ctx, bob); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if !closed(changed) {
		t.Error("no announcement")
	}
	for _, c := range cols {
		table, col, _ := strings.Cut(c, ".")
		if n := countRows(t, conn, "SELECT COUNT(*) FROM "+table+" WHERE "+col+" = ?", bob); n != 0 {
			t.Errorf("%s still names bob in %d rows", c, n)
		}
		if n := countRows(t, conn, "SELECT COUNT(*) FROM "+table+" WHERE "+col+" = ?", ann); n != before[c] {
			t.Errorf("%s: ann had %d rows, now %d", c, before[c], n)
		}
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM settings WHERE key LIKE '%` + bob + `%' OR value LIKE '%` + bob + `%'`:          0,
		`SELECT COUNT(*) FROM settings WHERE key LIKE '%` + ann + `%'`:                                        3,
		`SELECT COUNT(*) FROM settings WHERE key = 'discord:link:unlinked'`:                                   1,
		`SELECT COUNT(*) FROM notifications WHERE id = 'about-bob'`:                                           0,
		`SELECT COUNT(*) FROM requests WHERE requested_by = '` + ann + `' AND decided_by IS NULL`:             1,
		`SELECT COUNT(*) FROM download_jobs WHERE id = 'j-` + bob + `' AND initiated_by IS NULL`:              1,
		`SELECT COUNT(*) FROM invites WHERE id = 'used-` + bob + `' AND used_at IS NOT NULL`:                  1,
		`SELECT COUNT(*) FROM invites WHERE id = 'open-` + bob + `'`:                                          0,
		`SELECT COUNT(*) FROM synced_playlists WHERE id = 'pl-` + bob + `' AND owner_user_id='` + owner + `'`: 1,
	} {
		if n := countRows(t, conn, q); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
	if n := countRows(t, conn, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("%d broken references", n)
	}
	if err := s.DeleteUser(ctx, bob); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("second delete = %v", err)
	}
}

func TestDeleteUserIsAllOrNothing(t *testing.T) {
	s, st := lifecycleStore(t)
	ctx := context.Background()
	if _, err := s.SetupOwner(ctx, "owner", "pw123456"); err != nil {
		t.Fatal(err)
	}
	bob := mustUser(t, s, "bob", "role-user")
	userRows(t, st.DB(), bob)
	// Something the deletion doesn't know about still points at Bob.
	if _, err := st.DB().Exec(`CREATE TABLE later (user_id TEXT REFERENCES users(id))`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO later VALUES (?)`, bob); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, bob); err == nil {
		t.Fatal("expected a foreign key error")
	}
	for _, table := range []string{"sessions", "plays", "mixes", "scrobble_link"} {
		if n := countRows(t, st.DB(), "SELECT COUNT(*) FROM "+table+" WHERE user_id = ?", bob); n != 1 {
			t.Errorf("%s: %d rows after a failed delete, want 1", table, n)
		}
	}
	if n := countRows(t, st.DB(), "SELECT COUNT(*) FROM synced_playlists WHERE owner_user_id = ?", bob); n != 1 {
		t.Error("playlist moved although the delete failed")
	}
}

func TestDeleteUserStillProtectsTheOwner(t *testing.T) {
	s, _ := lifecycleStore(t)
	owner, err := s.SetupOwner(context.Background(), "owner", "pw123456")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(context.Background(), owner); !errors.Is(err, ErrOwnerProtected) {
		t.Fatalf("err = %v", err)
	}
}
