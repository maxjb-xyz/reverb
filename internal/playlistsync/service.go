package playlistsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/resolver"
)

// BindingResolver is the narrow catalog-resolution seam playlistsync.Service will
// use in Tasks 4-5 to resolve catalog IDs to backend addressing. *resolver.Service
// satisfies this interface (Go structural typing). Declared here (consumer-side)
// so the resolver package never imports playlistsync, keeping dependencies one-way.
type BindingResolver interface {
	Resolve(ctx context.Context, catalogID string) (resolver.Addressing, error)
	RefreshLinked(ctx context.Context, catalogIDs []string) error
}

// CanonicalMinter mints or resolves a stable catalog entity id. *catalog.Service
// satisfies this interface. Declared here (consumer-side) so the catalog package
// never imports playlistsync (dependency direction: playlistsync→catalog, not the reverse).
// Nil-safe: callers guard with "if s.canonicalMinter != nil".
type CanonicalMinter interface {
	CanonicalFor(ctx context.Context, id catalog.Identity) (string, error)
}

// ErrNotPlaylistURL is returned by Import when the supplied URL is not a
// recognizable Spotify playlist URL (a client error, not a fetch failure).
var ErrNotPlaylistURL = errors.New("not a spotify playlist url")

// ErrNotEditable is returned by AddTrack/RemoveTrack when the playlist is mode='synced'
// (auto-mirrored) and therefore not editable.
var ErrNotEditable = errors.New("playlist is not editable")

// ErrSpotifyNotConfigured is returned by Import, ImportOnce, and Sync when no
// Spotify PlaylistSource has been configured. Managed-playlist operations
// (CreateManaged, List, Detail, AddTrack, RemoveTrack) work without Spotify.
var ErrSpotifyNotConfigured = errors.New("spotify is not configured")

// ErrNotFound is returned when a requested playlist ID does not exist in the store.
var ErrNotFound = errors.New("playlist not found")

type PlaylistSource interface {
	ParsePlaylistID(url string) (string, bool)
	GetPlaylist(ctx context.Context, externalID string) (core.ExternalPlaylist, error)
}
type Matcher interface {
	Match(ctx context.Context, ext core.ExternalResult) (core.MatchResult, error)
}
type Downloader interface {
	Enqueue(ctx context.Context, req core.DownloadRequest) (core.DownloadJob, error)
}

// LibraryWriter is the library slice the Service needs for one-time imports:
// creating a new editable playlist and bulk-adding tracks.
// *subsonic.LibraryAdapter satisfies this interface.
type LibraryWriter interface {
	CreatePlaylist(ctx context.Context, name string) (core.Playlist, error)
	AddTracksToPlaylist(ctx context.Context, playlistID string, trackIDs []string) error
}

// LibraryReader is the library slice needed for migrating existing Navidrome
// playlists into managed playlists. *subsonic.LibraryAdapter satisfies this.
type LibraryReader interface {
	GetPlaylists(ctx context.Context) ([]core.Playlist, error)
	GetPlaylist(ctx context.Context, id string) (core.Playlist, error)
}

// SettingsStore is the key/value settings persistence used for migration guards.
// *db.Queries satisfies this via GetSetting/UpsertSetting.
type SettingsStore interface {
	GetSetting(ctx context.Context, key string) (string, error)
	UpsertSetting(ctx context.Context, key, value string) error
}

// Store keeps playlists. Song lists are saved against the revision they were
// read at: ok is false when the playlist has changed since (or is gone), and
// the caller then reads it again and redoes its change.
type Store interface {
	// Create adds a playlist for p.OwnerID. If they already have that external
	// playlist it changes nothing and returns that one's id, with created false.
	Create(ctx context.Context, p core.SyncedPlaylist, tracksJSON string, createdAt int64) (id string, created bool, err error)
	Get(ctx context.Context, id string) (row SyncedRow, err error)
	List(ctx context.Context) ([]SyncedRow, error)
	ListDue(ctx context.Context, now int64) ([]SyncedRow, error)
	SaveTracks(ctx context.Context, id string, revision int64, tracksJSON string, lastSyncedAt int64) (ok bool, err error)
	// SaveFromSource is SaveTracks plus the source's name and cover.
	SaveFromSource(ctx context.Context, id string, revision int64, name, coverURL, tracksJSON string, lastSyncedAt int64) (ok bool, err error)
	SetName(ctx context.Context, id, name string) error
	SetCover(ctx context.Context, id, coverURL string) error
	UpdateSettings(ctx context.Context, id string, enabled bool, intervalSec int, autoDownload bool) error
	Delete(ctx context.Context, id string) error
}

