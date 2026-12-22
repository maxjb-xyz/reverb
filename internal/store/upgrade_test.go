package store

import (
	"database/sql"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// tableNames lists the ordinary tables.
func tableNames(t *testing.T, d *sql.DB) []string {
	t.Helper()
	var out []string
	for _, r := range allRows(t, d, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'goose_%' AND name NOT LIKE '%_fts%' AND name != 'library_words' ORDER BY name`) {
		out = append(out, strings.Trim(r, "|"))
	}
	return out
}

func allRows(t *testing.T, d *sql.DB, query string) []string {
	t.Helper()
	rows, err := d.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		for i := range vals {
			vals[i] = new(sql.NullString)
		}
		if err := rows.Scan(vals...); err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		for _, v := range vals {
			s := v.(*sql.NullString)
			fmt.Fprintf(&sb, "%s|", map[bool]string{true: s.String, false: "NULL"}[s.Valid])
		}
		out = append(out, sb.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func healthy(t *testing.T, d *sql.DB, when string) {
	t.Helper()
	if bad := allRows(t, d, `PRAGMA foreign_key_check`); len(bad) > 0 {
		t.Errorf("%s: broken references: %v", when, bad)
	}
	if ok := allRows(t, d, `PRAGMA integrity_check`); !reflect.DeepEqual(ok, []string{"ok|"}) {
		t.Errorf("%s: %v", when, ok)
	}
}

// TestUpgradeFromV040 takes a v0.4.0 database (migration 28) with rows in every
// table to the current schema, back, and up again.
func TestUpgradeFromV040(t *testing.T) {
	st := openMigrated(t)
	d := st.DB()
	if err := goose.DownTo(d, "migrations", 28); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO roles (id, name, is_system, capabilities) VALUES ('ra', 'Admin', 1, '["admin"]'), ('ru', 'User', 1, '["request"]')`,
		`INSERT INTO users (id, username, password_hash, role_id, is_owner, last_seen) VALUES ('u1', 'owner', 'h', 'ra', 1, 5), ('u2', 'Bob', 'h', 'ru', 0, NULL), ('u3', 'gone', 'h', 'ru', 0, 1)`,
		`UPDATE users SET disabled = 1 WHERE id = 'u3'`,
		`INSERT INTO sessions (id, token_hash, expires_at, user_id) VALUES ('s1', 'x1', 9999999999, 'u1'), ('s2', 'x2', 1, 'u2'), ('s3', 'x3', 9999999999, NULL)`,
		`INSERT INTO invites (id, code, role_id, created_by, used_by, used_at) VALUES ('i1', 'c1', 'ru', 'u1', 'u2', 3), ('i2', 'c2', NULL, 'u1', NULL, NULL)`,
		`INSERT INTO settings (key, value) VALUES ('playback:u1', '{"a":1}'), ('library_identity', 'builtin')`,
		`INSERT INTO adapter_instances (id, type, name, config_json) VALUES ('a1', 'search', 'spotify', '{"clientId":"x"}')`,
		`INSERT INTO synced_playlists (id, source, external_id, name, tracks_json, sync_enabled, sync_interval_sec, created_at, mode, owner_user_id) VALUES
			('p1', 'spotify', 'sp1', 'Mirror', '[{"source":"spotify","externalId":"1","title":"é"}]', 1, 3600, 1, 'synced', 'u2'),
			('p2', 'local', 'p2', 'Mine', '[]', 0, 0, 2, 'once', 'u1'), ('p3', 'spotify', 'sp3', 'Old', '[]', 0, 0, 0, 'synced', NULL)`,
		`INSERT INTO download_jobs (id, dedup_key, status, initiated_by, canonical_id, cover_art_id, library_track_id) VALUES ('j1', 'k', 'completed', 'u2', 'trk_1', 'c', 't1'), ('j2', 'k2', 'queued', NULL, '', NULL, NULL)`,
		`INSERT INTO requests (id, requested_by, source, external_id, title, artist, status, decided_by, download_job_id) VALUES ('r1', 'u2', 'deezer', '1', 'T', 'A', 'approved', 'u1', 'j1')`,
		`INSERT INTO notifications (id, user_id, type, title, body, request_id, read, created_at) VALUES ('n1', 'u2', 'request_approved', 'T', 'B', 'r1', 0, 1), ('n2', 'u1', 'x', 'T', 'B', NULL, 1, 2)`,
		`INSERT INTO catalog_entity (id, kind, title, artist, created_at) VALUES ('trk_1', 'track', 'T', 'A', 1), ('trk_2', 'track', 'U', 'A', 1)`,
		`INSERT INTO catalog_alias VALUES ('norm', 't|a', 'trk_1', 1), ('isrc', 'I', 'trk_1', 1)`,
		`INSERT INTO backend_binding VALUES ('trk_1', 'builtin', 't1', 'c', 0, 1, 1)`,
		`INSERT INTO plays VALUES ('pl1', 'u1', 'trk_1', 5, 1000, 1, 5), ('pl2', 'u2', 'trk_2', 6, 1000, 0, 6)`,
		`INSERT INTO scrobble_link (user_id, provider, session_key, created_at) VALUES ('u1', 'lastfm', 'sk', 1)`,
		`INSERT INTO scrobble_queue (id, user_id, provider, title, artist, played_at, created_at) VALUES ('q1', 'u1', 'lastfm', 'T', 'A', 5, 5)`,
		`INSERT INTO listen_events (id, user_id, catalog_id, started_at, ms_played, outcome, created_at) VALUES ('l1', 'u2', 'trk_1', 5, 1, 'completed', 5)`,
		`INSERT INTO taste_signals (id, user_id, kind, catalog_id, created_at) VALUES ('ts1', 'u1', 'playlist_add', 'trk_1', 1)`,
		`INSERT INTO taste_feedback (user_id, target_kind, target_key, created_at) VALUES ('u1', 'track', 'trk_2', 1)`,
		`INSERT INTO library_tracks (library_track_id, title, artist, artist_key, genres, epoch) VALUES ('t1', 'T', 'A', 'a', 'Rock; Pop', 3), ('t2', 'Ü', 'B', 'b', '', 3)`,
		`INSERT INTO library_track_genres VALUES ('t1', 'rock'), ('t1', 'pop')`,
		`INSERT INTO artist_external VALUES ('a', 'deezer', '9', 'A', 1)`,
		`INSERT INTO artist_similar VALUES ('a', 'deezer', 'b', 'B', '10', '', 0, 1)`,
		`INSERT INTO mixes (id, user_id, kind, name, recipe, created_at, updated_at) VALUES ('m1', 'u1', 'daily', 'D', '{}', 1, 1)`,
		`INSERT INTO discover_prefs (user_id, updated_at) VALUES ('u2', 1)`,
		`INSERT INTO discover_items (id, user_id, week, position, title, artist, created_at) VALUES ('d1', 'u2', '2027-W01', 0, 'T', 'A', 1)`,
		`INSERT INTO track_features (library_track_id, embedding, energy, analyzed_at) VALUES ('t1', x'00000000', 0.5, 1)`,
		`INSERT INTO lyrics VALUES ('k', 1, '[00:00]la', 'lrclib', 1)`,
		`INSERT INTO match_cache (source, external_id, library_track_id) VALUES ('deezer', '1', 't1'), ('deezer', '2', NULL)`,
		`INSERT INTO artist_external_map VALUES ('ar', 'deezer', '9', 1, 1)`,
		`INSERT INTO album_external_map VALUES ('al', 'deezer', '9', 1, 1)`,
		`INSERT INTO discography_cache VALUES ('deezer', '9', '[]', 1)`,
		`INSERT INTO album_coverage (source, external_album_id, coverage_json, fetched_at) VALUES ('deezer', '9', '{}', 1)`,
	} {
		exec(q)
	}
	healthy(t, d, "before")

	schema := func() []string {
		s := allRows(t, d, `SELECT type, name, tbl_name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY 1, 2`)
		for _, tbl := range tableNames(t, d) {
			cols := allRows(t, d, `SELECT '`+tbl+`', name, type, "notnull", dflt_value, pk FROM pragma_table_info('`+tbl+`')`)
			s = append(s, cols...)
		}
		sort.Strings(s)
		return s
	}
	before := schema()
	query, data := map[string]string{}, map[string][]string{}
	for _, tbl := range tableNames(t, d) {
		var cols []string
		for _, c := range allRows(t, d, `SELECT name FROM pragma_table_info('`+tbl+`')`) {
			cols = append(cols, `"`+strings.Trim(c, "|")+`"`)
		}
		query[tbl] = `SELECT ` + strings.Join(cols, ",") + ` FROM ` + tbl + ` ORDER BY 1, 2`
		if data[tbl] = allRows(t, d, query[tbl]); len(data[tbl]) == 0 {
			t.Errorf("no rows in %s: add some to the test", tbl)
		}
	}
	same := func(when string) {
		t.Helper()
		healthy(t, d, when)
		for tbl, want := range data {
			if got := allRows(t, d, query[tbl]); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %s = %v\nwant %v", when, tbl, got, want)
			}
		}
	}

	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	same("after the upgrade")
	current := schema()

	// What the new version adds, all of it lost or kept safely on the way down.
	for _, q := range []string{
		`INSERT INTO playlist_members VALUES ('p1', 'u1', 'collaborator', 1)`,
		`INSERT INTO client_receipts VALUES ('u1', 'play', 'c', 'pl1', 1)`,
		`INSERT INTO likes (user_id, kind, target_key, title, liked_at_ms, seq) VALUES ('u1', 'track', 'trk_1', 'T', 1, 1)`,
		`INSERT INTO like_state (user_id, generation, seq) VALUES ('u1', 'g', 1)`,
		`INSERT INTO like_tombstones VALUES ('u1', 'track', 'trk_9', 1, 1)`,
		`INSERT INTO followed_artists VALUES ('f1', 'a', 'A', '', 1)`,
		`INSERT INTO followed_artist_sources (artist_id, source, external_id) VALUES ('f1', 'deezer', '9')`,
		`INSERT INTO artist_follows VALUES ('u1', 'f1', 1)`,
		`INSERT INTO artist_releases (artist_id, source, kind, title_key, external_id, name, first_seen_at) VALUES ('f1', 'deezer', 'album', 't', '1', 'T', 1)`,
		`INSERT INTO release_alerts (user_id, artist_id, kind, title_key, source, created_at) VALUES ('u1', 'f1', 'album', 't', 'deezer', 1)`,
		`INSERT INTO follow_prefs VALUES ('u1', 0, 1)`,
		`INSERT INTO library_albums (doc_id, album_id, name) VALUES (1, 'al', 'A')`,
		`INSERT INTO library_artists (doc_id, artist_id, name) VALUES (1, 'ar', 'A')`,
		`INSERT INTO library_tracks_fts (rowid, title, artist, album) VALUES (1, 't', 'a', 'x')`,
		`INSERT INTO library_tombstones VALUES ('t9', 1, 1)`,
	} {
		exec(q)
	}
	healthy(t, d, "with new rows")
	if err := goose.DownTo(d, "migrations", 28); err != nil {
		t.Fatal(err)
	}
	same("after the downgrade")
	if got := schema(); !reflect.DeepEqual(got, before) {
		t.Errorf("the downgrade leaves another schema:\n%s", diffLines(before, got))
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	same("after the second upgrade")
	if got := schema(); !reflect.DeepEqual(got, current) {
		t.Errorf("the second upgrade gives another schema:\n%s", diffLines(current, got))
	}
}

func diffLines(want, got []string) string {
	has := func(list []string, s string) bool {
		i := sort.SearchStrings(list, s)
		return i < len(list) && list[i] == s
	}
	var sb strings.Builder
	for _, l := range want {
		if !has(got, l) {
			sb.WriteString("- " + l + "\n")
		}
	}
	for _, l := range got {
		if !has(want, l) {
			sb.WriteString("+ " + l + "\n")
		}
	}
	return sb.String()
}
