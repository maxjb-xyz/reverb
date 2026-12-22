package subsonic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/registry"
)

// compile-time assertions
var (
	_ library.LibraryAdapter  = (*Adapter)(nil)
	_ library.SourceDescriber = (*Adapter)(nil)
	_ registry.Plugin         = (*Adapter)(nil)
)

// Adapter is the Subsonic/Navidrome LibraryAdapter. Configure it via Init.
type Adapter struct {
	baseURL       string
	username      string
	password      string
	httpClient    *http.Client
	client        *Client
	localMusicDir string
}

// New returns an unconfigured adapter (the registry factory).
func New() *Adapter { return &Adapter{} }

// WithHTTPClient injects an *http.Client (test seam). Call before Init.
func (a *Adapter) WithHTTPClient(h *http.Client) *Adapter {
	a.httpClient = h
	return a
}

// WithLocalMusicDir enables LocalTrackPath by pointing the adapter at the
// filesystem directory the Subsonic server's `path` fields are relative to.
// Only set this when the adapter talks to a Subsonic server that shares
// Reverb's own filesystem (the bundled/embedded Navidrome) — never for
// external/remote Subsonic servers, whose `path` values are meaningless
// on this host. Default (unset) keeps LocalTrackPath returning ("", false),
// preserving the flat-seek-rail fallback.
func (a *Adapter) WithLocalMusicDir(dir string) *Adapter {
	a.localMusicDir = dir
	return a
}

// LocalMusicDir returns the configured local music directory (empty when
// LocalTrackPath is disabled). Exported for wiring-level tests that need to
// assert the embedded-vs-external split without a live Subsonic server.
func (a *Adapter) LocalMusicDir() string { return a.localMusicDir }

func (a *Adapter) Type() string { return "library" }
func (a *Adapter) Name() string { return "subsonic" }

func (a *Adapter) ConfigSchema() registry.ConfigSchema {
	return registry.ConfigSchema{Fields: []registry.ConfigField{
		{Key: "url", Label: "Server URL", Type: "string", Required: true},
		{Key: "username", Label: "Username", Type: "string", Required: true},
		{Key: "password", Label: "Password", Type: "string", Required: true, Secret: true},
	}}
}