// SyncedRow is the store's row shape (decoupled from db.*; the wiring adapter maps db rows to this).
// TrackCount is populated by the List query (via json_array_length in SQL) so the service
// never needs to unmarshal TracksJSON just to count tracks for the list view.
type SyncedRow struct {
	ID, Source, ExternalID, Name, CoverURL, TracksJSON string
	Mode                                               string
	SyncEnabled, AutoDownload                          bool
	SyncIntervalSec                                    int
	LastSyncedAt, CreatedAt                            int64
	OwnerID                                            string // empty on playlists from before accounts
	Revision                                           int64
	TrackCount                                         int // set by List; zero means "not pre-counted, fall back to TracksJSON"
}

type Service struct {
	src             PlaylistSource
	match           Matcher
	dl              Downloader
	store           Store
	lib             LibraryWriter // optional; nil when no library is configured
	libRead         LibraryReader // optional; for migration
	settings        SettingsStore // optional; for migration flag guard
	now             func() int64
	newID           func() string
	resolve         func() BindingResolver // optional provider; Tasks 4-5 add call sites
	canonicalMinter CanonicalMinter        // optional; Task 5 mints canonical ids at persist time
	mayDownload     func(ctx context.Context, userID string) bool
	onSynced        func(ctx context.Context, playlistID string)
}

// Actor is who asks for a change. Every download a playlist causes needs
// CanDownload, whoever the playlist belongs to.
type Actor struct {
	UserID      string
	CanDownload bool
}

// storedTrack is one entry of tracks_json.
type storedTrack struct {
	core.ExternalResult
	// AddedBy is the user who added the song. It is empty when that isn't known:
	// the song came with an import, dates from before this was kept, or the user
	// was deleted.
	AddedBy string `json:"addedBy,omitempty"`
	// AddedAt is set only on songs somebody added here, never on imported ones.
	AddedAt int64 `json:"addedAt,omitempty"`
}

func (t storedTrack) key() core.TrackKey {
	return core.TrackKey{Source: t.Source, ExternalID: t.ExternalID}
}

func decodeTracks(row SyncedRow) ([]storedTrack, error) {
	var tracks []storedTrack
	if err := json.Unmarshal([]byte(row.TracksJSON), &tracks); err != nil {
		return nil, fmt.Errorf("playlist %s: unreadable songs: %w", row.ID, err)
	}
	return tracks, nil
}

func encodeTracks(tracks []storedTrack) string {
	if tracks == nil {
		tracks = []storedTrack{}
	}
	b, _ := json.Marshal(tracks)
	return string(b)
}

// maxSaveTries bounds the redo loop. Each round somebody's change gets in, so
// only this many people saving at the same instant could use it up.
const maxSaveTries = 100

// ErrBusy means others kept changing the playlist first.
var ErrBusy = errors.New("the playlist is being changed by others; try again")

// editTracks applies change to the songs of an editable playlist without losing
// anyone else's edit. change may run several times and reports whether there is
// anything to save.
func (s *Service) editTracks(ctx context.Context, id string, change func([]storedTrack) ([]storedTrack, bool)) error {
	for range maxSaveTries {
		row, err := s.store.Get(ctx, id)
		if err != nil {
			return err
		}
		if row.Mode != "once" {
			return ErrNotEditable
		}
		tracks, err := decodeTracks(row)
		if err != nil {
			return err
		}
		tracks, changed := change(tracks)
		if !changed {
			return nil
		}
		ok, err := s.store.SaveTracks(ctx, id, row.Revision, encodeTracks(tracks), s.now())
		if err != nil || ok {
			return err
		}
	}
	return ErrBusy
}

// refresh brings a playlist up to date with its source. The source decides
// which of its own songs are in and in what order. Songs that people added here
// are kept, after those, until someone removes them. A playlist that follows its
// source (mode "synced") can't be added to, so it always becomes an exact copy.
func (s *Service) refresh(ctx context.Context, id string, pl core.ExternalPlaylist) error {
	for range maxSaveTries {
		row, err := s.store.Get(ctx, id)
		if err != nil {
			return err
		}
		have, err := decodeTracks(row)
		if err != nil {
			return err
		}
		ok, err := s.store.SaveFromSource(ctx, id, row.Revision, pl.Name, pl.CoverURL, encodeTracks(mergeSource(have, pl.Tracks)), s.now())
		if err != nil || ok {
			return err
		}
	}
	return ErrBusy
}

