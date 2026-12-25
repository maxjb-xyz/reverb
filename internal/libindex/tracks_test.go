package libindex

import (
	"context"
	"strings"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/library"
)

func TestTracks_SortFilterPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Before the first index an empty list says so.
	if p, err := e.svc.Tracks(ctx, TrackQuery{}); err != nil || !p.Indexing || p.Tracks == nil {
		t.Fatalf("before indexing = %+v, %v", p, err)
	}
	a := tr("1", "beetlebum", "Blur", 1997)
	b := tr("2", "Alive", "Pearl Jam", 1991)
	b.DurationMs, b.AddedAt = 300_000, 1_800_000_000
	c := tr("3", "100% Pure Love", "Crystal Waters", 1994)
	c.DurationMs = 100_000
	e.lib.batches = [][]library.IndexedTrack{{a, b, c}}
	if err := e.svc.Run(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q     TrackQuery
		want  string
		total int
	}{
		{TrackQuery{}, "3 2 1", 3}, // case-insensitive by title
		{TrackQuery{Desc: true}, "1 2 3", 3},
		{TrackQuery{Sort: "artist"}, "1 3 2", 3},
		{TrackQuery{Sort: "added", Desc: true, Limit: 1}, "2", 3},
		{TrackQuery{Sort: "duration"}, "3 1 2", 3},
		{TrackQuery{Sort: "title; DROP TABLE library_tracks"}, "3 2 1", 3},
		{TrackQuery{Offset: 1, Limit: 1}, "2", 3},
		{TrackQuery{Offset: 99}, "", 3},
		{TrackQuery{Filter: "PEARL alive"}, "2", 1},
		{TrackQuery{Filter: "100%"}, "3", 1},
		{TrackQuery{Filter: "a%e"}, "", 0},
	} {
		p, err := e.svc.Tracks(ctx, tc.q)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, x := range p.Tracks {
			got = append(got, x.ID)
		}
		if strings.Join(got, " ") != tc.want || p.Total != tc.total || p.Indexing {
			t.Errorf("%+v = %v of %d (indexing %v), want %q of %d", tc.q, got, p.Total, p.Indexing, tc.want, tc.total)
		}
	}
	if p, _ := e.svc.Tracks(ctx, TrackQuery{Sort: "random"}); len(p.Tracks) != 3 {
		t.Errorf("random = %d songs", len(p.Tracks))
	}
}
