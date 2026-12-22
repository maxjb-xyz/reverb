package likes

import (
	"context"
	"encoding/base64"
	"log"
	"math"
	"strconv"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Page sizes of the list.
const (
	DefaultPage = 100
	MaxPage     = 1000
	// MaxLookup is the most items one lookup may ask about.
	MaxLookup = 500
)

// Page is one page of a user's likes, newest first.
type Page struct {
	Items []Like `json:"items"`
	// NextCursor asks for the next page; empty on the last one.
	NextCursor string `json:"nextCursor"`
	Total      int64  `json:"total"`
}

const pageVersion = "p1"

func pageCursor(l db.Like) string {
	return base64.RawURLEncoding.EncodeToString([]byte(pageVersion + "|" + strconv.FormatInt(l.LikedAtMs, 10) + "|" + l.TargetKey))
}

func parsePageCursor(s string) (ms int64, key string, err error) {
	if s == "" {
		return math.MaxInt64, "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return 0, "", libindex.ErrBadCursor
	}
	f := strings.SplitN(string(raw), "|", 3)
	if len(f) != 3 || f[0] != pageVersion {
		return 0, "", libindex.ErrBadCursor
	}
	ms, err = strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return 0, "", libindex.ErrBadCursor
	}
	return ms, f[2], nil
}

// List returns a page of the user's likes of one kind, newest first.
func (s *Service) List(ctx context.Context, userID, kind, cursor string, limit int) (Page, error) {
	if !ValidKind(kind) {
		return Page{}, ErrInvalid
	}
	ms, key, err := parsePageCursor(cursor)
	if err != nil {
		return Page{}, err
	}
	if limit <= 0 {
		limit = DefaultPage
	}
	limit = min(limit, MaxPage)
	ready, err := s.reconcile(ctx, userID, false)
	if err != nil {
		log.Printf("likes: update library matches: %v", err)
	}
	total, err := s.q.CountLikes(ctx, db.CountLikesParams{UserID: userID, Kind: kind})
	if err != nil {
		return Page{}, err
	}
	rows, err := s.q.ListLikes(ctx, db.ListLikesParams{UserID: userID, Kind: kind, BeforeMs: ms, BeforeKey: key, Max: int64(limit) + 1})
	if err != nil {
		return Page{}, err
	}
	p := Page{Total: total}
	if len(rows) > limit {
		rows = rows[:limit]
		p.NextCursor = pageCursor(rows[limit-1])
	}
	p.Items, err = s.hydrate(ctx, rows, ready)
	return p, err
}

// hydrate turns rows into likes and adds what the library knows about them.
// Without a ready index the stored library ids may be stale, so they are left
// out.
func (s *Service) hydrate(ctx context.Context, rows []db.Like, ready bool) ([]Like, error) {
	ids := map[string][]string{}
	out := make([]Like, len(rows))
	for i, r := range rows {
		out[i] = Like{
			Ref: Ref{
				Kind: r.Kind, Source: r.Source, ExternalID: r.ExternalID, Title: r.Title, Artist: r.Artist,
				Album: r.Album, ISRC: r.Isrc, DurationMs: int(r.DurationMs), CoverURL: r.CoverUrl,
			},
			Key: r.TargetKey, LikedAt: r.LikedAtMs / 1000,
		}
		if ready && r.LibraryID != "" {
			// A song liked right after its download may not be indexed yet.
			out[i].LibraryID = r.LibraryID
			ids[r.Kind] = append(ids[r.Kind], r.LibraryID)
		}
	}
	if !ready {
		return out, nil
	}
	tracks, err := chunked(ids[KindTrack], func(p []string) ([]db.LibraryTrack, error) { return s.q.ListLibraryTracksByIDs(ctx, p) })
	if err != nil {
		return nil, err
	}
	albums, err := chunked(ids[KindAlbum], func(p []string) ([]db.LibraryAlbum, error) { return s.q.ListLibraryAlbumsByIDs(ctx, p) })
	if err != nil {
		return nil, err
	}
	artists, err := chunked(ids[KindArtist], func(p []string) ([]db.LibraryArtist, error) { return s.q.ListLibraryArtistsByIDs(ctx, p) })
	if err != nil {
		return nil, err
	}
	fill := map[string]func(*Like){}
	for _, t := range tracks {
		track := libindex.Track(t)
		fill[KindTrack+t.LibraryTrackID] = func(l *Like) { l.Track, l.CoverArtID = &track, track.CoverArtID }
	}
	for _, a := range albums {
		fill[KindAlbum+a.AlbumID] = func(l *Like) { l.CoverArtID = a.CoverArtID }
	}
	for _, a := range artists {
		fill[KindArtist+a.ArtistID] = func(l *Like) { l.CoverArtID = a.CoverArtID }
	}
	for i, r := range rows {
		if f := fill[r.Kind+r.LibraryID]; f != nil && r.LibraryID != "" {
			f(&out[i])
		}
	}
	return out, nil
}