func mergeSource(have []storedTrack, source []core.ExternalResult) []storedTrack {
	added := map[core.TrackKey]storedTrack{}
	for _, t := range have {
		if t.AddedAt > 0 {
			added[t.key()] = t
		}
	}
	out := make([]storedTrack, 0, len(source)+len(added))
	for _, tr := range source {
		t := storedTrack{ExternalResult: tr}
		// Still theirs if the source has it too, so it stays if the source drops it.
		if mine, ok := added[t.key()]; ok {
			t.AddedBy, t.AddedAt = mine.AddedBy, mine.AddedAt
			delete(added, t.key())
		}
		out = append(out, t)
	}
	for _, t := range have {
		if _, ok := added[t.key()]; ok {
			out = append(out, t)
		}
	}
	return out
}

// importFrom adds pl to the actor's playlists, or refreshes it when they
// already have it. Someone else having it makes no difference.
func (s *Service) importFrom(ctx context.Context, actor Actor, pl core.ExternalPlaylist, mode string) (string, error) {
	// An import is a sync: the store stamps last_synced_at with the same time.
	id, created, err := s.store.Create(ctx, core.SyncedPlaylist{
		ID: s.newID(), Source: pl.Source, ExternalID: pl.ExternalID, Name: pl.Name, CoverURL: pl.CoverURL, Mode: mode,
		PlaylistSharing: core.PlaylistSharing{OwnerID: actor.UserID},
	}, encodeTracks(mergeSource(nil, pl.Tracks)), s.now())
	if err != nil || created {
		return id, err
	}
	return id, s.refresh(ctx, id, pl)
}

// NewService constructs a playlist-sync Service. resolve is an optional provider
// func() BindingResolver — nil or returning nil means "no resolver available yet"
// (no panic). Tasks 4-5 add the actual Resolve/RefreshLinked call sites; this Task
// (1) only stores the dep for the wiring seam to be reachable.
func NewService(src PlaylistSource, m Matcher, dl Downloader, store Store, lib LibraryWriter, now func() int64, newID func() string, resolve func() BindingResolver) *Service {
	return &Service{src: src, match: m, dl: dl, store: store, lib: lib, now: now, newID: newID, resolve: resolve}
}

// WithLibraryReader attaches a LibraryReader so MigrateLibraryPlaylists can read
// existing Navidrome playlists. Returns the receiver for chaining.
func (s *Service) WithLibraryReader(r LibraryReader) *Service {
	s.libRead = r
	return s
}

// WithSettingsStore attaches a SettingsStore so MigrateLibraryPlaylists can
// read/write the migration flag. Returns the receiver for chaining.
func (s *Service) WithSettingsStore(ss SettingsStore) *Service {
	s.settings = ss
	return s
}

// WithCanonicalMinter injects the catalog minter so AddTrack mints a stable
// catalog entity id for library-source tracks at persist time (Task 5).
// Nil-safe: if never called (or called with nil), minting is silently skipped.
func (s *Service) WithCanonicalMinter(m CanonicalMinter) *Service {
	s.canonicalMinter = m
	return s
}

// WithDownloadCheck sets how a scheduled sync finds out whether a playlist's
// owner may still download. Without it, scheduled syncs download nothing.
func (s *Service) WithDownloadCheck(may func(ctx context.Context, userID string) bool) *Service {
	s.mayDownload = may
	return s
}

// WithSyncedHook sets what to call after a scheduled sync has updated a
// playlist. Nobody is waiting for the answer to one of those.
func (s *Service) WithSyncedHook(fn func(ctx context.Context, playlistID string)) *Service {
	s.onSynced = fn
	return s
}

