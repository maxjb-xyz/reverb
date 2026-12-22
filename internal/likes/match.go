package likes

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// idChunk keeps IN lists well below SQLite's limit.
const idChunk = 500

// chunked runs query over ids in parts and joins the rows.
func chunked[T any](ids []string, query func([]string) ([]T, error)) ([]T, error) {
	var out []T
	for part := range slices.Chunk(ids, idChunk) {
		rows, err := query(part)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// locate completes a ref from the library index: a library item gets the
// index's own metadata, anything else the library item that matches it.
func (s *Service) locate(ctx context.Context, ref Ref) (Ref, error) {
	if ref.LibraryID == "" {
		found, err := s.match(ctx, []db.Like{{
			Kind: ref.Kind, Title: ref.Title, Artist: ref.Artist, ArtistKey: matching.ArtistKey(ref.Artist), Album: ref.Album,
			DurationMs: int64(ref.DurationMs), Isrc: ref.ISRC, Source: ref.Source, ExternalID: ref.ExternalID,
		}}, "")
		if err != nil {
			return ref, err
		}
		ref.LibraryID = found[0]
		return ref, nil
	}
	ids := []string{ref.LibraryID}
	switch ref.Kind {
	case KindTrack:
		rows, err := s.q.ListLibraryTracksByIDs(ctx, ids)
		if err != nil {
			return ref, err
		}
		if len(rows) > 0 {
			r := rows[0]
			ref.Title, ref.Artist, ref.Album, ref.ISRC, ref.DurationMs = r.Title, r.Artist, r.Album, r.Isrc, int(r.DurationMs)
		}
	case KindAlbum:
		rows, err := s.q.ListLibraryAlbumsByIDs(ctx, ids)
		if err != nil {
			return ref, err
		}
		if len(rows) > 0 {
			ref.Title, ref.Artist = rows[0].Name, rows[0].Artist
		}
	case KindArtist:
		rows, err := s.q.ListLibraryArtistsByIDs(ctx, ids)
		if err != nil {
			return ref, err
		}
		if len(rows) > 0 {
			ref.Title, ref.Artist = rows[0].Name, rows[0].Name
		}
	}
	return ref, nil
}

// reconcile brings the library ids of a user's likes in line with the library
// index, when that has moved on since the last time or force is set. ready is
// false while there is no complete index of the live library; stored library
// ids can't be trusted then.
func (s *Service) reconcile(ctx context.Context, userID string, force bool) (ready bool, err error) {
	if s.index == nil {
		return false, nil
	}
	gen, seq, ok, err := s.index.Position(ctx)
	if err != nil || !ok {
		return false, err
	}
	st, err := s.q.GetLikeState(ctx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if !force && st.IndexGeneration == gen && st.IndexSeq == seq {
		return true, nil
	}
	rows, err := s.q.ListAllLikes(ctx, userID)
	if err != nil {
		return false, err
	}
	sameGen := ""
	if st.IndexGeneration == gen {
		sameGen = gen
	}
	ids, err := s.match(ctx, rows, sameGen)
	if err != nil {
		return false, err
	}
	changed := false
	err = s.write(ctx, userID, func(q *db.Queries) error {
		for i := range rows {
			if ids[i] == rows[i].LibraryID {
				continue
			}
			if err := setLibraryID(ctx, q, &rows[i], ids[i]); err != nil {
				return err
			}
			changed = true
		}
		return q.SetLikeIndexPosition(ctx, db.SetLikeIndexPositionParams{IndexGeneration: gen, IndexSeq: seq, UserID: userID})
	})
	if err != nil {
		return false, err
	}
	if changed {
		s.invalidate(userID)
		s.publish(userID)
	}
	return true, nil
}

// ReconcileAll updates every user's likes after the library was indexed.
func (s *Service) ReconcileAll(ctx context.Context) {
	users, err := s.q.ListLikeUsers(ctx)
	if err != nil {
		log.Printf("likes: %v", err)
		return
	}
	for _, id := range users {
		if _, err := s.reconcile(ctx, id, true); err != nil {
			log.Printf("likes: update library matches: %v", err)
		}
	}
}

// match finds the library id of each like, "" when the library doesn't have it.
// A like keeps the item it is linked to for as long as that exists. With an
// empty generation the stored ids may be another backend's, so the names must
// agree as well.
func (s *Service) match(ctx context.Context, rows []db.Like, generation string) ([]string, error) {
	keep := func(l db.Like, title, artist string) bool {
		return generation != "" || sameSong(l.Title, l.Artist, title, artist)
	}
	byKind := map[string][]int{}
	for i, r := range rows {
		byKind[r.Kind] = append(byKind[r.Kind], i)
	}
	out := make([]string, len(rows))
	if err := s.matchTracks(ctx, rows, byKind[KindTrack], keep, out); err != nil {
		return nil, err
	}
	if idx := byKind[KindAlbum]; len(idx) > 0 {
		albums, err := s.q.ListLibraryAlbums(ctx)
		if err != nil {
			return nil, err
		}
		ids, byKey := map[string]db.LibraryAlbum{}, map[string]string{}
		for _, a := range albums {
			ids[a.AlbumID] = a
			if k := albumKey(a.Name, a.Artist); byKey[k] == "" || a.AlbumID < byKey[k] {
				byKey[k] = a.AlbumID
			}
		}
		for _, i := range idx {
			if a, ok := ids[rows[i].LibraryID]; ok && keep(rows[i], a.Name, a.Artist) {
				out[i] = a.AlbumID
			} else {
				out[i] = byKey[albumKey(rows[i].Title, rows[i].Artist)]
			}
		}
	}
	if idx := byKind[KindArtist]; len(idx) > 0 {
		artists, err := s.q.ListLibraryArtists(ctx)
		if err != nil {
			return nil, err
		}
		ids, byKey := map[string]db.LibraryArtist{}, map[string]db.LibraryArtist{}
		for _, a := range artists {
			ids[a.ArtistID] = a
			// Several artists can share a key ("X" and "X; Y"). Most albums wins.
			k := artistKey(a.Name)
			if b, ok := byKey[k]; !ok || a.AlbumCount > b.AlbumCount || (a.AlbumCount == b.AlbumCount && a.ArtistID < b.ArtistID) {
				byKey[k] = a
			}
		}
		for _, i := range idx {
			if a, ok := ids[rows[i].LibraryID]; ok && keep(rows[i], a.Name, a.Name) {
				out[i] = a.ArtistID
			} else {
				out[i] = byKey[artistKey(rows[i].Title)].ArtistID
			}
		}
	}
	return out, nil
}

// candidates is a fixed set of library tracks the shared matcher picks from.
type candidates []core.Track

func (c candidates) Search(context.Context, string, []core.EntityType) (core.SearchResults, error) {
	return core.SearchResults{Tracks: c}, nil
}

func (s *Service) matchTracks(ctx context.Context, rows []db.Like, idx []int, keep func(l db.Like, title, artist string) bool, out []string) error {
	if len(idx) == 0 {
		return nil
	}
	var linked []string
	for _, i := range idx {
		if rows[i].LibraryID != "" {
			linked = append(linked, rows[i].LibraryID)
		}
	}
	have, err := chunked(linked, func(ids []string) ([]db.LibraryTrack, error) { return s.q.ListLibraryTracksByIDs(ctx, ids) })
	if err != nil {
		return err
	}
	byID := make(map[string]db.LibraryTrack, len(have))
	for _, t := range have {
		byID[t.LibraryTrackID] = t
	}

	// The rest is matched by name against tracks of the same artist or title.
	var open []int
	artists, titles := map[string]bool{}, map[string]bool{}
	for _, i := range idx {
		l := rows[i]
		if t, ok := byID[l.LibraryID]; ok && keep(l, t.Title, t.Artist) {
			out[i] = l.LibraryID
			continue
		}
		open = append(open, i)
		if l.ArtistKey != "" {
			artists[l.ArtistKey] = true
		}
		if k := libindex.TitleKey(l.Title); k != "" {
			titles[k] = true
		}
	}
	if len(open) == 0 {
		return nil
	}
	byArtist, byTitle := map[string]candidates{}, map[string]candidates{}
	found, err := chunked(keysOf(artists), func(k []string) ([]db.LibraryTrack, error) { return s.q.ListLibraryTracksByArtistKeys(ctx, k) })
	if err != nil {
		return err
	}
	for _, t := range found {
		byArtist[t.ArtistKey] = append(byArtist[t.ArtistKey], libindex.Track(t))
	}
	found, err = chunked(keysOf(titles), func(k []string) ([]db.LibraryTrack, error) { return s.q.ListLibraryTracksBySearchKeys(ctx, k) })
	if err != nil {
		return err
	}
	for _, t := range found {
		byTitle[t.SearchKey] = append(byTitle[t.SearchKey], libindex.Track(t))
	}
	for _, i := range open {
		l := rows[i]
		cands := slices.Concat(byArtist[l.ArtistKey], byTitle[libindex.TitleKey(l.Title)])
		if len(cands) == 0 {
			continue
		}
		m := matching.NewService(cands, nil, func(context.Context) (int64, error) { return 0, nil })
		res, err := m.Match(ctx, core.ExternalResult{
			Source: l.Source, ExternalID: l.ExternalID, Title: l.Title, Artist: l.Artist, Album: l.Album,
			DurationMs: int(l.DurationMs), ISRC: l.Isrc, Type: core.EntityTrack,
		})
		if err != nil {
			return err
		}
		if res.Status == core.MatchInLibrary {
			out[i] = res.LibraryTrackID
		}
	}
	return nil
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
