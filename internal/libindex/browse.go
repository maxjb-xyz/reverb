package libindex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Page sizes of a browse list.
const (
	DefaultBrowseLimit = 100
	MaxBrowseLimit     = 500
)

// ErrBadBrowse is returned for a sort or mood that doesn't exist.
var ErrBadBrowse = errors.New("unknown sort or mood")

// Sort orders. Not every list has all of them.
const (
	SortAdded  = "added"
	SortTitle  = "title"
	SortArtist = "artist"
	SortYear   = "year"
	SortRandom = "random" // a fresh shuffle on every call; it has no pages
)

// Filter narrows a browse list. Zero values don't filter.
type Filter struct {
	Q                string // words that must all appear, the last may be unfinished
	Genre            string // a genre key
	Mood             string
	FromYear, ToYear int
}

// Browse asks for one page of a list.
type Browse struct {
	Filter
	Sort          string // empty: the list's own default
	Desc          bool
	Limit, Offset int
}

func (b Browse) page() (limit, offset int) {
	if limit = b.Limit; limit <= 0 {
		limit = DefaultBrowseLimit
	}
	return min(limit, MaxBrowseLimit), max(b.Offset, 0)
}

// ready returns ErrNotIndexed unless a complete index of the live library
// exists, written in the current format.
func (s *Service) ready(ctx context.Context) error {
	st, err := s.q.GetLibraryIndexState(ctx)
	if err != nil {
		return err
	}
	if st.Complete == 0 || st.Backend != s.backend() || st.DocVersion != docVersion {
		return ErrNotIndexed
	}
	return nil
}

// where collects SQL conditions and their arguments.
type where struct {
	conds []string
	args  []any
}

func (w *where) add(cond string, args ...any) {
	w.conds = append(w.conds, cond)
	w.args = append(w.args, args...)
}

func (w *where) String() string {
	if len(w.conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w.conds, " AND ")
}

// text adds the words filter. fts is the full-text table of the list. A text
// without letters or digits ("!!!") is looked for as it is in the columns.
func (w *where) text(q, fts string, columns ...string) {
	if q = strings.TrimSpace(q); q == "" {
		return
	}
	if words := parseQuery(q); len(words) > 0 {
		w.add("doc_id IN (SELECT rowid FROM "+fts+" WHERE "+fts+" MATCH ?)", ftsQuery(words, nil))
		return
	}
	var any []string
	for _, c := range columns {
		any = append(any, "instr("+c+", ?) > 0")
		w.args = append(w.args, q)
	}
	w.conds = append(w.conds, "("+strings.Join(any, " OR ")+")")
}

func (w *where) years(f Filter) {
	if f.FromYear > 0 {
		w.add("year >= ?", f.FromYear)
	}
	if f.ToYear > 0 {
		w.add("year BETWEEN 1 AND ?", f.ToYear)
	}
}

func direction(desc bool) string {
	if desc {
		return " DESC"
	}
	return " ASC"
}

// knownFirst sorts rows without a value (0) last in both directions. Going
// down they are last anyway, and the plain column can use its index.
func knownFirst(column string, desc bool) string {
	if desc {
		return column + " DESC"
	}
	return column + " = 0, " + column + " ASC"
}

