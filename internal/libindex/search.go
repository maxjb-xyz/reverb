package libindex

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Page sizes of a search, per kind of result. The default is what Subsonic
// servers return when not told otherwise.
const (
	DefaultSearchLimit = 20
	MaxSearchLimit     = 100
)

const (
	// maxCandidates bounds how many rows of a kind one lookup may rank. Paging
	// ends there; it is the same for every page, so pages line up.
	maxCandidates = 500
	// fuzzyBelow: with fewer real matches than this, near misses are added.
	fuzzyBelow = 5
	// maxCorrections bounds the words one mistyped word may stand for.
	maxCorrections = 24
)

// queryWord is one word typed by the user. last: it may still be unfinished.
type queryWord struct {
	word
	last bool
}

// forms lists the ways the word can be met: all its parts, or the joined form.
func (w queryWord) forms() [][]string {
	if w.joined == "" {
		return [][]string{w.parts}
	}
	return [][]string{w.parts, {w.joined}}
}

func parseQuery(q string) []queryWord {
	if utf8.RuneCountInString(q) > maxQueryRunes {
		q = string([]rune(q)[:maxQueryRunes])
	}
	var out []queryWord
	n := 0
	for _, w := range foldText(q) {
		n += len(w.parts)
		if len(out) > 0 && n > maxQueryWords {
			break
		}
		if len(w.parts) > maxQueryWords {
			w.parts = w.parts[:maxQueryWords]
		}
		for i, p := range w.parts {
			w.parts[i] = clip(p)
		}
		w.joined = clip(w.joined)
		out = append(out, queryWord{word: w})
	}
	if len(out) > 0 {
		out[len(out)-1].last = true
	}
	return out
}

func clip(s string) string {
	if utf8.RuneCountInString(s) > maxTokenRunes {
		return string([]rune(s)[:maxTokenRunes])
	}
	return s
}

// ftsQuery builds the FTS5 expression. Tokens come out of foldText, so they
// hold only letters, digits and marks, and each is quoted: nothing a user
// types is ever read as FTS5 syntax. fixes adds corrected words for a token.
func ftsQuery(words []queryWord, fixes map[string][]string) string {
	all := make([]string, len(words))
	for i, w := range words {
		var forms []string
		for _, form := range w.forms() {
			parts := make([]string, len(form))
			for j, tok := range form {
				parts[j] = `"` + tok + `"*`
				for _, fix := range fixes[tok] {
					parts[j] += ` OR "` + fix + `"`
				}
				parts[j] = "(" + parts[j] + ")"
			}
			forms = append(forms, strings.Join(parts, " AND "))
		}
		all[i] = "((" + strings.Join(forms, ") OR (") + "))"
	}
	return strings.Join(all, " AND ")
}

// The three lookups. ORDER BY rank would score every match of a short prefix,
// so it is left to queries that are selective enough (see broad).
const (
	findTracks  = `SELECT rowid FROM library_tracks_fts WHERE library_tracks_fts MATCH ?`
	findAlbums  = `SELECT rowid FROM library_albums_fts WHERE library_albums_fts MATCH ?`
	findArtists = `SELECT rowid FROM library_artists_fts WHERE library_artists_fts MATCH ?`

	rankTracks  = ` AND rank MATCH 'bm25(10.0, 5.0, 2.0)' ORDER BY rank, rowid LIMIT ?`
	rankAlbums  = ` AND rank MATCH 'bm25(10.0, 4.0)' ORDER BY rank, rowid LIMIT ?`
	rankArtists = ` ORDER BY rank, rowid LIMIT ?`
	unranked    = ` ORDER BY rowid LIMIT ?`
)

// broad reports a query so short that it matches a large part of a library.
func broad(words []queryWord) bool {
	for _, w := range words {
		for _, p := range w.parts {
			if utf8.RuneCountInString(p) > 2 {
				return false
			}
		}
	}
	return true
}

