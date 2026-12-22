package libindex

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// errPartial says the library was still being scanned for the first time. What
// it had so far is in, but the index isn't complete.
var errPartial = errors.New("libindex: the library is still being scanned")

// errLibraryChanged stops a walk whose library was swapped out under it.
var errLibraryChanged = errors.New("libindex: the library backend changed during the walk")

// artistLister is an OPTIONAL library capability: every artist with its cover
// and album count, which tracks don't carry.
type artistLister interface {
	GetArtistsBrowse(ctx context.Context) ([]core.Artist, error)
}

const (
	putTrackDoc  = `INSERT OR REPLACE INTO library_tracks_fts (rowid, title, artist, album) VALUES (?,?,?,?)`
	putAlbumDoc  = `INSERT OR REPLACE INTO library_albums_fts (rowid, name, artist) VALUES (?,?,?)`
	putArtistDoc = `INSERT OR REPLACE INTO library_artists_fts (rowid, name) VALUES (?,?)`
	delTrackDoc  = `DELETE FROM library_tracks_fts WHERE rowid = ?`
	delAlbumDoc  = `DELETE FROM library_albums_fts WHERE rowid = ?`
	delArtistDoc = `DELETE FROM library_artists_fts WHERE rowid = ?`
)

// The index shares one database with everything else, and SQLite lets one writer
// in at a time. So a rebuild writes a few rows at a time and then stays out for
// as long as it was in, or plays, likes and logins would wait until they fail.
const (
	writeRows = 200
	maxPause  = 250 * time.Millisecond
)

// build is one rebuild in progress.
type build struct {
	s     *Service
	lib   library.LibraryAdapter
	state db.LibraryIndexState
	epoch int64
	// wipe: the index holds another backend's tracks. They go in the same
	// transaction as the first tracks of the new one.
	wipe bool
	// rewrite: rows were written with an older docVersion.
	rewrite bool
	nextDoc int64
	written int
	// changed: what browsing shows is different from before this rebuild.
	changed bool
	// partial: the library was still being scanned for the first time.
	partial bool

	seen    map[string]struct{}
	albums  map[string]*albumDraft
	artists map[string]*artistDraft
	genres  map[string]*genreDraft
}

type albumDraft struct {
	row   db.LibraryAlbum
	mixed bool // no album artist given, and the tracks disagree
}

type genreDraft struct {
	labels map[string]int // the ways it is written, and how often
	tracks int64
	albums map[string]int64 // album id to its tracks in this genre
}

type artistDraft struct {
	name, cover string
	albums      map[string]struct{}
}

// rebuild walks the library and writes the tracks that really changed. Tracks
// the walk didn't see are dropped only after a second walk misses them too.
// A failed walk drops nothing.
func (s *Service) rebuild(ctx context.Context) error {
	s.mu.Lock()
	want := s.staleWant
	s.mu.Unlock()

	backend := s.backend()
	lib, _ := s.live()
	if s.backend() != backend {
		return errLibraryChanged
	}
	if lib == nil {
		return nil // no library configured: nothing to index
	}
	walker, ok := lib.(library.TrackWalker)
	if !ok {
		return ErrNoWalker
	}
	b, err := s.newBuild(ctx, lib, backend)
	if err != nil {
		return err
	}
	scanning := b.state.Complete == 0 && scanRunning(ctx, lib)
	if err := walker.WalkTracks(ctx, func(batch []library.IndexedTrack) error {
		return b.batch(ctx, batch)
	}); err != nil {
		return fmt.Errorf("libindex: walk library: %w", err)
	}
	b.partial = b.state.Complete == 0 && (scanning || scanRunning(ctx, lib) || len(b.seen) == 0 && neverScanned(ctx, lib))
	if len(b.seen) == 0 && !b.wipe {
		// An empty walk from a library that had tracks is far more likely a
		// transient server problem than everything being deleted. Keep the index.
		if c, err := s.q.CountLibraryIndex(ctx); err == nil && c.Tracks > 0 {
			log.Printf("libindex: library walk returned no tracks; keeping the existing %d-track index", c.Tracks)
			return nil
		}
	}
	missing, err := b.missing(ctx, walker)
	if err != nil {
		return err
	}
	if err := b.finish(ctx, missing); err != nil {
		return err
	}
	if b.partial {
		log.Printf("libindex: the library is still being scanned; %d tracks so far", len(b.seen))
		return errPartial
	}
	s.mu.Lock()
	s.lastAt = s.now().Unix()
	s.staleHave = max(s.staleHave, want)
	s.mu.Unlock()
	if s.opt.OnChange != nil && (b.changed || b.written > 0 || len(missing) > 0) {
		s.opt.OnChange()
	}
	log.Printf("libindex: indexed %d library tracks (%d written, %d removed)", len(b.seen), b.written, len(missing))
	return nil
}

