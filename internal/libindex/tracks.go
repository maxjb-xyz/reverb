package libindex

import (
	"context"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/core"
)

// MaxTracksPage caps one page of Tracks.
const MaxTracksPage = 500

// trackOrders maps the sort names clients may ask for to ORDER BY terms. Only
// these reach the SQL. %d is replaced by the direction.
var trackOrders = map[string]string{
	"title":    "title COLLATE NOCASE %d, artist COLLATE NOCASE, library_track_id",
	"artist":   "artist COLLATE NOCASE %d, album COLLATE NOCASE, disc_number, track_number, library_track_id",
	"album":    "album COLLATE NOCASE %d, album_id, disc_number, track_number, library_track_id",
	"added":    "added_at %d, album_id, disc_number, track_number, library_track_id",
	"duration": "duration_ms %d, title COLLATE NOCASE, library_track_id",
	"random":   "RANDOM()",
}

// TrackQuery asks for a slice of the library's songs.
type TrackQuery struct {
	Filter string // words that must all appear in the title, artist or album
	Sort   string // title (default), artist, album, added, duration, random
	Desc   bool
	Limit  int // default and maximum MaxTracksPage
	Offset int
}

// TrackPage is one slice of the library's songs.
type TrackPage struct {
	Total  int          `json:"total"` // songs matching the filter
	Tracks []core.Track `json:"tracks"`
	// Indexing is set while the library's first index is still being built, so
	// an empty list doesn't mean an empty library.
	Indexing bool `json:"indexing,omitempty"`
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Tracks lists the library's songs from the index.
func (s *Service) Tracks(ctx context.Context, tq TrackQuery) (TrackPage, error) {
	page := TrackPage{Tracks: []core.Track{}}
	order, ok := trackOrders[tq.Sort]
	if !ok {
		order = trackOrders["title"]
	}
	dir := "ASC"
	if tq.Desc {
		dir = "DESC"
	}
	order = strings.Replace(order, "%d", dir, 1)
	if tq.Limit <= 0 || tq.Limit > MaxTracksPage {
		tq.Limit = MaxTracksPage
	}
	if tq.Offset < 0 {
		tq.Offset = 0
	}
	where, args := "", []any{}
	for _, w := range strings.Fields(tq.Filter) {
		if where != "" {
			where += " AND "
		}
		where += `(title || ' ' || artist || ' ' || album) LIKE ? ESCAPE '\'`
		args = append(args, "%"+likeEscaper.Replace(w)+"%")
	}
	if where != "" {
		where = " WHERE " + where
	}
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM library_tracks"+where, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	if page.Total == 0 {
		if where == "" {
			page.Indexing = s.awaitingFirstIndex()
		}
		return page, nil
	}
	rows, err := s.sqldb.QueryContext(ctx, `SELECT library_track_id, title, artist, artist_id, album, album_id, cover_art_id,
		track_number, disc_number, duration_ms, bit_rate, suffix, content_type, isrc
		FROM library_tracks`+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, tq.Limit, tq.Offset)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var t core.Track
		if err := rows.Scan(&t.ID, &t.Title, &t.Artist, &t.ArtistID, &t.Album, &t.AlbumID, &t.CoverArtID,
			&t.TrackNumber, &t.DiscNumber, &t.DurationMs, &t.BitRate, &t.Suffix, &t.ContentType, &t.ISRC); err != nil {
			return page, err
		}
		page.Tracks = append(page.Tracks, t)
	}
	return page, rows.Err()
}

// awaitingFirstIndex reports that no index run has finished yet, and asks for
// one so the wait is short.
func (s *Service) awaitingFirstIndex() bool {
	if lib, _ := s.live(); lib == nil {
		return false
	}
	s.mu.Lock()
	running, done := s.running, s.lastAt != 0 || s.lastErr != ""
	// The server has songs, or is looking for them, that aren't here yet.
	if s.scan.Scanning || s.scan.Count > 0 {
		done = false
	}
	s.mu.Unlock()
	if done && !running {
		return false
	}
	if !running {
		s.Kick()
	}
	return true
}
