// Package library defines the LibraryAdapter contract and a conformance suite
// every adapter must pass. Library data is never persisted by Reverb — it always
// flows through an adapter, so a future standalone (folder-scan) adapter is a
// drop-in replacement.
package library

import (
	"context"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/registry"
)

type LibraryAdapter interface {
	registry.Plugin

	Search(ctx context.Context, q string, types []core.EntityType) (core.SearchResults, error)
	GetArtist(ctx context.Context, id string) (core.Artist, error)
	GetAlbum(ctx context.Context, id string) (core.Album, error)
	GetPlaylists(ctx context.Context) ([]core.Playlist, error)
	// GetPlaylist returns one playlist with its tracks populated.
	GetPlaylist(ctx context.Context, id string) (core.Playlist, error)

	// CreatePlaylist creates an empty (or single-seed) playlist and returns it.
	CreatePlaylist(ctx context.Context, name string) (core.Playlist, error)
	// AddTracksToPlaylist appends the given library track IDs to a playlist.
	AddTracksToPlaylist(ctx context.Context, playlistID string, trackIDs []string) error

	// Stream forwards rangeHeader (the browser's inbound Range, may be "")
	// to the upstream source and returns the upstream response for proxying.
	Stream(ctx context.Context, trackID string, opts core.StreamOpts, rangeHeader string) (core.StreamHandle, error)
	CoverArt(ctx context.Context, id string, size int) (core.CoverArt, error)

	// StartScan / ScanStatus are library-maintenance operations modeled on
	// Subsonic/Navidrome. A future folder-scan adapter (P3) owns scanning
	// itself and MAY implement these as no-ops — see RunConformance.
	StartScan(ctx context.Context) error
	ScanStatus(ctx context.Context) (core.ScanStatus, error)
}

// IndexedTrack is a library track plus the facets the recommendation engine
// indexes: release year, genres and when it was added to the library.
type IndexedTrack struct {
	core.Track
	Year    int
	Genres  []string
	AddedAt int64 // unix seconds; 0 when the server doesn't say
	// AlbumArtist and AlbumArtistID are who the album is by; empty when the
	// server doesn't say.
	AlbumArtist   string
	AlbumArtistID string
	// ArtistRefs are the track's and album's artists one by one, for servers
	// that list them. Artist may be a joined name such as "A • B".
	ArtistRefs []ArtistRef
}

// ArtistRef is a library artist's id and name.
type ArtistRef struct {
	ID   string
	Name string
}

// PagedSearcher is an OPTIONAL capability: Search with a page size and offset,
// applied to tracks, albums and artists alike.
type PagedSearcher interface {
	SearchPage(ctx context.Context, q string, types []core.EntityType, limit, offset int) (core.SearchResults, error)
}

// TrackWalker is an OPTIONAL capability: visit every track in the library in
// batches. The recommendation engine's library index is built from it.
// Returning an error from batch stops the walk and is returned as-is.
type TrackWalker interface {
	WalkTracks(ctx context.Context, batch func([]IndexedTrack) error) error
}