// Import adds a playlist that follows its source. Missing songs are downloaded
// only if asked for and the actor may.
func (s *Service) Import(ctx context.Context, actor Actor, rawURL string, downloadMissing bool) (core.SyncedPlaylistDetail, error) {
	if s.src == nil {
		return core.SyncedPlaylistDetail{}, ErrSpotifyNotConfigured
	}
	extID, ok := s.src.ParsePlaylistID(rawURL)
	if !ok {
		return core.SyncedPlaylistDetail{}, ErrNotPlaylistURL
	}
	pl, err := s.src.GetPlaylist(ctx, extID)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	id, err := s.importFrom(ctx, actor, pl, "synced")
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	det, err := s.Detail(ctx, id)
	if err != nil {
		return det, err
	}
	if downloadMissing {
		s.enqueueMissing(ctx, actor, det)
	}
	return det, nil
}

// Preview fetches a public Spotify playlist without creating a local playlist.
// It powers the inspect-before-import flow in the web client.
func (s *Service) Preview(ctx context.Context, externalID string) (core.ExternalPlaylist, error) {
	if s.src == nil {
		return core.ExternalPlaylist{}, ErrSpotifyNotConfigured
	}
	return s.src.GetPlaylist(ctx, externalID)
}

func (s *Service) Detail(ctx context.Context, id string) (core.SyncedPlaylistDetail, error) {
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	tracks, err := decodeTracks(row)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	det := core.SyncedPlaylistDetail{SyncedPlaylist: rowToSummary(row, len(tracks))}
	det.TotalCount = len(tracks)
	det.Tracks = []core.AlbumDetailTrack{} // never emit null; always an array
	for i, st := range tracks {
		tr := st.ExternalResult
		dt := core.AlbumDetailTrack{Title: tr.Title, Artist: tr.Artist, Album: tr.Album, TrackNumber: i + 1, DurationMs: tr.DurationMs, CoverURL: tr.CoverURL,
			ArtistExternalID: tr.ArtistExternalID, AlbumExternalID: tr.AlbumExternalID, AddedAt: st.AddedAt}
		if st.AddedBy != "" {
			dt.AddedBy = &core.PersonRef{ID: st.AddedBy}
		}
		if tr.Source == "library" {
			// Task 5: if this track has a stable CanonicalID AND a resolver is available,
			// resolve via the binding cache (fast, cache-first, swap-safe) instead of the
			// fuzzy matcher. The binding cache is updated by the resolver on each miss so
			// a backend swap is reflected on the next Detail call (resolve-at-read).
			// Fall back to the matcher when: (a) no CanonicalID (legacy row), (b) resolver
			// provider is nil, (c) provider returns nil (not ready), or (d) resolver
			// returns !Found (catalog entity not yet bound to any backend).
			if tr.CanonicalID != "" && s.resolve != nil {
				if r := s.resolve(); r != nil {
					addr, rErr := r.Resolve(ctx, tr.CanonicalID)
					if rErr != nil {
						return core.SyncedPlaylistDetail{}, rErr
					}
					if addr.Found && addr.BackendID != "" {
						det.OwnedCount++
						dt.State = core.CoverageFull
						dt.LibraryTrack = &core.Track{
							ID:         addr.BackendID,
							Title:      tr.Title,
							Artist:     tr.Artist,
							Album:      tr.Album,
							DurationMs: tr.DurationMs,
							CoverArtID: addr.CoverArtID,
						}
						dt.Key = &core.TrackKey{Source: tr.Source, ExternalID: tr.ExternalID}
						det.Tracks = append(det.Tracks, dt)
						continue
					}
					// Resolver returned !Found — fall through to matcher below.
				}
			}
			// Matcher fallback: legacy track (no CanonicalID) OR resolver unavailable/not-found.
			// Re-resolve by durable metadata at read time so cover/playback survive a
			// backend swap. The stored ExternalID was the old backend's volatile id; the
			// matcher re-locates the track by title/artist/album/isrc against the LIVE
			// backend and returns fresh ids. We set Type = EntityTrack to pass the
			// matcher's type guard (entries written before P1 may omit it).
			probe := tr
			probe.Type = core.EntityTrack
			res, mErr := s.match.Match(ctx, probe)
			if mErr != nil {
				return core.SyncedPlaylistDetail{}, mErr
			}
			if res.Status == core.MatchInLibrary && res.LibraryTrackID != "" {
				det.OwnedCount++
				dt.State = core.CoverageFull
				dt.LibraryTrack = &core.Track{ID: res.LibraryTrackID, Title: tr.Title, Artist: tr.Artist, Album: tr.Album, DurationMs: tr.DurationMs, ArtistID: res.ArtistID, AlbumID: res.AlbumID, CoverArtID: res.CoverArtID}
				dt.Key = &core.TrackKey{Source: tr.Source, ExternalID: tr.ExternalID}
			} else {
				// Track is genuinely gone (backend swap): degrade safely — do NOT emit
				// the frozen dead id as a playable target.
				dt.State = core.CoverageNone
				ref := core.ExternalTrackRef{Source: tr.Source, ExternalID: tr.ExternalID, Title: tr.Title, Artist: tr.Artist, Album: tr.Album, ISRC: tr.ISRC, DurationMs: tr.DurationMs}
				dt.ExternalRef = &ref
				dt.Key = &core.TrackKey{Source: tr.Source, ExternalID: tr.ExternalID}
			}
		} else {
			res, mErr := s.match.Match(ctx, tr)
			if mErr != nil {
				return core.SyncedPlaylistDetail{}, mErr
			}
			if res.Status == core.MatchInLibrary && res.LibraryTrackID != "" {
				det.OwnedCount++
				dt.State = core.CoverageFull
				dt.LibraryTrack = &core.Track{ID: res.LibraryTrackID, Title: tr.Title, Artist: tr.Artist, Album: tr.Album, DurationMs: tr.DurationMs, ArtistID: res.ArtistID, AlbumID: res.AlbumID, CoverArtID: res.CoverArtID}
				dt.Key = &core.TrackKey{Source: tr.Source, ExternalID: tr.ExternalID}
			} else {
				dt.State = core.CoverageNone
				ref := core.ExternalTrackRef{Source: tr.Source, ExternalID: tr.ExternalID, Title: tr.Title, Artist: tr.Artist, Album: tr.Album, ISRC: tr.ISRC, DurationMs: tr.DurationMs}
				dt.ExternalRef = &ref
				dt.Key = &core.TrackKey{Source: tr.Source, ExternalID: tr.ExternalID}
			}
		}
		det.Tracks = append(det.Tracks, dt)
	}
	return det, nil
}