func cfgString(cfg map[string]any, key string) string {
	if v, ok := cfg[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func (a *Adapter) Init(cfg map[string]any) error {
	a.baseURL = cfgString(cfg, "url")
	a.username = cfgString(cfg, "username")
	a.password = cfgString(cfg, "password")
	if a.baseURL == "" || a.username == "" || a.password == "" {
		return fmt.Errorf("subsonic: url, username, and password are required")
	}
	a.client = NewClient(a.baseURL, a.username, a.password, a.httpClient)
	return nil
}

func (a *Adapter) TestConnection(ctx context.Context) error {
	if a.client == nil {
		return fmt.Errorf("subsonic: not initialized")
	}
	return a.client.Ping(ctx)
}

// --- mapping helpers (Subsonic seconds → core ms; field renames) ---

func mapTrack(c childDTO) core.Track {
	return core.Track{
		ID:          c.ID,
		Title:       c.Title,
		AlbumID:     c.AlbumID,
		Album:       c.Album,
		ArtistID:    c.ArtistID,
		Artist:      c.Artist,
		CoverArtID:  c.CoverArt,
		TrackNumber: c.Track,
		DiscNumber:  c.DiscNumber,
		DurationMs:  c.Duration * 1000,
		BitRate:     c.BitRate,
		Suffix:      c.Suffix,
		ContentType: c.ContentType,
		ISRC:        string(c.Isrc), // OpenSubsonic extension; empty on classic Subsonic
		ReplayGain:  mapReplayGain(c.ReplayGain),
	}
}

// mapReplayGain returns nil when the server sent no usable value. A peak of 0
// means "not measured", so it is dropped.
func mapReplayGain(d *replayGainDTO) *core.ReplayGain {
	if d == nil {
		return nil
	}
	rg := core.ReplayGain{TrackGain: d.TrackGain.ptr(), AlbumGain: d.AlbumGain.ptr()}
	if d.TrackPeak.v > 0 {
		rg.TrackPeak = d.TrackPeak.ptr()
	}
	if d.AlbumPeak.v > 0 {
		rg.AlbumPeak = d.AlbumPeak.ptr()
	}
	if rg.TrackPeak == nil && rg.AlbumPeak == nil && d.TrackGain.v == 0 && d.AlbumGain.v == 0 {
		return nil // nothing sent, or a server that writes zeros for "unknown"
	}
	return &rg
}

func mapAlbum(a albumDTO) core.Album {
	al := core.Album{
		ID:         a.ID,
		Name:       a.Name,
		ArtistID:   a.ArtistID,
		Artist:     a.Artist,
		CoverArtID: a.CoverArt,
		Year:       a.Year,
		SongCount:  a.SongCount,
		DurationMs: a.Duration * 1000,
	}
	for _, s := range a.Song {
		al.Tracks = append(al.Tracks, mapTrack(s))
	}
	return al
}

func mapArtist(a artistDTO) core.Artist {
	ar := core.Artist{
		ID:         a.ID,
		Name:       a.Name,
		CoverArtID: a.CoverArt,
		AlbumCount: a.AlbumCount,
	}
	for _, al := range a.Album {
		ar.Albums = append(ar.Albums, mapAlbum(al))
	}
	return ar
}

func mapPlaylist(p playlistDTO) core.Playlist {
	pl := core.Playlist{
		ID:         p.ID,
		Name:       p.Name,
		CoverArtID: p.CoverArt,
		SongCount:  p.SongCount,
		DurationMs: p.Duration * 1000,
	}
	for _, e := range p.Entry {
		pl.Tracks = append(pl.Tracks, mapTrack(e))
	}
	return pl
}

// --- LibraryAdapter methods ---

func (a *Adapter) Search(ctx context.Context, q string, types []core.EntityType) (core.SearchResults, error) {
	return a.search(ctx, url.Values{"query": {q}})
}

// SearchPage is Search with a page size and offset, applied to each kind.
func (a *Adapter) SearchPage(ctx context.Context, q string, _ []core.EntityType, limit, offset int) (core.SearchResults, error) {
	params := url.Values{"query": {q}}
	for _, kind := range []string{"song", "album", "artist"} {
		params.Set(kind+"Count", strconv.Itoa(limit))
		params.Set(kind+"Offset", strconv.Itoa(offset))
	}
	return a.search(ctx, params)
}

func (a *Adapter) search(ctx context.Context, params url.Values) (core.SearchResults, error) {
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "search3", params, &resp); err != nil {
		return core.SearchResults{}, err
	}
	res := core.SearchResults{Tracks: []core.Track{}, Albums: []core.Album{}, Artists: []core.Artist{}}
	if resp.SearchResult3 != nil {
		for _, s := range resp.SearchResult3.Song {
			res.Tracks = append(res.Tracks, mapTrack(s))
		}
		for _, al := range resp.SearchResult3.Album {
			res.Albums = append(res.Albums, mapAlbum(al))
		}
		for _, ar := range resp.SearchResult3.Artist {
			res.Artists = append(res.Artists, mapArtist(ar))
		}
	}
	return res, nil
}

func (a *Adapter) GetArtist(ctx context.Context, id string) (core.Artist, error) {
	params := url.Values{}
	params.Set("id", id)
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getArtist", params, &resp); err != nil {
		return core.Artist{}, err
	}
	if resp.Artist == nil {
		return core.Artist{}, fmt.Errorf("subsonic getArtist %q: empty response", id)
	}
	return mapArtist(resp.Artist.artistDTO), nil
}