// page returns the doc ids of one page of a table and the length of the list.
func (s *Service) browsePage(ctx context.Context, table string, w where, order string, b Browse) (docs []int64, total int, err error) {
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+w.String(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, offset := b.page()
	if b.Sort == SortRandom {
		order, offset = "RANDOM()", 0
	}
	if offset >= total {
		return nil, total, nil
	}
	rows, err := s.sqldb.QueryContext(ctx, "SELECT doc_id FROM "+table+w.String()+" ORDER BY "+order+" LIMIT ? OFFSET ?",
		append(slices.Clone(w.args), limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var d int64
		if err := rows.Scan(&d); err != nil {
			return nil, 0, err
		}
		docs = append(docs, d)
	}
	return docs, total, rows.Err()
}

// inOrder puts rows fetched by doc id back in the order of docs.
func inOrder[R, T any](docs []int64, rows []R, doc func(R) int64, conv func(R) T) []T {
	byDoc := make(map[int64]R, len(rows))
	for _, r := range rows {
		byDoc[doc(r)] = r
	}
	out := make([]T, 0, len(docs))
	for _, d := range docs {
		if r, ok := byDoc[d]; ok {
			out = append(out, conv(r))
		}
	}
	return out
}

func album(r db.LibraryAlbum) core.Album {
	return core.Album{
		ID: r.AlbumID, Name: r.Name, ArtistID: r.ArtistID, Artist: r.Artist, CoverArtID: r.CoverArtID,
		Year: int(r.Year), SongCount: int(r.SongCount), DurationMs: int(r.DurationMs),
	}
}

func artist(r db.LibraryArtist) core.Artist {
	return core.Artist{ID: r.ArtistID, Name: r.Name, CoverArtID: r.CoverArtID, AlbumCount: int(r.AlbumCount)}
}

// BrowseAlbums returns one page of the library's albums and how many match.
// An album is what the library server says is one: its id. Compilations are
// one album, and two albums that share a name stay two.
func (s *Service) BrowseAlbums(ctx context.Context, b Browse) ([]core.Album, int, error) {
	if err := s.ready(ctx); err != nil {
		return nil, 0, err
	}
	var order string
	switch b.Sort {
	case "", SortAdded:
		order = knownFirst("added_at", b.Desc) + ", album_id"
	case SortTitle:
		order = "sort_key" + direction(b.Desc) + ", artist_sort, album_id"
	case SortArtist:
		order = "artist_sort" + direction(b.Desc) + ", sort_key, album_id"
	case SortYear:
		order = knownFirst("year", b.Desc) + ", artist_sort, sort_key, album_id"
	case SortRandom:
	default:
		return nil, 0, ErrBadBrowse
	}
	var w where
	w.text(b.Q, "library_albums_fts", "name", "artist")
	w.years(b.Filter)
	if b.Genre != "" {
		w.add("album_id IN (SELECT album_id FROM library_album_genres WHERE genre_key = ?)", b.Genre)
	}
	if b.Mood != "" {
		if _, ok := moodByKey(b.Mood); !ok {
			return nil, 0, ErrBadBrowse
		}
		set, err := s.moodSet(ctx)
		if err != nil {
			return nil, 0, err
		}
		w.add("doc_id IN (SELECT value FROM json_each(?))", set.albums[b.Mood])
	}
	docs, total, err := s.browsePage(ctx, "library_albums", w, order, b)
	if err != nil || len(docs) == 0 {
		return []core.Album{}, total, err
	}
	rows, err := s.q.ListLibraryAlbumsByDocs(ctx, docs)
	if err != nil {
		return nil, 0, err
	}
	return inOrder(docs, rows, func(r db.LibraryAlbum) int64 { return r.DocID }, album), total, nil
}

// BrowseTracks returns one page of the library's songs and how many match.
func (s *Service) BrowseTracks(ctx context.Context, b Browse) ([]core.Track, int, error) {
	if err := s.ready(ctx); err != nil {
		return nil, 0, err
	}
	// Songs of one album stay together, in album order.
	const onAlbum = ", album, album_id, disc_number, track_number, library_track_id"
	var order string
	switch b.Sort {
	case SortAdded:
		order = knownFirst("added_at", b.Desc) + onAlbum
	case "", SortTitle:
		order = "sort_key" + direction(b.Desc) + ", artist_sort, library_track_id"
	case SortArtist:
		order = "artist_sort" + direction(b.Desc) + onAlbum
	case SortYear:
		order = knownFirst("year", b.Desc) + ", artist_sort" + onAlbum
	case SortRandom:
	default:
		return nil, 0, ErrBadBrowse
	}
	w := where{}
	w.text(b.Q, "library_tracks_fts", "title", "artist", "album")
	w.years(b.Filter)
	if b.Genre != "" {
		w.add("library_track_id IN (SELECT library_track_id FROM library_track_genres WHERE genre_key = ?)", b.Genre)
	}
	if b.Mood != "" {
		m, ok := moodByKey(b.Mood)
		if !ok {
			return nil, 0, ErrBadBrowse
		}
		w.add("library_track_id IN (SELECT library_track_id FROM track_features f WHERE f.error = '' AND " + m.cond + ")")
	}
	docs, total, err := s.browsePage(ctx, "library_tracks", w, order, b)
	if err != nil || len(docs) == 0 {
		return []core.Track{}, total, err
	}
	rows, err := s.q.ListLibraryTracksByDocs(ctx, docs)
	if err != nil {
		return nil, 0, err
	}
	return inOrder(docs, rows, func(r db.LibraryTrack) int64 { return r.DocID }, Track), total, nil
}

// BrowseArtists returns one page of the library's artists and how many match.
// Genre, mood and years pick artists with at least one such song.
func (s *Service) BrowseArtists(ctx context.Context, b Browse) ([]core.Artist, int, error) {
	if err := s.ready(ctx); err != nil {
		return nil, 0, err
	}
	const added = "(SELECT COALESCE(MAX(al.added_at), 0) FROM library_albums al WHERE al.artist_id = library_artists.artist_id)"
	var order string
	switch b.Sort {
	case "", SortTitle, SortArtist:
		order = "sort_key" + direction(b.Desc) + ", artist_id"
	case SortAdded:
		order = knownFirst(added, b.Desc) + ", artist_id"
	case SortRandom:
	default:
		return nil, 0, ErrBadBrowse
	}
	var w where
	w.add("listed = 1")
	w.text(b.Q, "library_artists_fts", "name")
	if b.Genre != "" || b.Mood != "" || b.FromYear > 0 || b.ToYear > 0 {
		var tw where
		tw.years(b.Filter)
		if b.Genre != "" {
			tw.add("library_track_id IN (SELECT library_track_id FROM library_track_genres WHERE genre_key = ?)", b.Genre)
		}
		if b.Mood != "" {
			m, ok := moodByKey(b.Mood)
			if !ok {
				return nil, 0, ErrBadBrowse
			}
			tw.add("library_track_id IN (SELECT library_track_id FROM track_features f WHERE f.error = '' AND " + m.cond + ")")
		}
		w.add("artist_id IN (SELECT artist_id FROM library_tracks"+tw.String()+")", tw.args...)
	}
	docs, total, err := s.browsePage(ctx, "library_artists", w, order, b)
	if err != nil || len(docs) == 0 {
		return []core.Artist{}, total, err
	}
	rows, err := s.q.ListLibraryArtistsByDocs(ctx, docs)
	if err != nil {
		return nil, 0, err
	}
	return inOrder(docs, rows, func(r db.LibraryArtist) int64 { return r.DocID }, artist), total, nil
}

// Genre is one genre of the library.
type Genre struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Tracks     int    `json:"tracks"`
	Albums     int    `json:"albums"`
	CoverArtID string `json:"coverArtId"`
}

// Genres lists the library's genres, the one with the most songs first.
func (s *Service) Genres(ctx context.Context) ([]Genre, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.q.ListBrowseGenres(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Genre, len(rows))
	for i, r := range rows {
		out[i] = Genre{Key: r.GenreKey, Label: r.Label, Tracks: int(r.Tracks), Albums: int(r.Albums), CoverArtID: r.CoverArtID}
	}
	return out, nil
}

// Decade is ten years of the library's music. Decade is the first of them.
type Decade struct {
	Decade     int    `json:"decade"`
	Tracks     int    `json:"tracks"`
	Albums     int    `json:"albums"`
	CoverArtID string `json:"coverArtId"`
}

// Decades lists the decades the library has music from, newest first.
func (s *Service) Decades(ctx context.Context) ([]Decade, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	albums, err := s.q.ListAlbumDecades(ctx)
	if err != nil {
		return nil, err
	}
	tracks, err := s.q.ListTrackDecades(ctx)
	if err != nil {
		return nil, err
	}
	by := map[int]Decade{}
	for _, r := range albums {
		by[int(r.Decade)] = Decade{Decade: int(r.Decade), Albums: int(r.Albums), CoverArtID: r.CoverArtID}
	}
	for _, r := range tracks {
		d := by[int(r.Decade)]
		d.Decade, d.Tracks = int(r.Decade), int(r.Tracks)
		by[d.Decade] = d
	}
	out := make([]Decade, 0, len(by))
	for _, d := range by {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Decade) int { return cmp.Compare(b.Decade, a.Decade) })
	return out, nil
}

