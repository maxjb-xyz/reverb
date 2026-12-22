package libindex

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/library"
)

func manySongs(from, n int, tag string) []library.IndexedTrack {
	var out []library.IndexedTrack
	for i := from; i < from+n; i++ {
		s := song(fmt.Sprintf("t%d", i), fmt.Sprintf("Song %d", i), fmt.Sprintf("Artist%d %s", i, tag), fmt.Sprintf("Album%d %s", i, tag))
		s.AlbumID, s.ArtistID = fmt.Sprintf("al%d", i), fmt.Sprintf("ar%d", i)
		s.Genres = []string{"Rock", tag}
		out = append(out, s)
	}
	return out
}

func (e *env) dump(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for name, q := range map[string]string{
		"tracks":  `SELECT library_track_id || title || artist || album FROM library_tracks ORDER BY 1`,
		"albums":  `SELECT album_id || name || artist || song_count FROM library_albums ORDER BY 1`,
		"artists": `SELECT artist_id || name || album_count FROM library_artists ORDER BY 1`,
		"genres":  `SELECT genre_key || label || tracks || albums FROM library_genres ORDER BY 1`,
		"links":   `SELECT genre_key || album_id || tracks FROM library_album_genres ORDER BY 1`,
		"tags":    `SELECT library_track_id || genre_key FROM library_track_genres ORDER BY 1`,
		"words": `SELECT 't' || t.library_track_id FROM library_tracks t WHERE t.doc_id IN (SELECT rowid FROM library_tracks_fts WHERE library_tracks_fts MATCH 'song')
			UNION ALL SELECT 'extra' FROM library_tracks_fts WHERE library_tracks_fts MATCH 'song' AND rowid NOT IN (SELECT doc_id FROM library_tracks)
			UNION ALL SELECT 'extra album' FROM library_albums_fts WHERE library_albums_fts MATCH 'one OR two' AND rowid NOT IN (SELECT doc_id FROM library_albums)
			UNION ALL SELECT 'old album' FROM library_albums_fts WHERE library_albums_fts MATCH 'one' ORDER BY 1`,
	} {
		rows, err := e.svc.sqldb.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out[name] = append(out[name], s)
		}
		_ = rows.Close()
	}
	return out
}

// A big change used to be one long transaction at the end, and everybody else's
// writes failed after waiting five seconds for it.
func TestRun_WritesAFewRowsAtATime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	count := func() (n [4]int) {
		if err := e.svc.sqldb.QueryRow(`SELECT (SELECT count(*) FROM library_tombstones), (SELECT count(*) FROM library_albums WHERE name LIKE '%two'),
			(SELECT count(*) FROM library_artists WHERE name LIKE '%two'), (SELECT count(*) FROM library_album_genres WHERE genre_key = 'two')`).Scan(&n[0], &n[1], &n[2], &n[3]); err != nil {
			t.Error(err)
		}
		return n
	}
	e.set(manySongs(0, 1000, "one")...)
	e.run(t)
	e.set(manySongs(1000, 1000, "two")...)
	last := count()
	// The backend is checked before every transaction.
	e.svc.opt.Backend = func() string {
		now := count()
		for i := range now {
			if now[i]-last[i] > writeRows {
				t.Errorf("%d rows in one transaction", now[i]-last[i])
			}
		}
		last = now
		return ""
	}
	e.run(t)
	if got := count(); got != [4]int{1000, 1000, 1000, 1000} {
		t.Fatalf("counts = %v", got)
	}
}

func TestRun_StoppedAnywhereTheNextRunFinishesTheJob(t *testing.T) {
	t.Parallel()
	second := append(manySongs(300, 300, "two"), manySongs(900, 300, "two")...)
	clean := newEnv(t)
	clean.set(second...)
	clean.run(t)
	want := clean.dump(t)

	stopped := 0
	for stopAt := 3; ; stopAt += 5 {
		e := newEnv(t)
		e.set(manySongs(0, 600, "one")...)
		e.run(t)
		var phone replica
		phone.sync(t, e, 100)
		calls := 0
		e.svc.opt.Backend = func() string {
			if calls++; calls >= stopAt {
				return "other"
			}
			return ""
		}
		e.set(second...)
		err := e.svc.Run(context.Background())
		e.svc.opt.Backend = nil
		if err == nil {
			break
		}
		if !errors.Is(err, errLibraryChanged) {
			t.Fatal(err)
		}
		stopped++
		phone.sync(t, e, 70)
		e.run(t)
		if got := e.dump(t); !reflect.DeepEqual(got, want) {
			for k := range want {
				if !reflect.DeepEqual(got[k], want[k]) {
					t.Errorf("stopped at %d: %s: %d rows, want %d", stopAt, k, len(got[k]), len(want[k]))
				}
			}
		}
		phone.sync(t, e, 70)
		if len(phone.tracks) != 600 {
			t.Errorf("stopped at %d: the client has %d tracks", stopAt, len(phone.tracks))
		}
	}
	if stopped < 4 {
		t.Fatalf("only stopped %d times", stopped)
	}
}

func TestStart_AKickDuringAManualRunIsNotLost(t *testing.T) {
	e := newEnv(t)
	e.svc.opt.ChangeDelay = 10 * time.Millisecond
	walking, release, again := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e.lib.onWalk = func(n int) {
		switch n {
		case 1:
			close(walking)
			<-release
		case 2:
			close(again)
		}
	}
	e.lib.batches = [][]library.IndexedTrack{{song("t1", "a", "X", "A")}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manual := make(chan error, 1)
	go func() { manual <- e.svc.Run(ctx) }()
	<-walking
	e.svc.Start(ctx, nil, time.Hour, time.Hour)
	e.svc.Kick()
	for len(e.svc.kick) > 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	if err := <-manual; err != nil {
		t.Fatal(err)
	}
	select {
	case <-again:
	case <-time.After(5 * time.Second):
		t.Fatal("the library was not indexed again")
	}
}