// Sync fetches the playlist's source and brings it up to date; see refresh for
// what happens to songs added here. Auto-download follows only if the actor may
// download.
func (s *Service) Sync(ctx context.Context, actor Actor, id string) (core.SyncedPlaylistDetail, error) {
	if s.src == nil {
		return core.SyncedPlaylistDetail{}, ErrSpotifyNotConfigured
	}
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	pl, err := s.src.GetPlaylist(ctx, row.ExternalID)
	if err != nil {
		// Keep the last-known tracklist; surface the error.
		return core.SyncedPlaylistDetail{}, fmt.Errorf("sync %s: %w", id, err)
	}
	if err := s.refresh(ctx, id, pl); err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	det, err := s.Detail(ctx, id)
	if err != nil {
		return det, err
	}
	if row.AutoDownload {
		s.enqueueMissing(ctx, actor, det)
	}
	return det, nil
}

// syncDue is Sync on a schedule, on behalf of the playlist's owner. A playlist
// without an owner dates from before accounts, when only the admin existed.
func (s *Service) syncDue(ctx context.Context, row SyncedRow) error {
	may := row.OwnerID == "" || (s.mayDownload != nil && s.mayDownload(ctx, row.OwnerID))
	if _, err := s.Sync(ctx, Actor{UserID: row.OwnerID, CanDownload: may}, row.ID); err != nil {
		return err
	}
	if s.onSynced != nil {
		s.onSynced(ctx, row.ID)
	}
	return nil
}

// enqueue downloads one song for the actor, if they may.
func (s *Service) enqueue(ctx context.Context, actor Actor, t core.ExternalTrackRef) (core.DownloadJob, bool) {
	if !actor.CanDownload {
		return core.DownloadJob{}, false
	}
	j, err := s.dl.Enqueue(ctx, core.DownloadRequest{
		Source: t.Source, ExternalID: t.ExternalID, Artist: t.Artist,
		Title: t.Title, Album: t.Album, ISRC: t.ISRC, DurationMs: t.DurationMs,
		InitiatedBy: actor.UserID,
	})
	return j, err == nil
}