// scanRunning reports whether the library is being scanned right now. A library
// that doesn't say is taken as done.
func scanRunning(ctx context.Context, lib library.LibraryAdapter) bool {
	st, err := lib.ScanStatus(ctx)
	return err == nil && st.Scanning
}

// neverScanned reports whether the library has nothing because no scan has
// finished yet.
func neverScanned(ctx context.Context, lib library.LibraryAdapter) bool {
	st, err := lib.ScanStatus(ctx)
	return err == nil && st.Count == 0 && (st.LastScan == "" || strings.HasPrefix(st.LastScan, "0001-"))
}

func (s *Service) newBuild(ctx context.Context, lib library.LibraryAdapter, backend string) (*build, error) {
	st, err := s.q.GetLibraryIndexState(ctx)
	if err != nil {
		return nil, err
	}
	maxDoc, err := s.q.MaxLibraryTrackDoc(ctx)
	if err != nil {
		return nil, err
	}
	b := &build{
		s: s, lib: lib, state: st, epoch: s.now().UnixNano(), rewrite: st.DocVersion != docVersion, nextDoc: maxDoc + 1,
		seen: map[string]struct{}{}, albums: map[string]*albumDraft{}, artists: map[string]*artistDraft{},
		genres: map[string]*genreDraft{}, changed: st.Complete == 0 || st.DocVersion != docVersion,
	}
	if st.Generation == "" || st.Backend != backend {
		b.wipe = st.Generation != ""
		b.state.Generation = uuid.NewString()
		b.state.Backend = backend
		b.state.Complete = 0
		b.state.PrunedSeq = 0
		b.changed = true
	}
	return b, nil
}

func (b *build) checkBackend() error {
	if b.s.backend() != b.state.Backend {
		return errLibraryChanged
	}
	return nil
}

func saveState(ctx context.Context, q *db.Queries, st db.LibraryIndexState) error {
	return q.UpdateLibraryIndexState(ctx, db.UpdateLibraryIndexStateParams{
		Backend: st.Backend, Generation: st.Generation, Seq: st.Seq, PrunedSeq: st.PrunedSeq,
		Complete: st.Complete, DocVersion: st.DocVersion,
	})
}

// write runs fn in a transaction and keeps the new state only if it commits.
// Saving the state first takes the write lock before anything is read.
func (b *build) write(ctx context.Context, fn func(tx *sql.Tx, q *db.Queries, st *db.LibraryIndexState) error) error {
	tx, err := b.s.sqldb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := b.s.q.WithTx(tx)
	st := b.state
	if err := saveState(ctx, q, st); err != nil {
		return err
	}
	locked := time.Now()
	if b.wipe {
		if err := wipeIndex(ctx, tx, q); err != nil {
			return err
		}
	}
	if err := fn(tx, q, &st); err != nil {
		return err
	}
	if err := saveState(ctx, q, st); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	b.state, b.wipe = st, false
	// Interrupted or not, the rows are in; the next step notices.
	_ = sleepCtx(ctx, min(time.Since(locked), maxPause))
	return nil
}

