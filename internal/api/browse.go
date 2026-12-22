package api

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
)

// Browsing the library in pages. Bodies stay plain arrays, as before paging
// existed; what a page needs besides its rows travels in headers.
const (
	// headerTotal is how many rows the whole list has. Left out when only the
	// library server knows; then a page shorter than its limit is the last.
	headerTotal = "X-Total-Count"
	// headerSource says who answered: index, or library while there is no
	// complete index yet.
	headerSource = "X-Library-Source"
)

// maxAdapterAlbums bounds how many albums the fallback sorts or filters itself.
const maxAdapterAlbums = 20_000

const albumPageMax = 500 // the most a Subsonic server returns at once

var browseParams = []string{"sort", "order", "q", "genre", "mood", "decade", "year", "limit"}

// wantsBrowse reports whether a request asks for more than the original
// type/size list, which keeps its behaviour.
func wantsBrowse(v url.Values, more ...string) bool {
	return slices.ContainsFunc(append(more, browseParams...), v.Has)
}

// parseBrowse reads the paging, sorting and filter parameters. def is the
// default sort.
func parseBrowse(v url.Values, def string) (libindex.Browse, error) {
	b := libindex.Browse{
		Filter: libindex.Filter{Q: strings.TrimSpace(v.Get("q")), Genre: v.Get("genre"), Mood: v.Get("mood")},
		Sort:   cmp.Or(v.Get("sort"), def),
	}
	switch v.Get("order") {
	case "":
		b.Desc = b.Sort == libindex.SortAdded || b.Sort == libindex.SortYear
	case "asc":
	case "desc":
		b.Desc = true
	default:
		return b, errors.New("order must be asc or desc")
	}
	for _, p := range []struct {
		name string
		to   *int
	}{{"limit", &b.Limit}, {"offset", &b.Offset}} {
		if s := v.Get(p.name); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 {
				return b, errors.New(p.name + " must be a number")
			}
			*p.to = n
		}
	}
	if b.Limit == 0 {
		b.Limit = libindex.DefaultBrowseLimit
	}
	b.Limit = min(b.Limit, libindex.MaxBrowseLimit)
	if s := v.Get("decade"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1000 || n > 9990 || n%10 != 0 {
			return b, errors.New("decade must be its first year, such as 1990")
		}
		b.FromYear, b.ToYear = n, n+9
	}
	if s := v.Get("year"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 9999 {
			return b, errors.New("year must be a year")
		}
		if b.FromYear > 0 && (n < b.FromYear || n > b.ToYear) {
			return b, errors.New("year is not in that decade")
		}
		b.FromYear, b.ToYear = n, n
	}
	return b, nil
}

// serveBrowse answers one list: from the index when it is complete, else from
// the library itself. fallback returns ErrNotIndexed for what only the index
// can do, and total -1 when it doesn't know the length.
func serveBrowse[T any](s *Server, w http.ResponseWriter, r *http.Request, def string,
	index func(*libindex.Service, context.Context, libindex.Browse) ([]T, int, error),
	fallback func(context.Context, library.LibraryAdapter, libindex.Browse) ([]T, int, error),
) {
	lib, ok := s.libraryReady(w)
	if !ok {
		return
	}
	b, err := parseBrowse(r.URL.Query(), def)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ctx := r.Context()
	source := "index"
	var rows []T
	var total int
	err = libindex.ErrNotIndexed
	if s.deps.LibIndex != nil {
		rows, total, err = index(s.deps.LibIndex, ctx, b)
		if err != nil && !errors.Is(err, libindex.ErrNotIndexed) && !errors.Is(err, libindex.ErrBadBrowse) && ctx.Err() == nil {
			log.Printf("library browse: index: %v", err)
		}
	}
	if err != nil && !errors.Is(err, libindex.ErrBadBrowse) {
		source = "library"
		rows, total, err = fallback(ctx, lib, b)
	}
	switch {
	case errors.Is(err, libindex.ErrBadBrowse):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, libindex.ErrNotIndexed):
		writeNotIndexed(w)
	case err != nil:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	default:
		if total >= 0 {
			w.Header().Set(headerTotal, strconv.Itoa(total))
		}
		w.Header().Set(headerSource, source)
		if rows == nil {
			rows = []T{}
		}
		writeJSON(w, http.StatusOK, rows)
	}
}