// enqueueMissing downloads the songs of det that the library doesn't have.
func (s *Service) enqueueMissing(ctx context.Context, actor Actor, det core.SyncedPlaylistDetail) []core.DownloadJob {
	jobs := []core.DownloadJob{}
	for _, t := range det.Tracks {
		if t.State == core.CoverageNone && t.ExternalRef != nil {
			if j, ok := s.enqueue(ctx, actor, *t.ExternalRef); ok {
				jobs = append(jobs, j)
			}
		}
	}
	return jobs
}

func refOf(tr core.ExternalResult) core.ExternalTrackRef {
	return core.ExternalTrackRef{Source: tr.Source, ExternalID: tr.ExternalID, Title: tr.Title, Artist: tr.Artist, Album: tr.Album, ISRC: tr.ISRC, DurationMs: tr.DurationMs}
}

// ImportOnce imports a Spotify playlist as a one-time editable managed snapshot.
// Unlike Import (which creates a synced mirror), this creates a mode='once' row:
// not auto-synced, but editable (tracks can be added/removed via AddTrack/RemoveTrack).
// All missing tracks are enqueued for download immediately if the actor may
// download. Importing it again refreshes it and keeps songs added here.
//
// Returns ErrNotPlaylistURL when url is not a recognizable Spotify playlist URL.
func (s *Service) ImportOnce(ctx context.Context, actor Actor, url string) (core.SyncedPlaylistDetail, error) {
	if s.src == nil {
		return core.SyncedPlaylistDetail{}, ErrSpotifyNotConfigured
	}
	extID, ok := s.src.ParsePlaylistID(url)
	if !ok {
		return core.SyncedPlaylistDetail{}, ErrNotPlaylistURL
	}
	pl, err := s.src.GetPlaylist(ctx, extID)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	id, err := s.importFrom(ctx, actor, pl, "once")
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	for _, tr := range pl.Tracks {
		if res, _ := s.match.Match(ctx, tr); res.Status != core.MatchInLibrary {
			s.enqueue(ctx, actor, refOf(tr))
		}
	}
	return s.Detail(ctx, id)
}

// CreateManaged creates a blank, locally-managed playlist (source="local",
// mode="once", empty tracks). It does NOT touch Navidrome/Subsonic.
func (s *Service) CreateManaged(ctx context.Context, actor Actor, name string) (core.SyncedPlaylistDetail, error) {
	id, err := s.createLocal(ctx, actor, name, nil)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	return s.Detail(ctx, id)
}

// Copy gives the actor their own editable playlist with the songs another one
// has now. The two don't affect each other afterwards. Nothing is downloaded.
func (s *Service) Copy(ctx context.Context, actor Actor, id string) (core.SyncedPlaylistDetail, error) {
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	tracks, err := decodeTracks(row)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	for i := range tracks {
		tracks[i].AddedBy, tracks[i].AddedAt = "", 0
	}
	newID, err := s.createLocal(ctx, actor, row.Name, tracks)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	// An uploaded cover belongs to the playlist it was uploaded to.
	if strings.HasPrefix(row.CoverURL, "https://") {
		if err := s.store.SetCover(ctx, newID, row.CoverURL); err != nil {
			return core.SyncedPlaylistDetail{}, err
		}
	}
	return s.Detail(ctx, newID)
}

func (s *Service) createLocal(ctx context.Context, actor Actor, name string, tracks []storedTrack) (string, error) {
	id := s.newID()
	id, _, err := s.store.Create(ctx, core.SyncedPlaylist{
		ID:              id,
		Source:          "local",
		ExternalID:      id, // unique, so this never counts as an import they already have
		Name:            name,
		Mode:            "once",
		PlaylistSharing: core.PlaylistSharing{OwnerID: actor.UserID},
	}, encodeTracks(tracks), s.now())
	return id, err
}

const migrationKey = "navidrome_playlists_migrated"