// Mood is a group of songs that the audio analysis heard as alike in energy.
type Mood struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Tracks      int    `json:"tracks"`
	CoverArtID  string `json:"coverArtId"`
}

type moodDef struct {
	Mood
	cond string // on track_features f; energy is negative and tempo 0 when unknown
}

// moods split the analyzer's 0 to 1 energy scale in three. They say how a song
// sounds, not what it is about.
var moods = []moodDef{
	{Mood{Key: "calm", Label: "Calm", Description: "Quiet, low-energy songs"}, "(f.energy BETWEEN 0 AND 0.55)"},
	{Mood{Key: "easygoing", Label: "Easygoing", Description: "Songs in the middle, neither quiet nor intense"}, "(f.energy > 0.55 AND f.energy < 0.75)"},
	{Mood{Key: "energetic", Label: "Energetic", Description: "Loud, intense songs at 110 beats a minute or more"}, "(f.energy >= 0.75 AND f.tempo >= 110)"},
}

func moodByKey(key string) (moodDef, bool) {
	for _, m := range moods {
		if m.Key == key {
			return m, true
		}
	}
	return moodDef{}, false
}

// Moods are only offered once the analysis covers enough of the library to
// mean something, and only those with enough songs to play.
const (
	minAnalyzed   = 50
	minAnalyzedIn = 4 // at least one song in this many
	minMoodTracks = 10
)

