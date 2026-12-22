package libindex

import (
	"context"
	"database/sql"
	"errors"

	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Place is where something from the listening history is in the library today.
// Fields are empty when it isn't there.
type Place struct {
	AlbumID, AlbumCoverID   string
	ArtistID, ArtistCoverID string
}

// Locate finds the album and artist of a song known only by its names. Going
// by the song tells apart albums that share a name, and finds a song on a
// compilation. Without it, album and artist are looked up by name.
func (s *Service) Locate(ctx context.Context, title, artist, album string) (Place, error) {
	var p Place
	if err := s.ready(ctx); err != nil {
		return p, err
	}
	albumKey, artistKey := searchKey(album), searchKey(artist)
	if title != "" {
		rows, err := s.q.ListLibraryTracksByTitle(ctx, db.ListLibraryTracksByTitleParams{SearchKey: searchKey(title), ArtistKey: matching.ArtistKey(artist)})
		if err != nil {
			return p, err
		}
		for _, r := range rows {
			if p.ArtistID == "" && searchKey(r.Artist) == artistKey {
				p.ArtistID = r.ArtistID
			}
			if p.AlbumID == "" && r.AlbumID != "" && albumKey != "" && searchKey(r.Album) == albumKey {
				p.AlbumID = r.AlbumID
			}
		}
	}
	if albumKey != "" {
		rows, err := s.q.ListLibraryAlbumsByName(ctx, albumKey)
		if err != nil {
			return p, err
		}
		for _, r := range rows {
			if r.AlbumID == p.AlbumID || (p.AlbumID == "" && searchKey(r.Artist) == artistKey) {
				p.AlbumID, p.AlbumCoverID = r.AlbumID, r.CoverArtID
				break
			}
		}
	}
	if p.ArtistID == "" && artistKey != "" {
		rows, err := s.q.ListLibraryArtistsByName(ctx, artistKey)
		if err != nil {
			return p, err
		}
		if len(rows) > 0 {
			p.ArtistID, p.ArtistCoverID = rows[0].ArtistID, rows[0].CoverArtID
		}
	} else if p.ArtistID != "" {
		r, err := s.q.GetLibraryArtist(ctx, p.ArtistID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return p, err
		}
		p.ArtistCoverID = r.CoverArtID
	}
	return p, nil
}