func (a *Adapter) GetAlbum(ctx context.Context, id string) (core.Album, error) {
	params := url.Values{}
	params.Set("id", id)
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getAlbum", params, &resp); err != nil {
		return core.Album{}, err
	}
	if resp.Album == nil {
		return core.Album{}, fmt.Errorf("subsonic getAlbum %q: empty response", id)
	}
	return mapAlbum(resp.Album.albumDTO), nil
}

func (a *Adapter) GetPlaylists(ctx context.Context) ([]core.Playlist, error) {
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getPlaylists", nil, &resp); err != nil {
		return nil, err
	}
	out := []core.Playlist{}
	if resp.Playlists != nil {
		for _, p := range resp.Playlists.Playlist {
			out = append(out, mapPlaylist(p))
		}
	}
	return out, nil
}

func (a *Adapter) GetPlaylist(ctx context.Context, id string) (core.Playlist, error) {
	params := url.Values{}
	params.Set("id", id)
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getPlaylist", params, &resp); err != nil {
		return core.Playlist{}, err
	}
	if resp.Playlist == nil {
		return core.Playlist{}, fmt.Errorf("subsonic getPlaylist %q: empty response", id)
	}
	return mapPlaylist(resp.Playlist.playlistDTO), nil
}

// CreatePlaylist creates a new (empty) playlist via the Subsonic createPlaylist
// endpoint and returns the created playlist. Subsonic echoes the new playlist in
// the response; if the body omits it (older servers) we synthesize a minimal
// playlist from the requested name so callers always get a usable result.
func (a *Adapter) CreatePlaylist(ctx context.Context, name string) (core.Playlist, error) {
	params := url.Values{}
	params.Set("name", name)
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "createPlaylist", params, &resp); err != nil {
		return core.Playlist{}, err
	}
	if resp.Playlist != nil {
		return mapPlaylist(resp.Playlist.playlistDTO), nil
	}
	// Older servers return only "ok" with no playlist body; surface name with an
	// empty song count rather than failing the create.
	return core.Playlist{Name: name, SongCount: 0}, nil
}

// AddTracksToPlaylist appends the given library track IDs to a playlist via the
// Subsonic updatePlaylist endpoint (one songIdToAdd param per track).
// NOTE: this is a non-idempotent APPEND — Subsonic blindly adds every track listed,
// so callers must guard against re-adding (the download hook relies on the per-job
// LibraryTrackID == "" gate to ensure each track is added exactly once).
func (a *Adapter) AddTracksToPlaylist(ctx context.Context, playlistID string, trackIDs []string) error {
	params := url.Values{}
	params.Set("playlistId", playlistID)
	for _, id := range trackIDs {
		params.Add("songIdToAdd", id)
	}
	return a.client.GetJSON(ctx, "updatePlaylist", params, nil)
}

func (a *Adapter) Stream(ctx context.Context, trackID string, opts core.StreamOpts, rangeHeader string) (core.StreamHandle, error) {
	params := url.Values{}
	params.Set("id", trackID)
	if opts.MaxBitRate > 0 {
		params.Set("maxBitRate", strconv.Itoa(opts.MaxBitRate))
	}
	if opts.Format != "" {
		params.Set("format", opts.Format)
	}
	resp, err := a.client.RawGet(ctx, "stream", params, rangeHeader)
	if err != nil {
		// Transport error: backend unreachable — leave unwrapped so caller returns 502.
		return core.StreamHandle{}, err
	}
	// Reject non-2xx responses (e.g. 404/500 with text/plain or empty body) before
	// the content-type check below. 206 Partial Content is allowed for range requests.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return core.StreamHandle{}, fmt.Errorf("subsonic stream %q: HTTP %d: %w", trackID, resp.StatusCode, core.ErrLibraryItemNotFound)
	}
	// Navidrome returns 200 + application/json (a Subsonic "failed" body) when the
	// track ID is unknown — e.g. a stale ID after a library-backend swap. Reject it
	// so the API errors instead of proxying JSON as audio (the player would
	// otherwise report "no supported source").
	if ct := resp.Header.Get("Content-Type"); strings.Contains(ct, "json") {
		resp.Body.Close()
		return core.StreamHandle{}, fmt.Errorf("subsonic stream %q: error response (%s): %w", trackID, ct, core.ErrLibraryItemNotFound)
	}
	return core.StreamHandle{
		Body:          resp.Body,
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
		AcceptRanges:  resp.Header.Get("Accept-Ranges"),
		ContentRange:  resp.Header.Get("Content-Range"),
		StatusCode:    resp.StatusCode,
	}, nil
}