// moodSetTTL is how long the moods are kept before the library is counted
// again: long enough to page through, short enough to follow the analysis.
const moodSetTTL = 10 * time.Minute

// moodSet is what the analysis says about the whole library. Working it out
// reads every analyzed song, so it is kept for a while.
type moodSet struct {
	seq    int64
	at     time.Time
	list   []Mood
	albums map[string]string // mood key to its albums' doc ids, a JSON array
}

func (s *Service) moodSet(ctx context.Context) (*moodSet, error) {
	s.moodsMu.Lock()
	defer s.moodsMu.Unlock()
	st, err := s.q.GetLibraryIndexState(ctx)
	if err != nil {
		return nil, err
	}
	if m := s.moods; m != nil && m.seq == st.Seq && s.now().Sub(m.at) < moodSetTTL {
		return m, nil
	}
	total, err := s.q.CountLibraryTracks(ctx)
	if err != nil {
		return nil, err
	}
	var sums strings.Builder
	for _, m := range moods {
		sums.WriteString(", SUM(" + m.cond + ")")
	}
	// Newest album first, so the first one found pictures the mood.
	rows, err := s.sqldb.QueryContext(ctx, `SELECT COALESCE(a.doc_id, 0), COALESCE(a.cover_art_id, ''), n.* FROM (
			SELECT t.album_id, COUNT(*)`+sums.String()+`
			FROM track_features f JOIN library_tracks t ON t.library_track_id = f.library_track_id
			WHERE f.error = '' AND f.energy >= 0 GROUP BY t.album_id
		) n LEFT JOIN library_albums a ON a.album_id = n.album_id
		ORDER BY a.added_at DESC, a.album_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	known := 0
	list := make([]Mood, len(moods))
	docs := make([][]int64, len(moods))
	for i, m := range moods {
		list[i], docs[i] = m.Mood, []int64{}
	}
	for rows.Next() {
		var doc int64
		var cover, id string
		var songs int
		fits := make([]int, len(moods))
		dest := []any{&doc, &cover, &id, &songs}
		for i := range fits {
			dest = append(dest, &fits[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		known += songs
		for i, n := range fits {
			list[i].Tracks += n
			// An album has a mood when at least half of its songs do.
			if doc > 0 && n*2 >= songs {
				docs[i] = append(docs[i], doc)
				if list[i].CoverArtID == "" {
					list[i].CoverArtID = cover
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	set := &moodSet{seq: st.Seq, at: s.now(), list: []Mood{}, albums: map[string]string{}}
	enough := known >= minAnalyzed && int64(known)*minAnalyzedIn >= total
	for i, m := range list {
		if enough && m.Tracks >= minMoodTracks {
			set.list = append(set.list, m)
		}
		ids, err := json.Marshal(docs[i])
		if err != nil {
			return nil, err
		}
		set.albums[m.Key] = string(ids)
	}
	s.moods = set
	return set, nil
}

// Moods lists the moods the library has songs for. It is empty without audio
// analysis.
func (s *Service) Moods(ctx context.Context) ([]Mood, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	set, err := s.moodSet(ctx)
	if err != nil {
		return nil, err
	}
	return set.list, nil
}