// writeEach runs fn for every item, a few to a transaction.
func writeEach[T any](ctx context.Context, b *build, items []T, fn func(tx *sql.Tx, q *db.Queries, st *db.LibraryIndexState, item T) error) error {
	for part := range slices.Chunk(items, writeRows) {
		if err := b.checkBackend(); err != nil {
			return err
		}
		if err := b.write(ctx, func(tx *sql.Tx, q *db.Queries, st *db.LibraryIndexState) error {
			for _, item := range part {
				if err := fn(tx, q, st, item); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func wipeIndex(ctx context.Context, tx *sql.Tx, q *db.Queries) error {
	for _, del := range []func(context.Context) error{
		q.DeleteAllLibraryTracks, q.DeleteOrphanLibraryTrackGenres, q.DeleteAllLibraryAlbums, q.DeleteAllLibraryArtists,
		q.DeleteAllGenreAlbums, q.DeleteAllBrowseGenres,
		func(ctx context.Context) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM library_tombstones`)
			return err
		},
	} {
		if err := del(ctx); err != nil {
			return err
		}
	}
	for _, t := range []string{"library_tracks_fts", "library_albums_fts", "library_artists_fts"} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+t+`(`+t+`) VALUES ('delete-all')`); err != nil {
			return err
		}
	}
	return nil
}

// batch writes the tracks of one batch that are new or differ from their row.
func (b *build) batch(ctx context.Context, batch []library.IndexedTrack) error {
	if err := b.checkBackend(); err != nil {
		return err
	}
	tracks := make([]library.IndexedTrack, 0, len(batch))
	ids := make([]string, 0, len(batch))
	for _, t := range batch {
		if _, dup := b.seen[t.ID]; dup || t.ID == "" {
			continue
		}
		b.seen[t.ID] = struct{}{}
		b.draft(t)
		tracks = append(tracks, t)
		ids = append(ids, t.ID)
	}
	old := map[string]db.LibraryTrack{}
	if !b.wipe {
		for part := range slices.Chunk(ids, 500) {
			rows, err := b.s.q.ListLibraryTracksByIDs(ctx, part)
			if err != nil {
				return err
			}
			for _, r := range rows {
				old[r.LibraryTrackID] = r
			}
		}
	}

	type change struct {
		row      db.UpsertLibraryTrackParams
		genres   []string
		isChange bool // clients must hear about it
	}
	var changes []change
	for _, t := range tracks {
		c := change{row: trackRow(t), genres: t.Genres}
		prev, exists := old[t.ID]
		if exists {
			p := db.UpsertLibraryTrackParams(prev)
			c.row.DocID, c.row.ChangedSeq, c.row.Epoch = p.DocID, p.ChangedSeq, p.Epoch
			if sameGenres(c.row.Genres, p.Genres) {
				c.row.Genres = p.Genres
			}
			if c.row == p && p.DocID > 0 && p.ChangedSeq > 0 && !b.rewrite {
				continue
			}
			// The derived keys are ours; a client never sees them.
			p.ArtistKey, p.SearchKey = c.row.ArtistKey, c.row.SearchKey
			p.SortKey, p.ArtistSort = c.row.SortKey, c.row.ArtistSort
			c.isChange = c.row != p || p.ChangedSeq == 0
		} else {
			c.isChange = true
		}
		if c.row.DocID == 0 {
			c.row.DocID = b.nextDoc
			b.nextDoc++
		}
		c.row.Epoch = b.epoch
		changes = append(changes, c)
	}
	return writeEach(ctx, b, changes, func(tx *sql.Tx, q *db.Queries, st *db.LibraryIndexState, c change) error {
		if c.isChange {
			st.Seq++
			c.row.ChangedSeq = st.Seq
		}
		if err := q.UpsertLibraryTrack(ctx, c.row); err != nil {
			return err
		}
		if _, exists := old[c.row.LibraryTrackID]; !exists {
			if err := q.DeleteLibraryTombstone(ctx, c.row.LibraryTrackID); err != nil {
				return err
			}
		}
		if err := q.DeleteLibraryTrackGenres(ctx, c.row.LibraryTrackID); err != nil {
			return err
		}
		for _, g := range c.genres {
			if k := matching.GenreKey(g); k != "" {
				if err := q.InsertLibraryTrackGenre(ctx, db.InsertLibraryTrackGenreParams{LibraryTrackID: c.row.LibraryTrackID, GenreKey: k}); err != nil {
					return err
				}
			}
		}
		artist := docText(c.row.Artist)
		if c.row.AlbumArtist != "" && c.row.AlbumArtist != c.row.Artist {
			artist += " " + docText(c.row.AlbumArtist)
		}
		if _, err := tx.ExecContext(ctx, putTrackDoc, c.row.DocID, docText(c.row.Title), artist, docText(c.row.Album)); err != nil {
			return err
		}
		b.written++
		return nil
	})
}

func trackRow(t library.IndexedTrack) db.UpsertLibraryTrackParams {
	row := db.UpsertLibraryTrackParams{
		LibraryTrackID: t.ID,
		Title:          t.Title,
		Artist:         t.Artist,
		ArtistKey:      matching.ArtistKey(t.Artist),
		ArtistID:       t.ArtistID,
		Album:          t.Album,
		AlbumID:        t.AlbumID,
		CoverArtID:     t.CoverArtID,
		TrackNumber:    int64(t.TrackNumber),
		DiscNumber:     int64(t.DiscNumber),
		DurationMs:     int64(t.DurationMs),
		BitRate:        int64(t.BitRate),
		Suffix:         t.Suffix,
		ContentType:    t.ContentType,
		Isrc:           t.ISRC,
		Year:           int64(t.Year),
		Genres:         strings.Join(t.Genres, genreSep),
		AddedAt:        t.AddedAt,
		AlbumArtist:    t.AlbumArtist,
		AlbumArtistID:  t.AlbumArtistID,
		SearchKey:      searchKey(t.Title),
		SortKey:        SortKey(t.Title),
		ArtistSort:     SortKey(t.Artist),
	}
	if rg := t.ReplayGain; rg != nil {
		row.TrackGain, row.TrackPeak = nullFloat(rg.TrackGain), nullFloat(rg.TrackPeak)
		row.AlbumGain, row.AlbumPeak = nullFloat(rg.AlbumGain), nullFloat(rg.AlbumPeak)
	}
	return row
}

// sameGenres compares two genre lists, ignoring order: a server may list the
// same tags differently from one answer to the next.
func sameGenres(a, b string) bool {
	if a == b {
		return true
	}
	x, y := splitGenres(a), splitGenres(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// draft adds a track to the albums and artists this walk has found so far.
func (b *build) draft(t library.IndexedTrack) {
	if t.AlbumID != "" {
		a := b.albums[t.AlbumID]
		if a == nil {
			a = &albumDraft{row: db.LibraryAlbum{AlbumID: t.AlbumID, Name: t.Album, Artist: t.Artist, ArtistID: t.ArtistID, CoverArtID: albumCover(t)}}
			b.albums[t.AlbumID] = a
		}
		switch {
		case t.AlbumArtist != "":
			a.row.Artist, a.row.ArtistID, a.mixed = t.AlbumArtist, t.AlbumArtistID, false
		case a.row.Artist != t.Artist:
			a.mixed = true
		}
		a.row.Year = max(a.row.Year, int64(t.Year))
		a.row.SongCount++
		a.row.DurationMs += int64(t.DurationMs)
		// An album is as old as its first song, so one late download doesn't
		// bring an old album back to the top.
		if t.AddedAt > 0 && (a.row.AddedAt == 0 || t.AddedAt < a.row.AddedAt) {
			a.row.AddedAt = t.AddedAt
		}
	}
	keys := map[string]struct{}{}
	for _, label := range t.Genres {
		k := matching.GenreKey(label)
		if k == "" {
			continue
		}
		g := b.genres[k]
		if g == nil {
			g = &genreDraft{labels: map[string]int{}, albums: map[string]int64{}}
			b.genres[k] = g
		}
		g.labels[strings.TrimSpace(label)]++
		if _, dup := keys[k]; dup {
			continue // two spellings of one genre on the same song
		}
		keys[k] = struct{}{}
		g.tracks++
		if t.AlbumID != "" {
			g.albums[t.AlbumID]++
		}
	}
	refs := t.ArtistRefs
	if len(refs) == 0 {
		refs = []library.ArtistRef{{ID: t.ArtistID, Name: t.Artist}, {ID: t.AlbumArtistID, Name: t.AlbumArtist}}
	}
	for _, r := range refs {
		if r.ID == "" || r.Name == "" {
			continue
		}
		a := b.artists[r.ID]
		if a == nil {
			a = &artistDraft{name: r.Name, albums: map[string]struct{}{}}
			b.artists[r.ID] = a
		}
		if t.AlbumID != "" {
			a.albums[t.AlbumID] = struct{}{}
			if a.cover == "" {
				a.cover = albumCover(t)
			}
		}
	}
}

// albumCover is the cover id of a track's album. The album's own id works as
// one; some servers hand tracks an explicit "al-" id, which is surer.
func albumCover(t library.IndexedTrack) string {
	if strings.HasPrefix(t.CoverArtID, "al-") {
		return t.CoverArtID
	}
	return t.AlbumID
}

// missing lists the indexed tracks (id to doc id) that are no longer in the
// library. When the first walk missed any, the library is walked again and
// only tracks absent from both count: paging through a library while it is
// being scanned can skip tracks without any error.
func (b *build) missing(ctx context.Context, walker library.TrackWalker) (map[string]int64, error) {
	if b.wipe {
		return nil, nil // finish drops everything
	}
	rows, err := b.s.q.ListLibraryTrackDocs(ctx)
	if err != nil {
		return nil, err
	}
	gone := map[string]int64{}
	for _, r := range rows {
		if _, ok := b.seen[r.LibraryTrackID]; !ok {
			gone[r.LibraryTrackID] = r.DocID
		}
	}
	if len(gone) == 0 {
		return gone, nil
	}
	found := 0
	if err := walker.WalkTracks(ctx, func(batch []library.IndexedTrack) error {
		found += len(batch)
		for _, t := range batch {
			delete(gone, t.ID)
		}
		return b.checkBackend()
	}); err != nil {
		return nil, fmt.Errorf("libindex: confirm removed tracks: %w", err)
	}
	if found == 0 {
		return nil, errors.New("libindex: confirm removed tracks: the library listed nothing")
	}
	return gone, nil
}

// finish drops the missing tracks, brings albums and artists in line with the
// walk and marks the index complete. Stopped halfway, the next rebuild picks up
// what is left: it compares every row again.
func (b *build) finish(ctx context.Context, missing map[string]int64) error {
	// A failure here only costs artist pictures.
	covers := map[string]core.Artist{}
	browsed := false
	if al, ok := b.lib.(artistLister); ok {
		list, err := al.GetArtistsBrowse(ctx)
		if err != nil {
			log.Printf("libindex: list artists: %v", err)
		}
		browsed = err == nil
		for _, a := range list {
			covers[a.ID] = a
		}
	}
	if err := b.checkBackend(); err != nil {
		return err
	}
	now := b.s.now()
	if err := writeEach(ctx, b, slices.Collect(maps.Keys(missing)), func(tx *sql.Tx, q *db.Queries, st *db.LibraryIndexState, id string) error {
		st.Seq++
		if err := q.UpsertLibraryTombstone(ctx, db.UpsertLibraryTombstoneParams{LibraryTrackID: id, Seq: st.Seq, DeletedAt: now.Unix()}); err != nil {
			return err
		}
		if err := q.DeleteLibraryTrackGenres(ctx, id); err != nil {
			return err
		}
		if err := q.DeleteLibraryTrack(ctx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, delTrackDoc, missing[id])
		return err
	}); err != nil {
		return err
	}
	if err := b.syncAlbums(ctx); err != nil {
		return err
	}
	if err := b.syncArtists(ctx, covers, browsed); err != nil {
		return err
	}
	genres, err := b.syncGenreAlbums(ctx)
	if err != nil {
		return err
	}
	if err := b.checkBackend(); err != nil {
		return err
	}
	return b.write(ctx, func(tx *sql.Tx, q *db.Queries, st *db.LibraryIndexState) error {
		if genres != nil {
			if err := q.DeleteAllBrowseGenres(ctx); err != nil {
				return err
			}
			for _, r := range genres {
				if err := q.InsertBrowseGenre(ctx, db.InsertBrowseGenreParams(r)); err != nil {
					return err
				}
			}
		}
		expired, err := q.MaxLibraryTombstoneSeqBefore(ctx, now.Add(-b.s.opt.TombstoneTTL).Unix())
		if err != nil {
			return err
		}
		if expired > 0 {
			if err := q.DeleteLibraryTombstonesThrough(ctx, expired); err != nil {
				return err
			}
			st.PrunedSeq = expired
		}
		if !b.partial {
			st.Complete, st.DocVersion = 1, docVersion
		}
		return nil
	})
}

func (b *build) syncAlbums(ctx context.Context) error {
	var rows []db.LibraryAlbum
	if !b.wipe {
		var err error
		if rows, err = b.s.q.ListLibraryAlbums(ctx); err != nil {
			return err
		}
	}
	old := make(map[string]db.LibraryAlbum, len(rows))
	next := int64(1)
	for _, r := range rows {
		old[r.AlbumID] = r
		next = max(next, r.DocID+1)
	}
	var put []db.LibraryAlbum
	for id, d := range b.albums {
		row := d.row
		if d.mixed {
			row.Artist, row.ArtistID = "Various Artists", ""
		}
		row.SearchKey, row.SortKey, row.ArtistSort = searchKey(row.Name), SortKey(row.Name), SortKey(row.Artist)
		prev, exists := old[id]
		delete(old, id)
		if row.DocID = prev.DocID; !exists {
			row.DocID = next
			next++
		} else if row == prev && !b.rewrite {
			continue
		}
		put = append(put, row)
	}
	b.changed = b.changed || len(put) > 0 || len(old) > 0
	if err := writeEach(ctx, b, put, func(tx *sql.Tx, q *db.Queries, _ *db.LibraryIndexState, row db.LibraryAlbum) error {
		if err := q.UpsertLibraryAlbum(ctx, db.UpsertLibraryAlbumParams(row)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, putAlbumDoc, row.DocID, docText(row.Name), docText(row.Artist))
		return err
	}); err != nil {
		return err
	}
	return writeEach(ctx, b, slices.Collect(maps.Values(old)), func(tx *sql.Tx, q *db.Queries, _ *db.LibraryIndexState, r db.LibraryAlbum) error {
		if err := q.DeleteLibraryAlbum(ctx, r.DocID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, delAlbumDoc, r.DocID)
		return err
	})
}

func (b *build) syncArtists(ctx context.Context, covers map[string]core.Artist, browsed bool) error {
	var rows []db.LibraryArtist
	if !b.wipe {
		var err error
		if rows, err = b.s.q.ListLibraryArtists(ctx); err != nil {
			return err
		}
	}
	old := make(map[string]db.LibraryArtist, len(rows))
	next := int64(1)
	for _, r := range rows {
		old[r.ArtistID] = r
		next = max(next, r.DocID+1)
	}
	var put []db.LibraryArtist
	for id, d := range b.artists {
		prev, exists := old[id]
		delete(old, id)
		row := db.LibraryArtist{ArtistID: id, Name: d.name, CoverArtID: d.cover, AlbumCount: int64(len(d.albums)), Listed: 1}
		if a, ok := covers[id]; ok {
			row.Name, row.AlbumCount = a.Name, int64(a.AlbumCount)
			if a.CoverArtID != "" {
				row.CoverArtID = a.CoverArtID
			}
		} else if !browsed && exists {
			row.Name, row.CoverArtID, row.AlbumCount, row.Listed = prev.Name, prev.CoverArtID, prev.AlbumCount, prev.Listed
		} else if browsed && len(covers) > 0 {
			row.Listed = 0
		}
		row.SearchKey, row.SortKey = searchKey(row.Name), SortKey(row.Name)
		if row.DocID = prev.DocID; !exists {
			row.DocID = next
			next++
		} else if row == prev && !b.rewrite {
			continue
		}
		put = append(put, row)
	}
	b.changed = b.changed || len(put) > 0 || len(old) > 0
	if err := writeEach(ctx, b, put, func(tx *sql.Tx, q *db.Queries, _ *db.LibraryIndexState, row db.LibraryArtist) error {
		if err := q.UpsertLibraryArtist(ctx, db.UpsertLibraryArtistParams(row)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, putArtistDoc, row.DocID, docText(row.Name))
		return err
	}); err != nil {
		return err
	}
	return writeEach(ctx, b, slices.Collect(maps.Values(old)), func(tx *sql.Tx, q *db.Queries, _ *db.LibraryIndexState, r db.LibraryArtist) error {
		if err := q.DeleteLibraryArtist(ctx, r.DocID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, delArtistDoc, r.DocID)
		return err
	})
}

// syncGenreAlbums brings the genres of each album in line with the walk. It
// returns the genre list if that has to be replaced, else nil.
func (b *build) syncGenreAlbums(ctx context.Context) ([]db.LibraryGenre, error) {
	type link struct{ genre, album string }
	old := map[link]int64{}
	var have []db.LibraryGenre
	if !b.wipe {
		links, err := b.s.q.ListGenreAlbums(ctx)
		if err != nil {
			return nil, err
		}
		for _, l := range links {
			old[link{l.GenreKey, l.AlbumID}] = l.Tracks
		}
		if have, err = b.s.q.ListBrowseGenres(ctx); err != nil {
			return nil, err
		}
	}
	var put []db.UpsertGenreAlbumParams
	for key, g := range b.genres {
		for album, n := range g.albums {
			l := link{key, album}
			had := old[l]
			delete(old, l)
			if had != n {
				put = append(put, db.UpsertGenreAlbumParams{GenreKey: key, AlbumID: album, Tracks: n})
			}
		}
	}
	if err := writeEach(ctx, b, put, func(_ *sql.Tx, q *db.Queries, _ *db.LibraryIndexState, p db.UpsertGenreAlbumParams) error {
		return q.UpsertGenreAlbum(ctx, p)
	}); err != nil {
		return nil, err
	}
	if err := writeEach(ctx, b, slices.Collect(maps.Keys(old)), func(_ *sql.Tx, q *db.Queries, _ *db.LibraryIndexState, l link) error {
		return q.DeleteGenreAlbum(ctx, db.DeleteGenreAlbumParams{GenreKey: l.genre, AlbumID: l.album})
	}); err != nil {
		return nil, err
	}
	rows := b.genreRows()
	if slices.Equal(rows, have) {
		return nil, nil
	}
	b.changed = true
	return rows, nil
}

// genreRows lists the genres of this walk, biggest first. Each is pictured by
// the album with the most songs in it that no bigger genre already uses.
func (b *build) genreRows() []db.LibraryGenre {
	rows := make([]db.LibraryGenre, 0, len(b.genres))
	for key, g := range b.genres {
		label, most := "", 0
		for l, n := range g.labels {
			if n > most || (n == most && l < label) {
				label, most = l, n
			}
		}
		rows = append(rows, db.LibraryGenre{GenreKey: key, Label: label, Tracks: g.tracks, Albums: int64(len(g.albums))})
	}
	slices.SortFunc(rows, func(x, y db.LibraryGenre) int {
		return cmp.Or(cmp.Compare(y.Tracks, x.Tracks), cmp.Compare(x.GenreKey, y.GenreKey))
	})
	used := map[string]bool{}
	for i := range rows {
		best, bestN, bestUsed := "", int64(0), true
		for album, n := range b.genres[rows[i].GenreKey].albums {
			u := used[album]
			if best == "" || (bestUsed && !u) || (u == bestUsed && (n > bestN || (n == bestN && album < best))) {
				best, bestN, bestUsed = album, n, u
			}
		}
		if best != "" {
			used[best] = true
			rows[i].CoverArtID = b.albums[best].row.CoverArtID
		}
	}
	return rows
}
