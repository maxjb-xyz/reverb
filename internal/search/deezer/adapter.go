// Package deezer implements the SearchSource contract against Deezer's public
// API. It is keyless — the only search source that works with zero config —
// so a fresh install gets "Search Everywhere" without a Spotify dev account.
package deezer

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/search"
)

var (
	_ search.SearchSource        = (*Adapter)(nil)
	_ search.TrackProvider       = (*Adapter)(nil)
	_ search.ArtistProvider      = (*Adapter)(nil)
	_ search.DiscographyProvider = (*Adapter)(nil)
	_ registry.Plugin            = (*Adapter)(nil)
)

const defaultAPIURL = "https://api.deezer.com"

// Adapter is the Deezer SearchSource. Configure it via Init (no fields needed).
type Adapter struct {
	apiURL     string
	httpClient *http.Client
	client     *Client
}

// New returns an unconfigured adapter (the registry factory) using the production URL.
func New() *Adapter {
	return &Adapter{apiURL: defaultAPIURL}
}

// WithHTTPClient injects an *http.Client (test seam). Call before Init.
func (a *Adapter) WithHTTPClient(h *http.Client) *Adapter {
	a.httpClient = h
	return a
}

// WithBaseURL overrides the API host (test seam). Call before Init.
func (a *Adapter) WithBaseURL(apiURL string) *Adapter {
	a.apiURL = apiURL
	return a
}

func (a *Adapter) Type() string { return "search" }
func (a *Adapter) Name() string { return "deezer" }

// ConfigSchema is empty: Deezer's public API needs no credentials.
func (a *Adapter) ConfigSchema() registry.ConfigSchema {
	return registry.ConfigSchema{Fields: []registry.ConfigField{}}
}

func (a *Adapter) Init(cfg map[string]any) error {
	a.client = NewClient(a.apiURL, a.httpClient)
	return nil
}

// TestConnection verifies reachability with a one-result search.
func (a *Adapter) TestConnection(ctx context.Context) error {
	if a.client == nil {
		return fmt.Errorf("deezer: not initialized")
	}
	params := url.Values{}
	params.Set("q", "test")
	params.Set("limit", "1")
	var resp searchTracksResponse
	return a.client.get(ctx, "/search/track", params, &resp)
}

// --- mapping helpers ---

func id64(v int64) string { return strconv.FormatInt(v, 10) }

func yearFromReleaseDate(s string) int {
	if len(s) >= 4 {
		if y, err := strconv.Atoi(s[:4]); err == nil {
			return y
		}
	}
	return 0
}

// mapTrack converts a Deezer track. ISRC is absent from Deezer search/album
// payloads, so it stays empty — library matching falls back to metadata.
func mapTrack(t trackDTO) core.ExternalResult {
	cover := t.Album.CoverBig
	if cover == "" {
		cover = t.Album.CoverMedium
	}
	return core.ExternalResult{
		Source:           "deezer",
		ExternalID:       id64(t.ID),
		Title:            t.Title,
		Artist:           t.Artist.Name,
		Album:            t.Album.Title,
		DurationMs:       t.Duration * 1000,
		CoverURL:         cover,
		Type:             core.EntityTrack,
		ArtistExternalID: id64(t.Artist.ID),
		AlbumExternalID:  id64(t.Album.ID),
	}
}

// --- SearchSource methods ---

func (a *Adapter) Search(ctx context.Context, q string, t core.EntityType) ([]core.ExternalResult, error) {
	params := url.Values{}
	params.Set("q", q)
	params.Set("limit", "20")

	out := []core.ExternalResult{}
	switch t {
	case core.EntityAlbum:
		var resp searchAlbumsResponse
		if err := a.client.get(ctx, "/search/album", params, &resp); err != nil {
			return nil, err
		}
		for _, al := range resp.Data {
			out = append(out, core.ExternalResult{
				Source: "deezer", ExternalID: id64(al.ID), Title: al.Title,
				Artist: al.Artist.Name, CoverURL: al.CoverMedium,
				Type: core.EntityAlbum,
			})
		}
	case core.EntityArtist:
		var resp searchArtistsResponse
		if err := a.client.get(ctx, "/search/artist", params, &resp); err != nil {
			return nil, err
		}
		for _, ar := range resp.Data {
			out = append(out, core.ExternalResult{
				Source: "deezer", ExternalID: id64(ar.ID), Title: ar.Name,
				Artist: ar.Name, CoverURL: ar.PictureMedium,
				Type: core.EntityArtist,
			})
		}
	case core.EntityPlaylist:
		// Playlist import is currently a Spotify-only feature. Do not fall through
		// to track search, which would mislabel Deezer tracks as playlists.
		return out, nil
	default:
		var resp searchTracksResponse
		if err := a.client.get(ctx, "/search/track", params, &resp); err != nil {
			return nil, err
		}
		for _, tr := range resp.Data {
			out = append(out, mapTrack(tr))
		}
	}
	return out, nil
}

// GetTrack fetches a durable Deezer track reference without fuzzy searching.
func (a *Adapter) GetTrack(ctx context.Context, externalID string) (core.ExternalResult, error) {
	var track trackDTO
	if err := a.client.get(ctx, "/track/"+url.PathEscape(externalID), url.Values{}, &track); err != nil {
		return core.ExternalResult{}, err
	}
	return mapTrack(track), nil
}