func (a *Adapter) CoverArt(ctx context.Context, id string, size int) (core.CoverArt, error) {
	params := url.Values{}
	params.Set("id", id)
	if size > 0 {
		params.Set("size", strconv.Itoa(size))
	}
	resp, err := a.client.RawGet(ctx, "getCoverArt", params, "")
	if err != nil {
		// Transport error: backend unreachable — leave unwrapped so caller returns 502.
		return core.CoverArt{}, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return core.CoverArt{}, fmt.Errorf("subsonic getCoverArt %q: HTTP %d: %w", id, resp.StatusCode, core.ErrLibraryItemNotFound)
	}
	// Navidrome returns HTTP 200 with an application/json Subsonic "failed" body
	// (not image bytes) when a file has no embedded artwork. Only stream genuine
	// image responses; otherwise error so the API doesn't proxy — or cache — a
	// JSON error as a cover image.
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "image/") {
		resp.Body.Close()
		return core.CoverArt{}, fmt.Errorf("subsonic getCoverArt %q: non-image response (%s): %w", id, ct, core.ErrLibraryItemNotFound)
	}
	return core.CoverArt{Body: resp.Body, ContentType: ct}, nil
}

func (a *Adapter) StartScan(ctx context.Context) error {
	return a.client.GetJSON(ctx, "startScan", nil, nil)
}

func (a *Adapter) ScanStatus(ctx context.Context) (core.ScanStatus, error) {
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getScanStatus", nil, &resp); err != nil {
		return core.ScanStatus{}, err
	}
	if resp.ScanStatus == nil {
		return core.ScanStatus{}, nil
	}
	return core.ScanStatus{Scanning: resp.ScanStatus.Scanning, Count: resp.ScanStatus.Count, LastScan: resp.ScanStatus.LastScan}, nil
}

// GetArtistsBrowse returns the full artist list (Subsonic getArtists), flattened
// across index buckets. Used by the /library/artists browse endpoint.
func (a *Adapter) GetArtistsBrowse(ctx context.Context) ([]core.Artist, error) {
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getArtists", nil, &resp); err != nil {
		return nil, err
	}
	out := []core.Artist{}
	if resp.Artists != nil {
		for _, idx := range resp.Artists.Index {
			for _, ar := range idx.Artist {
				out = append(out, mapArtist(ar))
			}
		}
	}
	return out, nil
}

// GetAlbumsBrowse returns albums via Subsonic getAlbumList2 (listType e.g.
// "newest", "frequent", "recent", "alphabeticalByName"). size defaults to 50.
func (a *Adapter) GetAlbumsBrowse(ctx context.Context, listType string, size int) ([]core.Album, error) {
	return a.GetAlbumsPage(ctx, library.AlbumPage{Order: listType, Limit: size})
}

