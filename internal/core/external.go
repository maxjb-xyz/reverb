package core

import "time"

// MatchStatus is the verdict of MatchingService for an external result.
type MatchStatus string

const (
	MatchInLibrary    MatchStatus = "in_library"
	MatchNotInLibrary MatchStatus = "not_in_library"
	MatchUnknown      MatchStatus = "unknown"
)

// MatchMethod records which rung of the priority chain decided the match.
type MatchMethod string

const (
	MatchISRC  MatchMethod = "isrc"
	MatchMBID  MatchMethod = "mbid"
	MatchFuzzy MatchMethod = "fuzzy"
	MatchNone  MatchMethod = "none"
)

// MatchResult is attached to an ExternalResult after MatchingService runs.
// LibraryTrackID is set only when Status == MatchInLibrary. Confidence is a
// documented heuristic in [0,1]: 1.0 for ISRC/MBID exact, ~0.6–0.9 for fuzzy.
type MatchResult struct {
	Status         MatchStatus `json:"status"`
	LibraryTrackID string      `json:"libraryTrackId"`
	Method         MatchMethod `json:"method"`
	Confidence     float64     `json:"confidence"`
	// Metadata of the matched library candidate, threaded through so the synthesized
	// owned LibraryTrack can carry clickable artist/album links and a real cover.
	// Set only when Status == MatchInLibrary; reconstructed from match_cache on a HIT.
	ArtistID   string `json:"artistId,omitempty"`
	AlbumID    string `json:"albumId,omitempty"`
	CoverArtID string `json:"coverArtId,omitempty"`
}

// ExternalResult is one search hit from an external SearchSource. ISRC and MBID
// are DATA (optional) — the matcher uses them when non-empty. Match is filled in
// by MatchingService before the result is emitted to the client.
type ExternalResult struct {
	Source     string `json:"source"`
	ExternalID string `json:"externalId"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMs int    `json:"durationMs"`
	ISRC       string `json:"isrc,omitempty"`
	MBID       string `json:"mbid,omitempty"`
	CoverURL   string `json:"coverUrl,omitempty"`
	CoverArtID string `json:"coverArtId,omitempty"`
	// ArtistExternalID and AlbumExternalID carry the source-specific IDs for the
	// primary artist and album of this track result. Populated by adapters that
	// have these IDs readily available (e.g. Spotify). Used by the frontend to
	// render clickable artist/album links on remote search rows.
	ArtistExternalID string       `json:"artistExternalId,omitempty"`
	AlbumExternalID  string       `json:"albumExternalId,omitempty"`
	Type             EntityType   `json:"type"`
	Match            *MatchResult `json:"match,omitempty"`
	// CanonicalID is the stable catalog entity id minted at persist time for
	// library-source synced-playlist tracks (Task 5). It is used by
	// playlistsync.Service.Detail() to resolve backend addressing via the
	// binding cache instead of re-running the fuzzy matcher. Empty for
	// external/unmatched tracks and for legacy rows persisted before Task 5.
	CanonicalID string `json:"canonicalId,omitempty"`
}

// ExternalArtist is an artist profile fetched from an external source (GetArtist).
type ExternalArtist struct {
	Source     string `json:"source"`
	ExternalID string `json:"externalId"`
	Name       string `json:"name"`
	CoverURL   string `json:"coverUrl,omitempty"`
	// CoverArtID is set for library-source profiles where the image is served
	// via /api/v1/cover/{id} rather than a remote URL.
	CoverArtID string `json:"coverArtId,omitempty"`
}

// ExternalAlbum is an album fetched from a SearchSource (GetAlbum).
type ExternalAlbum struct {
	Source     string `json:"source"`
	ExternalID string `json:"externalId"`
	Name       string `json:"name"`
	Artist     string `json:"artist"`
	CoverURL   string `json:"coverUrl,omitempty"`
	Year       int    `json:"year"`
	// ReleaseDate is YYYY-MM-DD, or YYYY-MM / YYYY when the source knows no more.
	ReleaseDate string           `json:"releaseDate,omitempty"`
	Kind        string           `json:"kind,omitempty"` // "album" | "single"
	TotalTracks int              `json:"totalTracks,omitempty"`
	Tracks      []ExternalResult `json:"tracks"`
}

// CleanReleaseDate returns a source's release date when it is a real date
// (YYYY-MM-DD, YYYY-MM or YYYY), and "" otherwise. Sources send placeholders
// such as "0000-00-00" for dates they don't know.
func CleanReleaseDate(s string) string {
	for _, layout := range []string{"2006-01-02", "2006-01", "2006"} {
		if t, err := time.Parse(layout, s); err == nil && t.Year() > 0 {
			return s
		}
	}
	return ""
}
