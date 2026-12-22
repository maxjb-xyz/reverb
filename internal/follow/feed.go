package follow

import (
	"context"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/coverage"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Release is a recent release by an artist the user follows.
type Release struct {
	Source      string `json:"source"`
	ExternalID  string `json:"externalId"`
	Name        string `json:"name"`
	Artist      string `json:"artist"`
	ArtistID    string `json:"artistId"` // the followed artist
	CoverURL    string `json:"coverUrl,omitempty"`
	Kind        string `json:"kind"` // album | single
	ReleaseDate string `json:"releaseDate"`
	// State is how much of it the library has: full, partial or none. It is
	// judged by title from the local index, without asking the source.
	State          core.CoverageState `json:"state"`
	OwnedCount     int                `json:"ownedCount"`
	TotalTracks    int                `json:"totalTracks"` // 0 when the source doesn't say
	LibraryAlbumID string             `json:"libraryAlbumId,omitempty"`
}

// sameRelease reports whether two rows of one artist are the same release: one
// title of one kind, one entry whose source changed its mind about the kind, or
// two sources that only disagree about it. Kinds aside, days apart it may be a
// single and the album named after it, and a source that lists both means both.
func sameRelease(a, b db.ArtistRelease) bool {
	if a.TitleKey != b.TitleKey {
		return false
	}
	if a.Kind == b.Kind {
		return true
	}
	if a.Source == b.Source && a.ExternalID != b.ExternalID {
		return false
	}
	x, errX := time.Parse(time.DateOnly, a.ReleaseDate)
	y, errY := time.Parse(time.DateOnly, b.ReleaseDate)
	return errX == nil && errY == nil && x.Sub(y).Abs() <= 7*24*time.Hour
}

type releaseTitle struct{ artist, source, title string }

// listsBoth finds the titles a source lists both as a single and as an album.
// It tells the two apart, so neither is another source's odd label for the other.
func listsBoth(rows []db.ArtistRelease) map[releaseTitle]bool {
	first := map[releaseTitle]db.ArtistRelease{}
	both := map[releaseTitle]bool{}
	for _, r := range rows {
		k := releaseTitle{r.ArtistID, r.Source, r.TitleKey}
		if f, ok := first[k]; !ok {
			first[k] = r
		} else if f.Kind != r.Kind && f.ExternalID != r.ExternalID {
			both[k] = true
		}
	}
	return both
}

// NewReleases returns what the artists userID follows released lately, newest
// first, at most limit.
func (s *Service) NewReleases(ctx context.Context, userID string, limit int) ([]Release, error) {
	now := s.now().UTC()
	rows, err := s.q.ListReleasesForUser(ctx, db.ListReleasesForUserParams{
		UserID: userID, Since: now.Add(-s.opt.FeedWindow).Format(time.DateOnly), Until: now.Format(time.DateOnly),
		Max: int64(limit) * 4, // sources overlap
	})
	if err != nil {
		return nil, err
	}
	rank := map[string]int{}
	for i, src := range s.sources() {
		rank[src.Name()] = i
	}
	type entry struct {
		row         db.ArtistRelease
		artist, key string
	}
	all := make([]db.ArtistRelease, len(rows))
	for i, r := range rows {
		all[i] = db.ArtistRelease{ArtistID: r.ArtistID, Source: r.Source, Kind: r.Kind, TitleKey: r.TitleKey, ExternalID: r.ExternalID}
	}
	both := listsBoth(all)
	var picked []entry
next:
	for _, r := range rows {
		if _, ok := rank[r.Source]; !ok {
			continue // its album page wouldn't open
		}
		e := entry{artist: r.ArtistName, key: r.ArtistKey, row: db.ArtistRelease{
			ArtistID: r.ArtistID, Source: r.Source, Kind: r.Kind, TitleKey: r.TitleKey, ExternalID: r.ExternalID, Name: r.Name,
			CoverUrl: r.CoverUrl, ReleaseDate: r.ReleaseDate, TotalTracks: r.TotalTracks, State: r.State, FirstSeenAt: r.FirstSeenAt,
		}}
		// The same kind first: next to a single and an album of one name, another
		// source's album is that album.
		for _, sameKind := range []bool{true, false} {
			if !sameKind && both[releaseTitle{r.ArtistID, r.Source, r.TitleKey}] {
				break
			}
			for i, p := range picked {
				if p.row.ArtistID == r.ArtistID && (p.row.Kind == r.Kind) == sameKind && sameRelease(p.row, e.row) {
					if rank[r.Source] < rank[p.row.Source] {
						picked[i] = e
					}
					continue next
				}
			}
		}
		picked = append(picked, e)
	}
	if len(picked) > limit {
		picked = picked[:limit]
	}
	keys := make([]string, 0, len(picked))
	seen := map[string]bool{}
	for _, e := range picked {
		if !seen[e.key] {
			seen[e.key] = true
			keys = append(keys, e.key)
		}
	}
	own, err := s.owned(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make([]Release, 0, len(picked))
	for _, e := range picked {
		r := Release{
			Source: e.row.Source, ExternalID: e.row.ExternalID, Name: e.row.Name, Artist: e.artist, ArtistID: e.row.ArtistID,
			CoverURL: e.row.CoverUrl, Kind: e.row.Kind, ReleaseDate: e.row.ReleaseDate,
			State: core.CoverageNone, TotalTracks: int(e.row.TotalTracks),
		}
		o, ok := own.albums[e.key+"\x00"+e.row.TitleKey]
		if !ok && r.Kind == "single" {
			// The song may be on an album instead.
			o, ok = own.songs[e.key+"\x00"+e.row.TitleKey]
		}
		if ok {
			r.State, r.OwnedCount, r.LibraryAlbumID = core.CoverageFull, o.tracks, o.albumID
			if r.TotalTracks > 0 {
				r.OwnedCount = min(o.tracks, r.TotalTracks)
				if r.OwnedCount < r.TotalTracks {
					r.State = core.CoveragePartial
				}
			}
		}
		out = append(out, r)
	}
	return out, nil
}

type ownedRelease struct {
	albumID string
	tracks  int
}

// ownership is what the library has of some artists, by artist key and title.
type ownership struct{ albums, songs map[string]ownedRelease }

func (s *Service) owned(ctx context.Context, keys []string) (ownership, error) {
	out := ownership{albums: map[string]ownedRelease{}, songs: map[string]ownedRelease{}}
	if len(keys) == 0 {
		return out, nil
	}
	tracks, err := s.q.ListLibraryTracksByArtistKeys(ctx, keys)
	if err != nil {
		return out, err
	}
	perAlbum := map[string]int{}
	for _, t := range tracks {
		perAlbum[t.AlbumID]++
	}
	ids := make([]string, 0, len(perAlbum))
	for id := range perAlbum {
		if id != "" {
			ids = append(ids, id)
		}
	}
	// Tracks credited to a guest count too, so take the album's own size.
	for len(ids) > 0 {
		n := min(len(ids), 500)
		sizes, err := s.q.ListLibraryAlbumSizes(ctx, ids[:n])
		if err != nil {
			return out, err
		}
		for _, a := range sizes {
			perAlbum[a.AlbumID] = max(perAlbum[a.AlbumID], int(a.SongCount))
		}
		ids = ids[n:]
	}
	for _, t := range tracks {
		out.songs[t.ArtistKey+"\x00"+coverage.TitleKey(t.Title)] = ownedRelease{albumID: t.AlbumID, tracks: 1}
		if t.AlbumID == "" {
			continue
		}
		k := t.ArtistKey + "\x00" + coverage.TitleKey(t.Album)
		if n := perAlbum[t.AlbumID]; n > out.albums[k].tracks {
			out.albums[k] = ownedRelease{albumID: t.AlbumID, tracks: n}
		}
	}
	return out, nil
}
