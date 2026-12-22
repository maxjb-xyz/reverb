package libindex

import (
	"context"
	"database/sql"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Track turns an index row into the track the API serves.
func Track(t db.LibraryTrack) core.Track {
	return core.Track{
		ID: t.LibraryTrackID, Title: t.Title, AlbumID: t.AlbumID, Album: t.Album, ArtistID: t.ArtistID,
		Artist: t.Artist, CoverArtID: t.CoverArtID, TrackNumber: int(t.TrackNumber), DiscNumber: int(t.DiscNumber),
		DurationMs: int(t.DurationMs), BitRate: int(t.BitRate), Suffix: t.Suffix, ContentType: t.ContentType, ISRC: t.Isrc,
		ReplayGain: rowGain(t),
	}
}

// TitleKey is the folded title tracks are indexed under (search_key).
func TitleKey(title string) string { return searchKey(title) }

func rowGain(t db.LibraryTrack) *core.ReplayGain {
	if !t.TrackGain.Valid && !t.TrackPeak.Valid && !t.AlbumGain.Valid && !t.AlbumPeak.Valid {
		return nil
	}
	return &core.ReplayGain{
		TrackGain: floatPtr(t.TrackGain), TrackPeak: floatPtr(t.TrackPeak),
		AlbumGain: floatPtr(t.AlbumGain), AlbumPeak: floatPtr(t.AlbumPeak),
	}
}

func floatPtr(f sql.NullFloat64) *float64 {
	if !f.Valid {
		return nil
	}
	v := f.Float64
	return &v
}

func nullFloat(f *float64) sql.NullFloat64 {
	if f == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *f, Valid: true}
}

// FillReplayGain adds the indexed loudness data to library tracks that were
// built from something else (a match, a saved mix) and lack it.
func (s *Service) FillReplayGain(ctx context.Context, tracks []*core.Track) error {
	byID := map[string][]*core.Track{}
	for _, t := range tracks {
		if t != nil && t.ID != "" && t.ReplayGain == nil {
			byID[t.ID] = append(byID[t.ID], t)
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	for len(ids) > 0 {
		n := min(len(ids), 500)
		rows, err := s.q.ListLibraryTracksByIDs(ctx, ids[:n])
		if err != nil {
			return err
		}
		for _, r := range rows {
			for _, t := range byID[r.LibraryTrackID] {
				t.ReplayGain = rowGain(r)
			}
		}
		ids = ids[n:]
	}
	return nil
}