// GetArtist fetches a Deezer artist profile for source-qualified artist pages.
func (a *Adapter) GetArtist(ctx context.Context, externalID string) (core.ExternalArtist, error) {
	var artist artistDTO
	if err := a.client.get(ctx, "/artist/"+url.PathEscape(externalID), url.Values{}, &artist); err != nil {
		return core.ExternalArtist{}, err
	}
	cover := artist.PictureBig
	if cover == "" {
		cover = artist.PictureMedium
	}
	return core.ExternalArtist{Source: "deezer", ExternalID: id64(artist.ID), Name: artist.Name, CoverURL: cover}, nil
}

// SimilarArtists returns Deezer's related artists (GET /artist/{id}/related).
func (a *Adapter) SimilarArtists(ctx context.Context, externalID string, limit int) ([]core.ExternalArtist, error) {
	if limit <= 0 {
		limit = 20
	}
	params := url.Values{}
	params.Set("limit", strconv.Itoa(limit))
	var response struct {
		Data []artistSearchDTO `json:"data"`
	}
	if err := a.client.get(ctx, "/artist/"+url.PathEscape(externalID)+"/related", params, &response); err != nil {
		return nil, err
	}
	out := make([]core.ExternalArtist, 0, len(response.Data))
	for _, ar := range response.Data {
		out = append(out, core.ExternalArtist{Source: "deezer", ExternalID: id64(ar.ID), Name: ar.Name, CoverURL: ar.PictureMedium})
	}
	return out, nil
}

// ArtistTopTracks returns an artist's most popular tracks (GET /artist/{id}/top).
func (a *Adapter) ArtistTopTracks(ctx context.Context, externalID string, limit int) ([]core.ExternalResult, error) {
	if limit <= 0 {
		limit = 10
	}
	params := url.Values{}
	params.Set("limit", strconv.Itoa(limit))
	var response struct {
		Data []trackDTO `json:"data"`
	}
	if err := a.client.get(ctx, "/artist/"+url.PathEscape(externalID)+"/top", params, &response); err != nil {
		return nil, err
	}
	out := make([]core.ExternalResult, 0, len(response.Data))
	for _, t := range response.Data {
		out = append(out, mapTrack(t))
	}
	return out, nil
}

// maxDiscographyPages caps an artist's releases at 300 (6 pages of 50), to keep
// artist pages bounded. Deezer doesn't promise newest first, so a shorter list
// could miss new releases.
const maxDiscographyPages = 6

// kindOf maps Deezer's record type to "album" or "single" (EPs count as
// singles, as on Spotify). Empty when Deezer doesn't say.
func kindOf(recordType string) string {
	switch recordType {
	case "":
		return ""
	case "single", "ep":
		return "single"
	default:
		return "album"
	}
}

// GetArtistDiscography returns the albums, singles and EPs Deezer lists for an
// artist, without their tracks.
func (a *Adapter) GetArtistDiscography(ctx context.Context, externalID string) ([]core.ExternalAlbum, error) {
	albums := []core.ExternalAlbum{}
	params := url.Values{}
	params.Set("limit", "50")
	index := 0
	for page := 0; page < maxDiscographyPages; page++ {
		params.Set("index", strconv.Itoa(index))
		var response artistAlbumsResponse
		if err := a.client.get(ctx, "/artist/"+url.PathEscape(externalID)+"/albums", params, &response); err != nil {
			return nil, err
		}
		for _, album := range response.Data {
			albums = append(albums, core.ExternalAlbum{
				Source: "deezer", ExternalID: id64(album.ID), Name: album.Title,
				Artist: album.Artist.Name, CoverURL: album.CoverMedium,
				Year:        yearFromReleaseDate(album.ReleaseDate),
				ReleaseDate: core.CleanReleaseDate(album.ReleaseDate),
				Kind:        kindOf(album.RecordType),
				Tracks:      []core.ExternalResult{},
			})
		}
		if response.Next == "" || len(response.Data) == 0 {
			break
		}
		index += len(response.Data)
	}
	return albums, nil
}

func (a *Adapter) GetAlbum(ctx context.Context, externalID string) (core.ExternalAlbum, error) {
	var full fullAlbumDTO
	if err := a.client.get(ctx, "/album/"+url.PathEscape(externalID), url.Values{}, &full); err != nil {
		return core.ExternalAlbum{}, err
	}
	al := core.ExternalAlbum{
		Source:      "deezer",
		ExternalID:  id64(full.ID),
		Name:        full.Title,
		Artist:      full.Artist.Name,
		CoverURL:    full.CoverBig,
		Year:        yearFromReleaseDate(full.ReleaseDate),
		ReleaseDate: core.CleanReleaseDate(full.ReleaseDate),
		Kind:        kindOf(full.RecordType),
		TotalTracks: full.NbTracks,
		Tracks:      []core.ExternalResult{},
	}
	for _, tr := range full.Tracks.Data {
		mt := mapTrack(tr)
		// album-tracks payloads omit the album object on each track; backfill.
		mt.Album = full.Title
		mt.AlbumExternalID = al.ExternalID
		if mt.CoverURL == "" {
			mt.CoverURL = al.CoverURL
		}
		al.Tracks = append(al.Tracks, mt)
	}
	return al, nil
}