func writeNotIndexed(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": libindex.ErrNotIndexed.Error()})
}

func (s *Server) browseAlbums(w http.ResponseWriter, r *http.Request) {
	serveBrowse(s, w, r, libindex.SortAdded, (*libindex.Service).BrowseAlbums, albumsFromLibrary)
}

func (s *Server) browseArtists(w http.ResponseWriter, r *http.Request) {
	serveBrowse(s, w, r, libindex.SortTitle, (*libindex.Service).BrowseArtists, artistsFromLibrary)
}

// handleLibraryTracks serves GET /api/v1/library/tracks: every song of the
// library in pages.
func (s *Server) handleLibraryTracks(w http.ResponseWriter, r *http.Request) {
	serveBrowse(s, w, r, libindex.SortTitle, (*libindex.Service).BrowseTracks, tracksFromLibrary)
}

// albumsFromLibrary pages the server's own list where that gives the asked
// order. Otherwise it reads all albums and sorts and filters them here.
func albumsFromLibrary(ctx context.Context, lib library.LibraryAdapter, b libindex.Browse) ([]core.Album, int, error) {
	pager, ok := lib.(library.AlbumPager)
	if !ok || b.Genre != "" || b.Mood != "" {
		return nil, 0, libindex.ErrNotIndexed
	}
	if b.Q == "" {
		p := library.AlbumPage{Limit: b.Limit, Offset: b.Offset}
		switch {
		case b.Sort == libindex.SortYear && b.FromYear > 0:
			p.Order, p.FromYear, p.ToYear = "byYear", b.FromYear, b.ToYear
			if b.Desc {
				p.FromYear, p.ToYear = b.ToYear, b.FromYear
			}
		case b.FromYear > 0:
		case b.Sort == libindex.SortAdded && b.Desc:
			p.Order = "newest"
		case b.Sort == libindex.SortTitle && !b.Desc:
			p.Order = "alphabeticalByName"
		case b.Sort == libindex.SortArtist && !b.Desc:
			p.Order = "alphabeticalByArtist"
		}
		if p.Order != "" {
			rows, err := pager.GetAlbumsPage(ctx, p)
			return rows, -1, err
		}
	}
	var all []core.Album
	for len(all) < maxAdapterAlbums {
		rows, err := pager.GetAlbumsPage(ctx, library.AlbumPage{Order: "newest", Limit: albumPageMax, Offset: len(all)})
		if err != nil {
			return nil, 0, err
		}
		all = append(all, rows...)
		if len(rows) < albumPageMax {
			break
		}
	}
	all = slices.DeleteFunc(all, func(a core.Album) bool {
		return (b.FromYear > 0 && (a.Year < b.FromYear || a.Year > b.ToYear)) || !hasText(b.Q, a.Name, a.Artist)
	})
	if err := sortAlbums(all, b); err != nil {
		return nil, 0, err
	}
	return pageOf(all, b.Limit, b.Offset), len(all), nil
}

// sortAlbums sorts albums that come newest first.
func sortAlbums(all []core.Album, b libindex.Browse) error {
	var key func(x, y core.Album) int
	title := func(x, y core.Album) int { return cmp.Compare(libindex.SortKey(x.Name), libindex.SortKey(y.Name)) }
	artist := func(x, y core.Album) int {
		return cmp.Compare(libindex.SortKey(x.Artist), libindex.SortKey(y.Artist))
	}
	var then []func(x, y core.Album) int
	switch b.Sort {
	case libindex.SortAdded:
		if !b.Desc {
			slices.Reverse(all)
		}
		return nil
	case libindex.SortTitle:
		key, then = title, append(then, artist)
	case libindex.SortArtist:
		key, then = artist, append(then, title)
	case libindex.SortYear:
		key, then = func(x, y core.Album) int { return cmp.Compare(x.Year, y.Year) }, append(then, artist, title)
	case libindex.SortRandom:
		return libindex.ErrNotIndexed
	default:
		return libindex.ErrBadBrowse
	}
	slices.SortStableFunc(all, func(x, y core.Album) int {
		if b.Sort == libindex.SortYear && (x.Year == 0) != (y.Year == 0) {
			return cmp.Compare(y.Year, x.Year) // unknown years last, both ways
		}
		c := key(x, y)
		if b.Desc {
			c = -c
		}
		for _, f := range then {
			c = cmp.Or(c, f(x, y))
		}
		return cmp.Or(c, cmp.Compare(x.ID, y.ID))
	})
	return nil
}