// Search finds tracks, albums and artists in the index, best first. types
// limits the kinds looked for (none: all); limit and offset apply to each.
// ok is false when the index can't answer: it isn't complete, it is of
// another library, or the query has nothing searchable in it.
func (s *Service) Search(ctx context.Context, q string, types []core.EntityType, limit, offset int) (res core.SearchResults, ok bool, err error) {
	res = core.SearchResults{Tracks: []core.Track{}, Albums: []core.Album{}, Artists: []core.Artist{}}
	words := parseQuery(q)
	if len(words) == 0 {
		return res, false, nil
	}
	st, err := s.q.GetLibraryIndexState(ctx)
	if err != nil {
		return res, false, err
	}
	if st.Complete == 0 || st.Backend != s.backend() {
		return res, false, nil
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	limit, offset = min(limit, MaxSearchLimit), max(offset, 0)

	want := func(t core.EntityType) bool { return len(types) == 0 || slices.Contains(types, t) }
	m := newMatcher(q, words)
	kinds := []*kind{}
	var tracks, albums, artists *kind
	if want(core.EntityTrack) {
		tracks = &kind{find: findTracks, rank: rankTracks, byKey: func(p db.ListLibraryTrackDocsByKeyParams) ([]int64, error) {
			return s.q.ListLibraryTrackDocsByKey(ctx, p)
		}}
		kinds = append(kinds, tracks)
	}
	if want(core.EntityAlbum) {
		albums = &kind{find: findAlbums, rank: rankAlbums, byKey: func(p db.ListLibraryTrackDocsByKeyParams) ([]int64, error) {
			return s.q.ListLibraryAlbumDocsByKey(ctx, db.ListLibraryAlbumDocsByKeyParams(p))
		}}
		kinds = append(kinds, albums)
	}
	if want(core.EntityArtist) {
		artists = &kind{find: findArtists, rank: rankArtists, byKey: func(p db.ListLibraryTrackDocsByKeyParams) ([]int64, error) {
			return s.q.ListLibraryArtistDocsByKey(ctx, db.ListLibraryArtistDocsByKeyParams(p))
		}}
		kinds = append(kinds, artists)
	}

	order := unranked
	total := 0
	match := ftsQuery(words, nil)
	for _, k := range kinds {
		if k.docs, err = k.byKey(db.ListLibraryTrackDocsByKeyParams{Key: m.key, Upper: m.key + string(utf8.MaxRune), Max: maxCandidates}); err != nil {
			return res, false, err
		}
		if !broad(words) {
			order = k.rank
		}
		if err := s.lookup(ctx, k, order, match); err != nil {
			return res, false, err
		}
		total += len(k.docs)
	}
	if total < fuzzyBelow {
		fixes, err := s.corrections(ctx, st, words)
		if err != nil {
			return res, false, err
		}
		if len(fixes) > 0 {
			match := ftsQuery(words, fixes)
			for _, k := range kinds {
				if err := s.lookup(ctx, k, k.rank, match); err != nil {
					return res, false, err
				}
			}
		}
	}

	if tracks != nil && len(tracks.docs) > 0 {
		rows, err := s.q.ListLibraryTracksByDocs(ctx, tracks.docs)
		if err != nil {
			return res, false, err
		}
		for _, r := range page(rows, limit, offset, func(r db.LibraryTrack) hit {
			artist := r.Artist
			if r.AlbumArtist != "" && r.AlbumArtist != r.Artist {
				artist += " " + r.AlbumArtist
			}
			return m.score(r.LibraryTrackID, r.Title, artist, r.Album)
		}) {
			res.Tracks = append(res.Tracks, Track(r))
		}
	}
	if albums != nil && len(albums.docs) > 0 {
		rows, err := s.q.ListLibraryAlbumsByDocs(ctx, albums.docs)
		if err != nil {
			return res, false, err
		}
		for _, r := range page(rows, limit, offset, func(r db.LibraryAlbum) hit { return m.score(r.AlbumID, r.Name, r.Artist) }) {
			res.Albums = append(res.Albums, core.Album{
				ID: r.AlbumID, Name: r.Name, ArtistID: r.ArtistID, Artist: r.Artist, CoverArtID: r.CoverArtID,
				Year: int(r.Year), SongCount: int(r.SongCount), DurationMs: int(r.DurationMs),
			})
		}
	}
	if artists != nil && len(artists.docs) > 0 {
		rows, err := s.q.ListLibraryArtistsByDocs(ctx, artists.docs)
		if err != nil {
			return res, false, err
		}
		for _, r := range page(rows, limit, offset, func(r db.LibraryArtist) hit { return m.score(r.ArtistID, r.Name) }) {
			res.Artists = append(res.Artists, core.Artist{ID: r.ArtistID, Name: r.Name, CoverArtID: r.CoverArtID, AlbumCount: int(r.AlbumCount)})
		}
	}
	return res, true, nil
}

// kind is the lookup state for one kind of result.
type kind struct {
	find, rank string
	byKey      func(db.ListLibraryTrackDocsByKeyParams) ([]int64, error)
	docs       []int64
}

// lookup adds the rows an FTS expression matches to k.docs.
func (s *Service) lookup(ctx context.Context, k *kind, order, match string) error {
	rows, err := s.sqldb.QueryContext(ctx, k.find+order, match, maxCandidates)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	have := make(map[int64]struct{}, len(k.docs))
	for _, d := range k.docs {
		have[d] = struct{}{}
	}
	for rows.Next() {
		var d int64
		if err := rows.Scan(&d); err != nil {
			return err
		}
		if _, dup := have[d]; !dup {
			k.docs = append(k.docs, d)
		}
	}
	return rows.Err()
}

// hit is how well a row matched; lower scores are better.
type hit struct {
	score   float64
	key, id string
	ok      bool
}

func page[T any](rows []T, limit, offset int, score func(T) hit) []T {
	type scored struct {
		hit
		row T
	}
	list := make([]scored, 0, len(rows))
	for _, r := range rows {
		if h := score(r); h.ok {
			list = append(list, scored{h, r})
		}
	}
	slices.SortFunc(list, func(a, b scored) int {
		return cmp.Or(cmp.Compare(a.score, b.score), cmp.Compare(a.key, b.key), cmp.Compare(a.id, b.id))
	})
	if offset >= len(list) {
		return nil
	}
	list = list[offset:min(offset+limit, len(list))]
	out := make([]T, len(list))
	for i, l := range list {
		out[i] = l.row
	}
	return out
}

// matcher scores rows against one query.
type matcher struct {
	words     []queryWord
	key, bare string // the query as a searchKey; bare without a leading article
}

func newMatcher(q string, words []queryWord) *matcher {
	var b strings.Builder
	for _, w := range words {
		for _, p := range w.parts {
			b.WriteString(p)
		}
	}
	m := &matcher{words: words, key: b.String()}
	m.bare = m.key
	if len(words) > 1 && isArticle(words[0].word) {
		m.bare = strings.TrimPrefix(m.key, words[0].parts[0])
	}
	return m
}

func isArticle(w word) bool {
	return len(w.parts) == 1 && (w.parts[0] == "the" || w.parts[0] == "a" || w.parts[0] == "an")
}

// Costs of one query word. A corrected word costs more than any other way of
// matching can add up to, so real matches always come first.
const (
	costPrefix   = 1.0
	costTyping   = 0.5 // the last word is expected to be unfinished
	costField    = 1.5 // per step away from the name: artist, then album
	costTypo     = 1000.0
	bonusExact   = 10.0
	bonusStart   = 4.0
	costExtra    = 0.1 // per word of the name the query didn't mention
	maxExtraCost = 1.0
)

// score rates a row by its name (a title, album or artist name) and the
// fields after it.
func (m *matcher) score(id, name string, context ...string) hit {
	nameWords := foldText(name)
	fields := [][]string{tokens(nameWords)}
	for _, c := range context {
		fields = append(fields, tokens(foldText(c)))
	}
	total := 0.0
	inName, whole := false, true
	for _, w := range m.words {
		best := -1.0
		for _, form := range w.forms() {
			sum, ok := 0.0, true
			for _, tok := range form {
				c, field := tokenCost(tok, w.last, fields)
				if c < 0 {
					ok = false
					break
				}
				inName = inName || field == 0
				sum += c
			}
			if ok && (best < 0 || sum < best) {
				best = sum
			}
		}
		if best < 0 {
			whole = false // it can still match by its key, e.g. "daftpunk"
			continue
		}
		total += best
	}
	var kb strings.Builder
	for _, w := range nameWords {
		for _, p := range w.parts {
			kb.WriteString(p)
		}
	}
	key := kb.String()
	bare := key
	if len(nameWords) > 1 && isArticle(nameWords[0]) {
		bare = strings.TrimPrefix(key, nameWords[0].parts[0])
	}
	switch {
	case key == m.key || bare == m.bare:
		total, whole = -bonusExact, true
	case strings.HasPrefix(key, m.key) || strings.HasPrefix(bare, m.bare):
		total, whole = min(total, costPrefix)-bonusStart, true
	}
	if inName {
		if extra := len(fields[0]) - len(m.words); extra > 0 {
			total += min(float64(extra)*costExtra, maxExtraCost)
		}
	}
	return hit{score: total, key: key, id: id, ok: whole}
}

// tokenCost is the cheapest way a query token matches any field (-1: none),
// and the field it matched in.
func tokenCost(tok string, last bool, fields [][]string) (float64, int) {
	best, at := -1.0, 0
	for i, f := range fields {
		for _, t := range f {
			c := -1.0
			switch {
			case t == tok:
				c = 0
			case strings.HasPrefix(t, tok):
				if c = costPrefix; last {
					c = costTyping
				}
			default:
				if d := typos(tok, t, last); d > 0 {
					c = costTypo * float64(d)
				}
			}
			if c < 0 {
				continue
			}
			if c += float64(i) * costField; best < 0 || c < best {
				best, at = c, i
			}
		}
	}
	return best, at
}

// typoBudget is how many slips a word of n letters may contain.
func typoBudget(n int) int {
	switch {
	case n < 4:
		return 0
	case n < 8:
		return 1
	}
	return 2
}

// typos counts the slips (a wrong, missing, extra or swapped letter) between a
// typed word and a real one, or returns -1 when there are more than its
// length allows. unfinished also accepts the start of a longer word.
func typos(typed, real string, unfinished bool) int {
	n := utf8.RuneCountInString(typed)
	budget := typoBudget(n)
	if budget == 0 || isNumber(typed) {
		return -1
	}
	unfinished = unfinished && n >= 5
	m := utf8.RuneCountInString(real)
	if m < n-budget || (m > n+budget && !unfinished) {
		return -1
	}
	a, b := []rune(typed), []rune(real)
	if len(b) > n+budget {
		b = b[:n+budget]
	}
	return editDistance(a, b, budget, unfinished)
}

// editDistance is the optimal string alignment distance, or -1 above budget.
// With prefix it is the distance to the closest start of b.
func editDistance(a, b []rune, budget int, prefix bool) int {
	var bufs [3][maxTokenRunes + 3]int
	if len(b)+1 > len(bufs[0]) || len(a) > maxTokenRunes {
		return -1
	}
	prev2, prev, row := bufs[0][:len(b)+1], bufs[1][:len(b)+1], bufs[2][:len(b)+1]
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row[0] = i
		low := i
		for j := 1; j <= len(b); j++ {
			d := prev[j-1]
			if a[i-1] != b[j-1] {
				d++
			}
			d = min(d, prev[j]+1, row[j-1]+1)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d = min(d, prev2[j-2]+1)
			}
			row[j] = d
			low = min(low, d)
		}
		if low > budget {
			return -1
		}
		prev2, prev, row = prev, row, prev2
	}
	d := prev[len(b)]
	if prefix {
		d = slices.Min(prev)
	}
	if d > budget {
		return -1
	}
	return d
}

