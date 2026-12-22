package engine

import (
	"database/sql"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/store/db"
)

func TestOwned_CarriesReplayGain(t *testing.T) {
	c := owned(db.LibraryTrack{LibraryTrackID: "t1", TrackGain: sql.NullFloat64{Float64: -7.5, Valid: true}}, 1, Reason{})
	if rg := c.Track.ReplayGain; rg == nil || rg.TrackGain == nil || *rg.TrackGain != -7.5 || rg.TrackPeak != nil {
		t.Fatalf("replayGain = %+v", rg)
	}
	if c := owned(db.LibraryTrack{LibraryTrackID: "t2"}, 1, Reason{}); c.Track.ReplayGain != nil {
		t.Fatalf("unknown replayGain = %+v", c.Track.ReplayGain)
	}
}
