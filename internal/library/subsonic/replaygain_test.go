package subsonic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/library"
)

func TestMapTrack_ReplayGain(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"trackGain":-7.5,"trackPeak":0.98,"albumGain":-6,"albumPeak":1.02,"baseGain":0}`, `{"trackGain":-7.5,"trackPeak":0.98,"albumGain":-6,"albumPeak":1.02}`},
		{`{"trackGain":-7.5}`, `{"trackGain":-7.5}`},
		{`{"trackGain":0,"trackPeak":0.5}`, `{"trackGain":0,"trackPeak":0.5}`},
		{`{"trackGain":"-7.5 dB","trackPeak":"0.9"}`, `{"trackGain":-7.5,"trackPeak":0.9}`},
		{`{"trackGain":"loud","albumGain":"NaN","trackPeak":0.9}`, `{"trackPeak":0.9}`},
		{`{"trackGain":0,"trackPeak":0,"albumGain":0,"albumPeak":0}`, `null`}, // a server's zeros for "unknown"
		{`{"trackGain":null}`, `null`},
		{`{}`, `null`},
		{`null`, `null`},
	} {
		var d childDTO
		if err := json.Unmarshal([]byte(`{"id":"1","replayGain":`+c.in+`}`), &d); err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if got, _ := json.Marshal(mapTrack(d).ReplayGain); string(got) != c.want {
			t.Errorf("%s: got %s, want %s", c.in, got, c.want)
		}
	}
}

func TestMapIndexed_Artists(t *testing.T) {
	var d childDTO
	if err := json.Unmarshal([]byte(`{"id":"1","artist":"Ann • Bob","artistId":"a","artists":[{"id":"a","name":"Ann"},{"id":"b","name":"Bob"}],
		"albumArtists":[{"id":"c","name":"Cat"}]}`), &d); err != nil {
		t.Fatal(err)
	}
	got := mapIndexed(d)
	if got.AlbumArtist != "Cat" || got.AlbumArtistID != "c" || len(got.ArtistRefs) != 3 || got.ArtistRefs[1] != (library.ArtistRef{ID: "b", Name: "Bob"}) {
		t.Fatalf("mapped = %+v", got)
	}
}

func TestSearchPage_AsksForThePage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for _, k := range []string{"song", "album", "artist"} {
			if q.Get(k+"Count") != "7" || q.Get(k+"Offset") != "14" {
				t.Errorf("%s: count %q offset %q", k, q.Get(k+"Count"), q.Get(k+"Offset"))
			}
		}
		ok(w, map[string]any{"searchResult3": map[string]any{"song": []map[string]any{song(1)}}})
	}))
	defer srv.Close()
	var a library.PagedSearcher = walkAdapter(t, srv)
	res, err := a.SearchPage(context.Background(), "x", nil, 7, 14)
	if err != nil || len(res.Tracks) != 1 || res.Albums == nil {
		t.Fatalf("res = %+v err = %v", res, err)
	}
}