func isNumber(s string) bool {
	for _, r := range s {
		if !unicode.IsNumber(r) {
			return false
		}
	}
	return true
}

// vocabulary is every distinct word in the track index.
type vocabulary struct {
	generation string
	seq        int64
	words      []vocabWord
}

type vocabWord struct {
	text string
	docs int64
}

// vocabulary returns the word list, re-read when the index has changed.
func (s *Service) vocabulary(ctx context.Context, st db.LibraryIndexState) ([]vocabWord, error) {
	s.wordsMu.Lock()
	defer s.wordsMu.Unlock()
	if v := s.words; v != nil && v.generation == st.Generation && v.seq == st.Seq {
		return v.words, nil
	}
	rows, err := s.sqldb.QueryContext(ctx, `SELECT term, doc FROM library_words`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	v := &vocabulary{generation: st.Generation, seq: st.Seq}
	for rows.Next() {
		var w vocabWord
		if err := rows.Scan(&w.text, &w.docs); err != nil {
			return nil, err
		}
		if len(w.text) >= 3 {
			v.words = append(v.words, w)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.words = v
	return v.words, nil
}

// corrections maps each query token to the library's words closest to it.
func (s *Service) corrections(ctx context.Context, st db.LibraryIndexState, words []queryWord) (map[string][]string, error) {
	fixes := map[string][]string{}
	for _, w := range words {
		for _, form := range w.forms() {
			for _, tok := range form {
				if fixes[tok] != nil || typoBudget(utf8.RuneCountInString(tok)) == 0 || isNumber(tok) {
					continue
				}
				vocab, err := s.vocabulary(ctx, st)
				if err != nil {
					return nil, err
				}
				type near struct {
					vocabWord
					dist int
				}
				var found []near
				for _, v := range vocab {
					if d := typos(tok, v.text, w.last); d > 0 {
						found = append(found, near{v, d})
					}
				}
				slices.SortFunc(found, func(a, b near) int {
					return cmp.Or(cmp.Compare(a.dist, b.dist), cmp.Compare(b.docs, a.docs), cmp.Compare(a.text, b.text))
				})
				for _, f := range found[:min(len(found), maxCorrections)] {
					fixes[tok] = append(fixes[tok], f.text)
				}
			}
		}
	}
	return fixes, nil
}