// LookupItem is one item to look up. ID is the caller's own name for it. A
// library item needs only LibraryID; an album or artist that isn't in the
// library is found by its names.
type LookupItem struct {
	ID string `json:"id"`
	Ref
}

// Lookup reports which items the user likes, as item id to like key.
func (s *Service) Lookup(ctx context.Context, userID string, items []LookupItem) (map[string]string, error) {
	out := map[string]string{}
	var libIDs []string
	for i := range items {
		if ref, err := clean(items[i].Ref); err == nil || ref.LibraryID != "" || ref.ExternalID != "" {
			items[i].Ref = ref
		}
		if id := items[i].LibraryID; id != "" {
			libIDs = append(libIDs, id)
		}
	}
	rows, err := chunked(libIDs, func(ids []string) ([]db.Like, error) {
		return s.q.ListLikesByLibraryIDs(ctx, db.ListLikesByLibraryIDsParams{UserID: userID, Ids: ids})
	})
	if err != nil {
		return nil, err
	}
	byLib := map[string]string{}
	for _, r := range rows {
		byLib[r.Kind+r.LibraryID] = r.TargetKey
	}

	// What that didn't find may still be liked under another id: a second copy
	// of the same recording, or an item from a search source.
	var open []LookupItem
	var tracks []string
	for _, it := range items {
		if key, ok := byLib[it.Kind+it.LibraryID]; ok && it.LibraryID != "" {
			out[it.ID] = key
			continue
		}
		open = append(open, it)
		if it.Kind == KindTrack && it.LibraryID != "" && it.Title == "" {
			tracks = append(tracks, it.LibraryID)
		}
	}
	if len(open) == 0 {
		return out, nil
	}
	indexed, err := chunked(tracks, func(ids []string) ([]db.LibraryTrack, error) { return s.q.ListLibraryTracksByIDs(ctx, ids) })
	if err != nil {
		return nil, err
	}
	meta := map[string]db.LibraryTrack{}
	for _, t := range indexed {
		meta[t.LibraryTrackID] = t
	}

	keys := map[string][]string{} // like key → item ids
	external, norm := map[string][]string{}, map[string][]string{}
	for _, it := range open {
		switch it.Kind {
		case KindTrack:
			if it.Source != "" && it.ExternalID != "" {
				a := it.Source + ":" + it.ExternalID
				external[a] = append(external[a], it.ID)
			}
			if t, ok := meta[it.LibraryID]; ok {
				it.Title, it.Artist, it.Album, it.DurationMs = t.Title, t.Artist, t.Album, int(t.DurationMs)
			}
			if it.Title != "" {
				a := matching.Fingerprint(it.Title, it.Artist, it.Album, it.DurationMs)
				norm[a] = append(norm[a], it.ID)
			}
		case KindAlbum:
			if it.Title != "" {
				k := albumKey(it.Title, it.Artist)
				keys[k] = append(keys[k], it.ID)
			}
		case KindArtist:
			if it.Title != "" {
				k := artistKey(it.Title)
				keys[k] = append(keys[k], it.ID)
			}
		}
	}
	for kind, aliases := range map[string]map[string][]string{"external": external, "norm": norm} {
		vals := make([]string, 0, len(aliases))
		for v := range aliases {
			vals = append(vals, v)
		}
		found, err := chunked(vals, func(v []string) ([]db.ListAliasCatalogIDsRow, error) {
			return s.q.ListAliasCatalogIDs(ctx, db.ListAliasCatalogIDsParams{Kind: kind, Vals: v})
		})
		if err != nil {
			return nil, err
		}
		for _, r := range found {
			keys[r.CatalogID] = append(keys[r.CatalogID], aliases[r.AliasValue]...)
		}
	}
	all := make([]string, 0, len(keys))
	for k := range keys {
		all = append(all, k)
	}
	rows, err = chunked(all, func(k []string) ([]db.Like, error) {
		return s.q.ListLikesByKeys(ctx, db.ListLikesByKeysParams{UserID: userID, Keys: k})
	})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		for _, id := range keys[r.TargetKey] {
			out[id] = r.TargetKey
		}
	}
	return out, nil
}