// MigrateLibraryPlaylists copies every Navidrome/Subsonic playlist into the
// synced_playlists table as source="local", mode="once" managed playlists.
// Guarded by a settings flag so it runs ONCE; subsequent calls are no-ops.
// Requires WithLibraryReader and WithSettingsStore to have been called;
// silently returns (no-op) when either is nil.
func (s *Service) MigrateLibraryPlaylists(ctx context.Context) error {
	if s.libRead == nil || s.settings == nil {
		return nil
	}
	// Check flag.
	val, _ := s.settings.GetSetting(ctx, migrationKey)
	if val == "true" {
		return nil
	}
	playlists, err := s.libRead.GetPlaylists(ctx)
	if err != nil {
		return fmt.Errorf("migrate library playlists: list: %w", err)
	}
	migrated := 0
	for _, pl := range playlists {
		full, err := s.libRead.GetPlaylist(ctx, pl.ID)
		if err != nil {
			log.Printf("migrate library playlists: GetPlaylist(%q): %v — skipping", pl.ID, err)
			continue
		}
		tracks := make([]core.ExternalResult, 0, len(full.Tracks))
		for _, tr := range full.Tracks {
			tracks = append(tracks, core.ExternalResult{
				Source:     "library",
				ExternalID: tr.ID,
				Title:      tr.Title,
				Artist:     tr.Artist,
				Album:      tr.Album,
				ISRC:       tr.ISRC,
				DurationMs: tr.DurationMs,
				CoverArtID: tr.CoverArtID,
				Type:       core.EntityTrack,
			})
		}
		if _, err := s.createLocal(ctx, Actor{}, full.Name, mergeSource(nil, tracks)); err != nil {
			log.Printf("migrate library playlists: create %q: %v — skipping", full.Name, err)
			continue
		}
		migrated++
	}
	// Set flag regardless of partial errors so a subsequent restart doesn't re-run.
	if sErr := s.settings.UpsertSetting(ctx, migrationKey, "true"); sErr != nil {
		log.Printf("migrate library playlists: set flag: %v", sErr)
	}
	log.Printf("migrate library playlists: migrated %d library playlist(s)", migrated)
	return nil
}

func (s *Service) List(ctx context.Context) ([]core.SyncedPlaylist, error) {
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []core.SyncedPlaylist{}
	for _, r := range rows {
		count := r.TrackCount
		if count == 0 && r.TracksJSON != "" {
			// Fallback: row came without a pre-counted TrackCount (e.g. from the
			// in-memory test store), so derive it the old way. The real store adapter
			// always populates TrackCount via json_array_length in SQL.
			var tracks []core.ExternalResult
			_ = json.Unmarshal([]byte(r.TracksJSON), &tracks)
			count = len(tracks)
		}
		out = append(out, rowToSummary(r, count))
	}
	return out, nil
}

func (s *Service) UpdateSettings(ctx context.Context, id string, enabled bool, intervalSec int, autoDownload bool) error {
	return s.store.UpdateSettings(ctx, id, enabled, intervalSec, autoDownload)
}
func (s *Service) Delete(ctx context.Context, id string) error { return s.store.Delete(ctx, id) }

