package discover

import (
	"context"
	"database/sql"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

type oneTrack struct {
	Querier
	row db.LibraryTrack
}

func (o oneTrack) GetLibraryTrack(context.Context, string) (db.LibraryTrack, error) {
	return o.row, nil
}

func TestLibraryTrack_CarriesReplayGain(t *testing.T) {
	s := &Service{q: oneTrack{row: db.LibraryTrack{LibraryTrackID: "t1", AlbumPeak: sql.NullFloat64{Float64: 0.9, Valid: true}}}}
	tr := s.libraryTrack(context.Background(), core.DownloadJob{LibraryTrackID: "t1"})
	if tr.ReplayGain == nil || tr.ReplayGain.AlbumPeak == nil || *tr.ReplayGain.AlbumPeak != 0.9 {
		t.Fatalf("replayGain = %+v", tr.ReplayGain)
	}
}