func hasText(q string, fields ...string) bool {
	q = strings.ToLower(q)
	return slices.ContainsFunc(fields, func(f string) bool { return strings.Contains(strings.ToLower(f), q) })
}

func artistsFromLibrary(ctx context.Context, lib library.LibraryAdapter, b libindex.Browse) ([]core.Artist, int, error) {
	br, ok := lib.(artistBrowser)
	if !ok || b.Genre != "" || b.Mood != "" || b.FromYear > 0 {
		return nil, 0, libindex.ErrNotIndexed
	}
	switch b.Sort {
	case libindex.SortTitle, libindex.SortArtist:
	case libindex.SortAdded, libindex.SortRandom:
		return nil, 0, libindex.ErrNotIndexed
	default:
		return nil, 0, libindex.ErrBadBrowse
	}
	all, err := br.GetArtistsBrowse(ctx)
	if err != nil {
		return nil, 0, err
	}
	all = slices.DeleteFunc(slices.Clone(all), func(a core.Artist) bool { return !hasText(b.Q, a.Name) })
	slices.SortStableFunc(all, func(x, y core.Artist) int {
		c := cmp.Compare(libindex.SortKey(x.Name), libindex.SortKey(y.Name))
		if b.Desc {
			c = -c
		}
		return cmp.Or(c, cmp.Compare(x.ID, y.ID))
	})
	return pageOf(all, b.Limit, b.Offset), len(all), nil
}

// tracksFromLibrary pages songs through the server's search, in the server's
// own order: Subsonic can't sort songs.
func tracksFromLibrary(ctx context.Context, lib library.LibraryAdapter, b libindex.Browse) ([]core.Track, int, error) {
	p, ok := lib.(library.PagedSearcher)
	if !ok || b.Genre != "" || b.Mood != "" || b.FromYear > 0 || b.Sort == libindex.SortRandom {
		return nil, 0, libindex.ErrNotIndexed
	}
	q := b.Q
	if q == "" {
		q = `""` // what Subsonic servers read as "everything"
	}
	res, err := p.SearchPage(ctx, q, []core.EntityType{core.EntityTrack}, b.Limit, b.Offset)
	return res.Tracks, -1, err
}

// serveGroups answers one list of browse groups under its name.
func serveGroups[T any](s *Server, w http.ResponseWriter, r *http.Request, name string, list func(*libindex.Service, context.Context) ([]T, error)) {
	if s.deps.LibIndex == nil {
		writeJSON(w, http.StatusServiceUnavailable, errIndexUnavailable)
		return
	}
	rows, err := list(s.deps.LibIndex, r.Context())
	switch {
	case errors.Is(err, libindex.ErrNotIndexed):
		writeNotIndexed(w)
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string][]T{name: rows})
	}
}

// handleLibraryGenres serves GET /api/v1/library/genres.
func (s *Server) handleLibraryGenres(w http.ResponseWriter, r *http.Request) {
	serveGroups(s, w, r, "genres", (*libindex.Service).Genres)
}

// handleLibraryDecades serves GET /api/v1/library/decades.
func (s *Server) handleLibraryDecades(w http.ResponseWriter, r *http.Request) {
	serveGroups(s, w, r, "decades", (*libindex.Service).Decades)
}

// handleLibraryMoods serves GET /api/v1/library/moods.
func (s *Server) handleLibraryMoods(w http.ResponseWriter, r *http.Request) {
	serveGroups(s, w, r, "moods", (*libindex.Service).Moods)
}