// DownloadMissing enqueues the missing tracks for a synced playlist; returns
// jobs. There are none if the actor may not download.
func (s *Service) DownloadMissing(ctx context.Context, actor Actor, id string) ([]core.DownloadJob, error) {
	det, err := s.Detail(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.enqueueMissing(ctx, actor, det), nil
}

// AddTrack appends an entry to a mode='once' managed playlist's tracklist.
// Returns ErrNotEditable if the playlist is mode='synced'.
// Deduplicates by source+externalId (no-op if already present).
// Enqueues a download if the entry is not already a library track or matched,
// and the actor may download.
func (s *Service) AddTrack(ctx context.Context, actor Actor, id string, entry core.ExternalResult) (core.SyncedPlaylistDetail, error) {
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	if row.Mode != "once" {
		return core.SyncedPlaylistDetail{}, ErrNotEditable
	}
	// Task 5: for library-source tracks, mint a stable catalog entity id at persist
	// time so Detail() can resolve via the binding cache instead of re-running the
	// fuzzy matcher. Scoped to library tracks only (external/unmatched tracks are
	// browsed results, not durable references). Nil-minter-safe: silently skipped.
	if entry.Source == "library" && s.canonicalMinter != nil {
		cid, mErr := s.canonicalMinter.CanonicalFor(ctx, catalog.Identity{
			Kind:       "track",
			Title:      entry.Title,
			Artist:     entry.Artist,
			Album:      entry.Album,
			DurationMs: entry.DurationMs,
			ISRC:       entry.ISRC,
			// Source and ExternalID are left blank: this is a pure-library entity,
			// not anchored to any external catalogue (Spotify/MusicBrainz) — same
			// convention as plays (see play.Service).
		})
		if mErr != nil {
			log.Printf("playlistsync: mint canonical id for track %q failed: %v", entry.ExternalID, mErr)
		} else if cid != "" {
			entry.CanonicalID = cid
		}
	}
	add := storedTrack{ExternalResult: entry, AddedBy: actor.UserID, AddedAt: s.now()}
	added := false
	if err := s.editTracks(ctx, id, func(tracks []storedTrack) ([]storedTrack, bool) {
		added = false
		// Dedupe by source+externalId.
		for _, t := range tracks {
			if t.key() == add.key() {
				return nil, false
			}
		}
		added = true
		return append(tracks, add), true
	}); err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	// Enqueue download if missing (not a library entry and not matched).
	if added && entry.Source != "library" {
		if res, _ := s.match.Match(ctx, entry); res.Status != core.MatchInLibrary {
			s.enqueue(ctx, actor, refOf(entry))
		}
	}
	return s.Detail(ctx, id)
}

// RemoveTrack removes an entry from a mode='once' managed playlist's tracklist.
// Returns ErrNotEditable if the playlist is mode='synced'.
func (s *Service) RemoveTrack(ctx context.Context, id, source, externalID string) (core.SyncedPlaylistDetail, error) {
	gone := core.TrackKey{Source: source, ExternalID: externalID}
	if err := s.editTracks(ctx, id, func(tracks []storedTrack) ([]storedTrack, bool) {
		kept := make([]storedTrack, 0, len(tracks))
		for _, t := range tracks {
			if t.key() != gone {
				kept = append(kept, t)
			}
		}
		return kept, len(kept) != len(tracks)
	}); err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	return s.Detail(ctx, id)
}

// SetCover updates the cover_url for a mode='once' playlist.
// Returns ErrNotEditable when the playlist is mode='synced'.
func (s *Service) SetCover(ctx context.Context, id, coverURL string) (core.SyncedPlaylistDetail, error) {
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	if row.Mode != "once" {
		return core.SyncedPlaylistDetail{}, ErrNotEditable
	}
	if err := s.store.SetCover(ctx, id, coverURL); err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	return s.Detail(ctx, id)
}

// Rename updates the name of a managed playlist.
// Returns ErrNotFound when the playlist does not exist.
// Returns a validation error when name is empty after trimming.
func (s *Service) Rename(ctx context.Context, id, name string) (core.SyncedPlaylistDetail, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return core.SyncedPlaylistDetail{}, errors.New("name cannot be empty")
	}
	if err := s.store.SetName(ctx, id, name); err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	return s.Detail(ctx, id)
}

// ReorderTracks reorders a mode='once' playlist's tracklist to match order.
// Entries in order that don't exist in the tracklist are ignored.
// Entries in the tracklist not found in order are appended at the end in their original relative order,
// so a song someone else added in the meantime is never lost.
// Returns ErrNotEditable when the playlist is mode='synced'.
func (s *Service) ReorderTracks(ctx context.Context, id string, order []core.TrackKey) (core.SyncedPlaylistDetail, error) {
	if err := s.editTracks(ctx, id, func(tracks []storedTrack) ([]storedTrack, bool) {
		// Place each asked-for entry once, even if a song is in the list twice.
		waiting := make(map[core.TrackKey][]int, len(tracks))
		for i, t := range tracks {
			waiting[t.key()] = append(waiting[t.key()], i)
		}
		placed := make([]bool, len(tracks))
		out := make([]storedTrack, 0, len(tracks))
		for _, k := range order {
			if at := waiting[k]; len(at) > 0 {
				out = append(out, tracks[at[0]])
				placed[at[0]] = true
				waiting[k] = at[1:]
			}
		}
		for i, t := range tracks {
			if !placed[i] {
				out = append(out, t)
			}
		}
		return out, true
	}); err != nil {
		return core.SyncedPlaylistDetail{}, err
	}
	return s.Detail(ctx, id)
}

func rowToSummary(r SyncedRow, trackCount int) core.SyncedPlaylist {
	return core.SyncedPlaylist{
		ID: r.ID, Source: r.Source, ExternalID: r.ExternalID, Name: r.Name, CoverURL: r.CoverURL,
		Mode:        r.Mode,
		SyncEnabled: r.SyncEnabled, SyncIntervalSec: r.SyncIntervalSec, AutoDownload: r.AutoDownload,
		LastSyncedAt: r.LastSyncedAt, TrackCount: trackCount,
	}
}
