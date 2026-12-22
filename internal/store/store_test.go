package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

func openMigrated(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestUsersRolesRoundTrip(t *testing.T) {
	st := openMigrated(t) // existing helper in this file
	ctx := context.Background()
	q := st.Q()
	if err := q.CreateRole(ctx, db.CreateRoleParams{ID: "role-user", Name: "User", IsSystem: 1, Capabilities: `["can_request"]`}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateUser(ctx, db.CreateUserParams{ID: "u1", Username: "alice", PasswordHash: "h", RoleID: "role-user", IsOwner: 0}); err != nil {
		t.Fatal(err)
	}
	u, err := q.GetUserByUsername(ctx, "ALICE") // NOCASE
	if err != nil || u.ID != "u1" {
		t.Fatalf("case-insensitive lookup failed: %v %+v", err, u)
	}
	n, _ := q.CountUsers(ctx)
	if n != 1 {
		t.Fatalf("want 1 user, got %d", n)
	}
}

func TestLibraryVersionDefaultsToOne(t *testing.T) {
	st := openMigrated(t)
	v, err := st.LibraryVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != 1 {
		t.Fatalf("library_version = %d, want 1", v)
	}
}

func TestLibraryVersionSetAndGet(t *testing.T) {
	st := openMigrated(t)
	if err := st.Q().SetLibraryVersion(context.Background(), "5"); err != nil {
		t.Fatal(err)
	}
	v, err := st.LibraryVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != 5 {
		t.Fatalf("library_version = %d, want 5", v)
	}
}

func TestSetAndGetLibraryVersion(t *testing.T) {
	st, err := Open(t.TempDir() + "/lv.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.SetLibraryVersion(ctx, 7); err != nil {
		t.Fatal(err)
	}
	v, err := st.LibraryVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v != 7 {
		t.Fatalf("library_version = %d, want 7", v)
	}
}

func TestDownloadJobRoundTrip(t *testing.T) {
	st, err := Open(t.TempDir() + "/dj.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := st.Q()

	if err := q.InsertDownloadJob(ctx, db.InsertDownloadJobParams{
		ID: "j1", DedupKey: "dk1", RequestJson: `{"title":"Song"}`, DownloaderName: "spotdl",
		Status: "queued", Progress: 0, Error: "", OutputPath: "",
		LibraryTrackID: sql.NullString{}, Priority: 0, RequestedBy: sql.NullString{}, Attempts: 0,
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	got, err := q.GetDownloadJob(ctx, "j1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.DedupKey != "dk1" || got.Status != "queued" || got.DownloaderName != "spotdl" {
		t.Fatalf("round trip mismatch: %+v", got)
	}

	// Dedup-join lookup finds the active (queued) job.
	active, err := q.GetActiveDownloadJobByDedup(ctx, "dk1")
	if err != nil {
		t.Fatalf("active lookup: %v", err)
	}
	if active.ID != "j1" {
		t.Fatalf("active = %q, want j1", active.ID)
	}

	// Move to running, then completed; finished_at must be set.
	if err := q.UpdateDownloadJobStatus(ctx, db.UpdateDownloadJobStatusParams{
		Status: "running", ID: "j1",
	}); err != nil {
		t.Fatalf("status running: %v", err)
	}
	if err := q.UpdateDownloadJobStatus(ctx, db.UpdateDownloadJobStatusParams{
		Status: "completed", ID: "j1",
	}); err != nil {
		t.Fatalf("status completed: %v", err)
	}
	done, _ := q.GetDownloadJob(ctx, "j1")
	if !done.FinishedAt.Valid || !done.StartedAt.Valid {
		t.Fatalf("started/finished not set: %+v", done)
	}

	// A completed job is no longer "active" for dedup-join.
	if _, err := q.GetActiveDownloadJobByDedup(ctx, "dk1"); err != sql.ErrNoRows {
		t.Fatalf("completed job should not be active, err=%v", err)
	}
}

func TestMatchCacheUpsertPositiveAndNegative(t *testing.T) {
	st := openMigrated(t)
	ctx := context.Background()
	q := st.Q()

	// Positive match.
	if err := q.UpsertMatchCache(ctx, db.UpsertMatchCacheParams{
		Source: "spotify", ExternalID: "sp1",
		LibraryTrackID: sql.NullString{String: "t1", Valid: true},
		Method:         "isrc", Confidence: 1, Isrc: "USX1", Mbid: "", DurationMs: 210000, LibraryVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetMatchCache(ctx, db.GetMatchCacheParams{Source: "spotify", ExternalID: "sp1"})
	if err != nil {
		t.Fatal(err)
	}
	if !row.LibraryTrackID.Valid || row.LibraryTrackID.String != "t1" || row.Method != "isrc" {
		t.Fatalf("positive row: %+v", row)
	}

	// Negative match (library_track_id NULL).
	if err := q.UpsertMatchCache(ctx, db.UpsertMatchCacheParams{
		Source: "spotify", ExternalID: "sp2",
		LibraryTrackID: sql.NullString{Valid: false},
		Method:         "none", Confidence: 0, LibraryVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	neg, err := q.GetMatchCache(ctx, db.GetMatchCacheParams{Source: "spotify", ExternalID: "sp2"})
	if err != nil {
		t.Fatal(err)
	}
	if neg.LibraryTrackID.Valid {
		t.Fatalf("negative row should have NULL library_track_id: %+v", neg)
	}

	// DeleteBySource clears both.
	if err := q.DeleteMatchCacheBySource(ctx, "spotify"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetMatchCache(ctx, db.GetMatchCacheParams{Source: "spotify", ExternalID: "sp1"}); err == nil {
		t.Fatal("expected ErrNoRows after delete")
	}
}

func TestAlbumCoverageRoundTrip(t *testing.T) {
	st := openMigrated(t)
	q := st.Q()
	ctx := context.Background()
	if err := q.UpsertAlbumCoverage(ctx, db.UpsertAlbumCoverageParams{
		Source: "spotify", ExternalAlbumID: "AL", CoverageJson: `{"state":"full"}`,
		LibraryAlbumID: "L1", FetchedAt: 123,
	}); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetAlbumCoverage(ctx, db.GetAlbumCoverageParams{Source: "spotify", ExternalAlbumID: "AL"})
	if err != nil || row.CoverageJson != `{"state":"full"}` || row.LibraryAlbumID != "L1" {
		t.Fatalf("round-trip failed: %+v err=%v", row, err)
	}
}

func TestSyncedPlaylistRoundTrip(t *testing.T) {
	st := openMigrated(t)
	q := st.Q()
	ctx := context.Background()
	create := func(id, owner string) int64 {
		t.Helper()
		n, err := q.CreateSyncedPlaylist(ctx, db.CreateSyncedPlaylistParams{
			ID: id, Source: "spotify", ExternalID: "ext1", Name: "Chill", CoverUrl: "http://img",
			TracksJson: `[]`, Mode: "synced", CreatedAt: 100,
			OwnerUserID: sql.NullString{String: owner, Valid: owner != ""},
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := q.CreateRole(ctx, db.CreateRoleParams{ID: "r", Name: "R", Capabilities: `[]`}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"u1", "u2"} {
		if err := q.CreateUser(ctx, db.CreateUserParams{ID: id, Username: id, PasswordHash: "h", RoleID: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	// The same external playlist: once per owner, once without one.
	for i, c := range []struct {
		owner string
		want  int64
	}{{"u1", 1}, {"u1", 0}, {"u2", 1}, {"", 1}, {"", 0}} {
		if n := create(fmt.Sprintf("sp%d", i), c.owner); n != c.want {
			t.Fatalf("create %d for %q changed %d rows, want %d", i, c.owner, n, c.want)
		}
	}
	id, err := q.FindImportedPlaylist(ctx, db.FindImportedPlaylistParams{Source: "spotify", ExternalID: "ext1", OwnerUserID: sql.NullString{String: "u2", Valid: true}})
	if err != nil || id != "sp2" {
		t.Fatalf("find = %q, %v", id, err)
	}
	row, err := q.GetSyncedPlaylist(ctx, "sp0")
	if err != nil || row.Name != "Chill" || row.LastSyncedAt != 100 || row.SharedEveryone != 0 || row.Revision != 0 {
		t.Fatalf("row = %+v, %v", row, err)
	}
	// A save against an old revision doesn't land.
	save := func(rev int64, tracks string) int64 {
		n, err := q.SavePlaylistTracks(ctx, db.SavePlaylistTracksParams{TracksJson: tracks, LastSyncedAt: 200, ID: "sp0", Revision: rev})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if save(0, `[1]`) != 1 || save(0, `[2]`) != 0 || save(1, `[3]`) != 1 {
		t.Fatal("revision check doesn't work")
	}
}

func TestRequestRoundTrip(t *testing.T) {
	st := openMigrated(t)
	ctx := context.Background()
	q := st.Q()

	// Seed role + user (FK requirement)
	if err := q.CreateRole(ctx, db.CreateRoleParams{ID: "role-user", Name: "User", IsSystem: 1, Capabilities: `["can_request"]`}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateUser(ctx, db.CreateUserParams{ID: "u1", Username: "alice", PasswordHash: "h", RoleID: "role-user", IsOwner: 0}); err != nil {
		t.Fatal(err)
	}

	// Insert a request (status = pending)
	if err := q.CreateRequest(ctx, db.CreateRequestParams{
		ID:          "req-1",
		RequestedBy: "u1",
		Source:      "spotify",
		ExternalID:  "track-abc",
		Title:       "Test Song",
		Artist:      "Test Artist",
		Status:      "pending",
	}); err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	// GetOpenRequestByItem should find it (status IN pending/approved)
	open, err := q.GetOpenRequestByItem(ctx, db.GetOpenRequestByItemParams{
		RequestedBy: "u1",
		Source:      "spotify",
		ExternalID:  "track-abc",
	})
	if err != nil {
		t.Fatalf("GetOpenRequestByItem: %v", err)
	}
	if open.ID != "req-1" || open.Title != "Test Song" {
		t.Fatalf("unexpected open request: %+v", open)
	}

	// ListRequestsForOwner should return it
	list, err := q.ListRequestsForOwner(ctx, "u1")
	if err != nil {
		t.Fatalf("ListRequestsForOwner: %v", err)
	}
	if len(list) != 1 || list[0].ID != "req-1" {
		t.Fatalf("ListRequestsForOwner: want 1 row with req-1, got %+v", list)
	}
}

// TestGetOpenRequestByItemNewest asserts that GetOpenRequestByItem returns the
// NEWEST open request (ORDER BY created_at DESC) when multiple open rows exist
// for the same (requested_by, source, external_id).
func TestGetOpenRequestByItemNewest(t *testing.T) {
	st := openMigrated(t)
	ctx := context.Background()
	q := st.Q()

	// Seed role + user (FK requirement).
	if err := q.CreateRole(ctx, db.CreateRoleParams{ID: "role-user2", Name: "User", IsSystem: 1, Capabilities: `["can_request"]`}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateUser(ctx, db.CreateUserParams{ID: "u2", Username: "bob", PasswordHash: "h", RoleID: "role-user2", IsOwner: 0}); err != nil {
		t.Fatal(err)
	}

	// Insert an OLDER pending request (lower created_at — SQLite accepts direct insert
	// with explicit created_at so we can craft the timestamp).
	if err := q.CreateRequest(ctx, db.CreateRequestParams{
		ID: "req-old", RequestedBy: "u2", Source: "spotify", ExternalID: "dup-track",
		Title: "Old Request", Artist: "Artist", Status: "pending",
	}); err != nil {
		t.Fatalf("CreateRequest old: %v", err)
	}
	// Force the old row's created_at to a small value via raw SQL so the ordering
	// is deterministic regardless of wall-clock resolution.
	if _, err := st.DB().ExecContext(ctx, `UPDATE requests SET created_at = 1 WHERE id = 'req-old'`); err != nil {
		t.Fatalf("backdate old: %v", err)
	}

	// Insert a NEWER pending request (higher created_at).
	if err := q.CreateRequest(ctx, db.CreateRequestParams{
		ID: "req-new", RequestedBy: "u2", Source: "spotify", ExternalID: "dup-track",
		Title: "New Request", Artist: "Artist", Status: "pending",
	}); err != nil {
		t.Fatalf("CreateRequest new: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `UPDATE requests SET created_at = 9999 WHERE id = 'req-new'`); err != nil {
		t.Fatalf("set new ts: %v", err)
	}

	got, err := q.GetOpenRequestByItem(ctx, db.GetOpenRequestByItemParams{
		RequestedBy: "u2", Source: "spotify", ExternalID: "dup-track",
	})
	if err != nil {
		t.Fatalf("GetOpenRequestByItem: %v", err)
	}
	if got.ID != "req-new" {
		t.Fatalf("expected newest request (req-new), got %q (title=%q)", got.ID, got.Title)
	}
}

func TestAdapterInstanceCRUD(t *testing.T) {
	st, err := Open(t.TempDir() + "/ai.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := st.Q()

	id := uuid.NewString()
	if err := q.CreateAdapterInstance(ctx, db.CreateAdapterInstanceParams{
		ID: id, Type: "search", Name: "spotify", Enabled: 1, Priority: 0,
		ConfigJson: `{"client_id":"abc","client_secret":"shh"}`,
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := q.GetAdapterInstance(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name != "spotify" || got.Enabled != 1 {
		t.Fatalf("get mismatch: %+v", got)
	}

	if err := q.UpdateAdapterInstance(ctx, db.UpdateAdapterInstanceParams{
		Name: "spotify", Enabled: 1, Priority: 5, ConfigJson: `{"client_id":"new"}`, ID: id,
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = q.GetAdapterInstance(ctx, id)
	if got.Priority != 5 || got.ConfigJson != `{"client_id":"new"}` {
		t.Fatalf("update did not persist: %+v", got)
	}

	if err := q.SetAdapterInstanceEnabled(ctx, db.SetAdapterInstanceEnabledParams{Enabled: 0, ID: id}); err != nil {
		t.Fatalf("set-enabled: %v", err)
	}
	got, _ = q.GetAdapterInstance(ctx, id)
	if got.Enabled != 0 {
		t.Fatalf("enabled not toggled: %+v", got)
	}

	if err := q.SetAdapterInstancePriority(ctx, db.SetAdapterInstancePriorityParams{Priority: 9, ID: id}); err != nil {
		t.Fatalf("set-priority: %v", err)
	}
	got, _ = q.GetAdapterInstance(ctx, id)
	if got.Priority != 9 {
		t.Fatalf("priority not set: %+v", got)
	}

	if err := q.DeleteAdapterInstance(ctx, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := q.GetAdapterInstance(ctx, id); err == nil {
		t.Fatal("expected error getting a deleted instance")
	}
}