// GetAlbumsPage is GetAlbumsBrowse with an offset and year range. Subsonic
// servers return at most 500 albums a page.
func (a *Adapter) GetAlbumsPage(ctx context.Context, p library.AlbumPage) ([]core.Album, error) {
	if p.Order == "" {
		p.Order = "newest"
	}
	if p.Limit <= 0 {
		p.Limit = 50
	}
	params := url.Values{}
	params.Set("type", p.Order)
	params.Set("size", strconv.Itoa(p.Limit))
	if p.Offset > 0 {
		params.Set("offset", strconv.Itoa(p.Offset))
	}
	if p.Order == "byYear" {
		params.Set("fromYear", strconv.Itoa(p.FromYear))
		params.Set("toYear", strconv.Itoa(p.ToYear))
	}
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getAlbumList2", params, &resp); err != nil {
		return nil, err
	}
	out := []core.Album{}
	if resp.AlbumList2 != nil {
		for _, al := range resp.AlbumList2.Album {
			out = append(out, mapAlbum(al))
		}
	}
	return out, nil
}

// LocalTrackPath resolves a track ID to an absolute filesystem path, for the
// waveform-peaks endpoint. It only works when the adapter has been configured
// via WithLocalMusicDir (i.e. the Subsonic server shares Reverb's filesystem —
// the bundled/embedded Navidrome); external Subsonic servers always get
// ("", false), which keeps the flat seek rail.
func (a *Adapter) LocalTrackPath(id string) (string, bool) {
	if a.localMusicDir == "" {
		return "", false
	}
	params := url.Values{}
	params.Set("id", id)
	var resp subsonicResponse
	if err := a.client.GetJSON(context.Background(), "getSong", params, &resp); err != nil {
		return "", false
	}
	if resp.Song == nil {
		return "", false
	}
	return a.localPath(resp.Song.Path)
}

// localPath turns a path reported by the server into one on this machine, if
// the file is there and inside the music dir.
func (a *Adapter) localPath(songPath string) (string, bool) {
	if a.localMusicDir == "" || songPath == "" {
		return "", false
	}
	dir := filepath.Clean(a.localMusicDir)
	// Navidrome reports paths relative to the music folder, but tolerate an
	// absolute form: strip the dir prefix so the join below cannot double it
	// (/music + /music/x.mp3 → /music/x.mp3, not /music/music/x.mp3). The
	// containment check still rejects anything outside the music dir.
	if filepath.IsAbs(songPath) {
		songPath = strings.TrimPrefix(songPath, dir)
	}
	joined := filepath.Clean(filepath.Join(dir, songPath))
	if joined != dir && !strings.HasPrefix(joined, dir+string(filepath.Separator)) {
		// Path traversal (e.g. "../evil.mp3") escaped the music dir — reject it.
		return "", false
	}
	if fi, err := os.Stat(joined); err != nil || fi.IsDir() {
		return "", false
	}
	return joined, true
}

// SourceFile implements library.SourceDescriber. A local file is versioned by
// its size and modification time. For a remote one the server's size, added
// time, length and bitrate have to do: Subsonic has no modification time.
func (a *Adapter) SourceFile(ctx context.Context, trackID string) (library.SourceFile, error) {
	params := url.Values{}
	params.Set("id", trackID)
	var resp subsonicResponse
	if err := a.client.GetJSON(ctx, "getSong", params, &resp); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.code == codeNotFound {
			return library.SourceFile{}, fmt.Errorf("%w: %w", err, core.ErrLibraryItemNotFound)
		}
		return library.SourceFile{}, err
	}
	song := resp.Song
	if song == nil {
		return library.SourceFile{}, fmt.Errorf("subsonic getSong %q: empty response: %w", trackID, core.ErrLibraryItemNotFound)
	}
	out := library.SourceFile{Suffix: song.Suffix, BitRate: song.BitRate}
	if path, ok := a.localPath(song.Path); ok {
		if fi, err := os.Stat(path); err == nil {
			out.Path = path
			out.Version = fmt.Sprintf("file\n%s\n%d\n%d", path, fi.Size(), fi.ModTime().UnixNano())
			return out, nil
		}
	}
	out.Version = fmt.Sprintf("remote\n%s\n%s\n%s\n%d\n%s\n%d\n%d", a.baseURL, trackID, song.Suffix, song.Size, song.Created, song.Duration, song.BitRate)
	return out, nil
}
