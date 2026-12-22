package libindex

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Page sizes of the change feed.
const (
	DefaultChangesLimit = 500
	MaxChangesLimit     = 1000
)

// ErrNotIndexed is returned while no complete index of the live library
// exists, so a client never takes half a library for the whole one.
var ErrNotIndexed = errors.New("library index is not ready")

// ErrBadCursor is returned for a cursor this server never handed out.
var ErrBadCursor = errors.New("invalid cursor")

// SyncTrack is a track in the change feed: what a client needs to browse,
// search and play offline.
type SyncTrack struct {
	core.Track
	AlbumArtist   string   `json:"albumArtist,omitempty"`
	AlbumArtistID string   `json:"albumArtistId,omitempty"`
	Year          int      `json:"year"`
	Genres        []string `json:"genres"`
	AddedAt       int64    `json:"addedAt"`
}

// Changes is one page of the change feed.
type Changes struct {
	Tracks  []SyncTrack `json:"tracks"`
	Deleted []string    `json:"deleted"`
	Cursor  string      `json:"cursor"`
	HasMore bool        `json:"hasMore"`
	// Reset means the cursor could not be continued. The client must drop what
	// it has; this page is the first page of a new full sync.
	Reset bool `json:"reset"`
}

// cursor is a position in one generation's feed. start is the head of the
// feed when the client's full sync began: it held nothing then, so deletions
// up to start don't concern it.
type cursor struct {
	generation string
	seq, start int64
}

const cursorVersion = "1"

func (c cursor) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s|%s|%d|%d", cursorVersion, c.generation, c.seq, c.start)))
}

func parseCursor(s string) (cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, ErrBadCursor
	}
	f := strings.Split(string(raw), "|")
	if len(f) != 4 || f[0] != cursorVersion || f[1] == "" {
		return cursor{}, ErrBadCursor
	}
	c := cursor{generation: f[1]}
	var err1, err2 error
	c.seq, err1 = strconv.ParseInt(f[2], 10, 64)
	c.start, err2 = strconv.ParseInt(f[3], 10, 64)
	if err1 != nil || err2 != nil || c.seq < 0 || c.start < 0 {
		return cursor{}, ErrBadCursor
	}
	return c, nil
}

// Changes returns what changed in the library after since, oldest change
// first; an empty since starts a full sync. limit counts tracks and deletions
// together.
//
// Every change takes the next feed position, and a track that changes again
// moves to the end. So a rebuild that commits between two pages can only move
// rows ahead of the client, never behind it.
func (s *Service) Changes(ctx context.Context, since string, limit int) (Changes, error) {
	if limit <= 0 {
		limit = DefaultChangesLimit
	}
	limit = min(limit, MaxChangesLimit)
	var cur cursor
	if since != "" {
		var err error
		if cur, err = parseCursor(since); err != nil {
			return Changes{}, err
		}
	}

	// One read transaction: the page and the head it reports must agree.
	tx, err := s.sqldb.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Changes{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	st, err := q.GetLibraryIndexState(ctx)
	if err != nil {
		return Changes{}, err
	}
	if st.Complete == 0 || st.Backend != s.backend() {
		return Changes{}, ErrNotIndexed
	}

	out := Changes{Tracks: []SyncTrack{}, Deleted: []string{}}
	fresh := cursor{generation: st.Generation, start: st.Seq}
	switch {
	case since == "":
		cur = fresh
	case cur.generation != st.Generation, // another library
		cur.seq > st.Seq || cur.start > st.Seq, // ahead of us: the database was restored
		max(cur.seq, cur.start) < st.PrunedSeq: // deletions it never saw are gone
		cur, out.Reset = fresh, true
	}

	tracks, err := q.ListChangedLibraryTracks(ctx, db.ListChangedLibraryTracksParams{ChangedSeq: cur.seq, Limit: int64(limit) + 1})
	if err != nil {
		return Changes{}, err
	}
	gone, err := q.ListLibraryTombstones(ctx, db.ListLibraryTombstonesParams{Seq: max(cur.seq, cur.start), Limit: int64(limit) + 1})
	if err != nil {
		return Changes{}, err
	}
	for n := 0; len(tracks) > 0 || len(gone) > 0; n++ {
		if n == limit {
			out.HasMore = true
			break
		}
		if len(gone) == 0 || (len(tracks) > 0 && tracks[0].ChangedSeq < gone[0].Seq) {
			out.Tracks = append(out.Tracks, syncTrack(tracks[0]))
			cur.seq, tracks = tracks[0].ChangedSeq, tracks[1:]
		} else {
			out.Deleted = append(out.Deleted, gone[0].LibraryTrackID)
			cur.seq, gone = gone[0].Seq, gone[1:]
		}
	}
	if !out.HasMore {
		cur.seq = st.Seq
	}
	out.Cursor = cur.String()
	return out, nil
}

// Position is where the index stands: its generation and the last position of
// its feed. ok is false while no complete index of the live library exists.
func (s *Service) Position(ctx context.Context) (generation string, seq int64, ok bool, err error) {
	st, err := s.q.GetLibraryIndexState(ctx)
	if err != nil {
		return "", 0, false, err
	}
	return st.Generation, st.Seq, st.Complete != 0 && st.Backend == s.backend(), nil
}

func syncTrack(t db.LibraryTrack) SyncTrack {
	return SyncTrack{
		Track: Track(t), AlbumArtist: t.AlbumArtist, AlbumArtistID: t.AlbumArtistID,
		Year: int(t.Year), Genres: splitGenres(t.Genres), AddedAt: t.AddedAt,
	}
}

const genreSep = "; "

func splitGenres(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, genreSep)
}
