package follow

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/coverage"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// The clock starts on 2027-03-10.

func followed(t *testing.T, albums ...core.ExternalAlbum) (*world, *fakeSource) {
	t.Helper()
	dz := newSource("deezer")
	dz.artist("1", "Zed", albums...)
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	w.run()
	return w, dz
}

func TestFirstCheckIsSilentThenNewReleasesAlertOnce(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"), album("Last week", "2027-03-03"))
	w.wantNotes("ann")
	dz.add("1", album("Fresh", "2027-03-11"))
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
	w.day()
	w.restart()
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
	w.wantNotes("bob")

	if len(w.bus.sent) != 1 || w.bus.sent[0].TargetUserID != w.users["ann"] {
		t.Fatalf("sent = %+v", w.bus.sent)
	}
	n := w.bus.sent[0].Notification
	if n.Type != core.NotifyNewRelease || n.Data.ReleaseCount != 1 || n.Data.Releases[0].Source != "deezer" ||
		n.Data.Releases[0].ExternalID != "deezer:Fresh" || n.Data.Releases[0].Artist != "Zed" || n.Data.Releases[0].Kind != "album" {
		t.Fatalf("notification = %+v", n.Data)
	}
}

func TestOneCheckPerArtistPerDay(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed", album("Old", "2010-01-01"))
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	w.follow("bob", "deezer", "1")
	w.run()
	w.now = w.now.Add(time.Hour)
	w.run()
	if dz.discos != 1 {
		t.Fatalf("%d calls for one artist, want 1", dz.discos)
	}
	w.day()
	if dz.discos != 2 {
		t.Fatalf("%d calls after a day, want 2", dz.discos)
	}
}

// Somebody else's follow is older: what they were told about is back
// catalogue for a new follower.
func TestNewFollowerOfACheckedArtistGetsNoBackCatalogue(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.add("1", album("Fresh", "2027-03-10"))
	w.now = w.now.Add(6 * time.Hour)
	w.follow("bob", "deezer", "1")
	w.run() // the new follow brings the check forward
	w.wantNotes("ann", "New release from Zed: Fresh")
	w.wantNotes("bob")
	dz.add("1", album("Newer", "2027-03-11"))
	w.day()
	w.wantNotes("bob", "New release from Zed: Newer")
}

func TestRefollowDoesNotAlertAgain(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.add("1", album("Fresh", "2027-03-11"))
	w.day()
	a := w.follow("ann", "deezer", "1")
	if err := w.s.Unfollow(context.Background(), w.users["ann"], a.ID); err != nil {
		t.Fatal(err)
	}
	w.day()
	w.follow("ann", "deezer", "1")
	w.run()
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
}

func TestDatesDecideWhatIsNews(t *testing.T) {
	for _, tc := range []struct {
		name, date string
		alert      bool
	}{
		{"today", "2027-03-11", true},
		{"three weeks ago", "2027-02-20", true},
		{"old album added late", "1998-05-01", false},
		{"two months ago", "2027-01-05", false},
		{"this month", "2027-03", true},
		{"an old month", "2026-11", false},
		{"only the year", "2027", false},
		{"no date", "", false},
		{"tomorrow", "2027-03-12", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, dz := followed(t, album("Old", "2010-01-01"))
			dz.add("1", album("Added", tc.date))
			w.day()
			if got := len(w.notes("ann")) == 1; got != tc.alert {
				t.Fatalf("alerted = %v, want %v", got, tc.alert)
			}
		})
	}
}

func TestUpcomingReleaseAlertsOnItsDay(t *testing.T) {
	// Announced before the follow even: it isn't back catalogue.
	w, _ := followed(t, album("Old", "2010-01-01"), album("Soon", "2027-03-13"))
	if len(w.feed("ann")) != 0 {
		t.Fatal("an unreleased album is listed as out")
	}
	w.day() // 11th
	w.day() // 12th
	w.wantNotes("ann")
	w.day() // 13th
	w.wantNotes("ann", "New release from Zed: Soon")
	w.day()
	w.wantNotes("ann", "New release from Zed: Soon")
}

func TestPostponedReleaseWaitsForItsNewDate(t *testing.T) {
	w, dz := followed(t, album("Soon", "2027-03-11"))
	dz.albums["1"] = []core.ExternalAlbum{album("Soon", "2027-03-13")}
	w.day()
	w.wantNotes("ann")
	w.day()
	w.day()
	w.wantNotes("ann", "New release from Zed: Soon")
}

func TestDateFilledInLaterAlerts(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.add("1", album("Mystery", ""))
	w.day()
	w.wantNotes("ann")
	dz.albums["1"][1].ReleaseDate = "2027-03-11"
	w.day()
	w.wantNotes("ann", "New release from Zed: Mystery")
}

func TestEditionsAreNotNews(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.add("1", album("Old (Deluxe Edition)", "2027-03-11"))
	w.day()
	w.wantNotes("ann")
	dz.add("1", album("New", "2027-03-12"), album("New (Deluxe Edition)", "2027-03-12"))
	w.day()
	w.wantNotes("ann", "New release from Zed: New")
}

func TestPunctuationTitlesAreDifferentReleases(t *testing.T) {
	w, dz := followed(t, album("+", "2011-09-09"), album("÷", "2017-03-03"))
	dz.add("1", album("−", "2027-03-11"))
	w.day()
	w.wantNotes("ann", "New release from Zed: −")
}

func TestSingleAndAlbumOfOneNameAreBothNews(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.add("1", single("Title", "2027-03-11"))
	w.day()
	w.now = w.now.Add(20 * 24 * time.Hour)
	dz.add("1", album("Title", "2027-04-01"))
	w.day()
	if n := len(w.notes("ann")); n != 2 {
		t.Fatalf("%d notifications, want 2", n)
	}
}

func TestSingleAndAlbumOfOneNameInOneWeekAreBothNews(t *testing.T) {
	for _, first := range []string{"deezer", "spotify"} { // the preferred source
		dz, sp := newSource("deezer"), newSource("spotify")
		dz.artist("1", "Zed", album("Old", "2010-01-01"))
		sp.artist("s1", "Zed", album("Old", "2010-01-01"))
		srcs := []*fakeSource{dz, sp}
		if first == "spotify" {
			srcs = []*fakeSource{sp, dz}
		}
		w := newWorld(t, srcs...)
		w.follow("ann", "deezer", "1")
		w.run()
		w.day() // both sources have a baseline now
		song, record := single("Title", "2027-03-12"), album("Title", "2027-03-12")
		song.ExternalID, record.ExternalID = "11", "12"
		dz.add("1", song, record)
		sp.add("s1", album("Title", "2027-03-12"))
		w.day()
		if len(w.bus.sent) != 1 || w.bus.sent[0].Notification.Data.ReleaseCount != 2 {
			t.Fatalf("%s: sent = %+v", first, w.bus.sent)
		}
		kinds := map[string]int{}
		for _, r := range w.feed("ann") {
			kinds[r.Kind]++
		}
		if kinds["single"] != 1 || kinds["album"] != 1 {
			t.Fatalf("%s: feed = %v", first, kinds)
		}
	}
}

// A source that moves a release from single to album has nothing new to tell.
func TestReleaseWhoseKindChangesIsNotNewsAgain(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	rel := single("Title", "2027-03-11")
	rel.ExternalID = "11"
	dz.artist("1", "Zed", album("Old", "2010-01-01"), rel)
	w.day()
	rel.Kind = "album"
	dz.artist("1", "Zed", album("Old", "2010-01-01"), rel)
	w.day()
	if n := len(w.notes("ann")); n != 1 {
		t.Fatalf("%d notifications, want 1", n)
	}
	if rels := w.feed("ann"); len(rels) != 1 {
		t.Fatalf("feed = %+v", rels)
	}
}

func TestSameReleaseOnTwoSourcesAlertsOnce(t *testing.T) {
	dz, sp := newSource("deezer"), newSource("spotify")
	dz.artist("1", "Zed", album("Old", "2010-01-01"))
	sp.artist("s1", "Zed", album("Old", "2010-01-01"))
	w := newWorld(t, dz, sp)
	w.follow("ann", "deezer", "1")
	w.run()
	dz.add("1", album("Fresh", "2027-03-11"))
	w.day()
	// Spotify has it later, a day off and as a single.
	sp.add("s1", single("Fresh", "2027-03-12"))
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
	if rels := w.feed("ann"); len(rels) != 1 || rels[0].Source != "deezer" {
		t.Fatalf("feed = %+v", rels)
	}
	// What only Spotify has is news too.
	sp.add("s1", album("Exclusive", "2027-03-13"))
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh", "New release from Zed: Exclusive")
}

func TestSourceDownLosesNothing(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.err = errDown
	dz.add("1", album("Fresh", "2027-03-11"))
	calls := dz.calls
	for i := 0; i < 40; i++ {
		w.day()
	}
	w.wantNotes("ann")
	if n := dz.calls - calls; n > 41 {
		t.Fatalf("%d calls to a source that is down for 40 days", n)
	}
	dz.err = nil
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
}

func TestFailedFirstCheckIsNotABaseline(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed", album("Out already", "2027-03-09"))
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	dz.err = errDown
	w.run()
	dz.err = nil
	w.now = w.now.Add(20 * time.Minute)
	w.run() // retried well before a day is over
	w.wantNotes("ann")
	if len(w.feed("ann")) != 1 {
		t.Fatal("not checked again")
	}
}

func TestEmptyFirstAnswerIsNotABaseline(t *testing.T) {
	w, dz := followed(t)
	dz.add("1", album("Out already", "2027-03-09"))
	w.day()
	w.wantNotes("ann")
	dz.add("1", album("Fresh", "2027-03-12"))
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
}

func TestFailuresBackOffAndASourceThatIsDownIsLeftAlone(t *testing.T) {
	dz := newSource("deezer")
	w := newWorld(t, dz)
	for i := 0; i < 20; i++ {
		id := fmt.Sprint(i)
		dz.artist(id, "Artist "+id, album("Old", "2010-01-01"))
		w.follow("ann", "deezer", id)
	}
	dz.err = errDown
	w.run()
	if dz.calls != 3 {
		t.Fatalf("%d calls to a source that is down, want 3", dz.calls)
	}
	w.run()
	if dz.calls != 3 {
		t.Fatal("asked again right away")
	}
	w.now = w.now.Add(20 * time.Minute)
	w.run()
	if dz.calls != 4 {
		t.Fatalf("%d calls, want one more try", dz.calls)
	}
	// An admin fixing the source ends the wait.
	dz.err = nil
	w.s.SourcesChanged()
	w.run()
	if dz.discos != 4+20 {
		t.Fatalf("%d calls after the fix", dz.discos)
	}
	if d := backoff(50, outageMax); d != outageMax {
		t.Fatalf("backoff grew to %v", d)
	}
}

func TestStoppedMidRunCarriesOn(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Abe", album("Old", "2010-01-01"))
	dz.artist("2", "Zed", album("Old", "2010-01-01"))
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	w.follow("ann", "deezer", "2")
	w.run()
	dz.add("1", album("First", "2027-03-11"))
	dz.add("2", album("Second", "2027-03-11"))
	w.now = w.now.Add(25 * time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	n := dz.discos
	dz.onDisco = func() {
		if dz.discos == n+2 {
			cancel() // while the second artist is being fetched
		}
	}
	if err := w.s.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	w.wantNotes("ann")
	dz.onDisco = nil
	w.restart()
	w.run()
	if n := dz.discos - n; n != 3 {
		t.Fatalf("%d calls, the first artist was checked again", n)
	}
	rows := w.notes("ann")
	if len(rows) != 1 || rows[0].Title != "2 new releases from artists you follow" {
		t.Fatalf("notifications = %+v", rows)
	}
}

func TestNoSourcesAndSourcesAddedLater(t *testing.T) {
	dz, sp := newSource("deezer"), newSource("spotify")
	dz.artist("1", "Zed", album("Old", "2010-01-01"))
	sp.artist("s1", "Zed", album("Old", "2010-01-01"), album("Spotify only", "2027-03-05"))
	w := newWorld(t)
	w.lib.artists["lib-1"] = "Zed"
	w.follow("ann", "library", "lib-1")
	w.run() // nothing set up: nothing happens
	w.use(dz)
	w.day()
	w.use(dz, sp)
	w.day()
	w.wantNotes("ann") // a source's first answer is no news
	w.use(sp)
	sp.add("s1", album("Fresh", "2027-03-13"))
	w.day()
	w.wantNotes("ann", "New release from Zed: Fresh")
	w.use()
	if rels := w.feed("ann"); len(rels) != 0 {
		t.Fatalf("listed releases no source can open: %+v", rels)
	}
}

func TestArtistASourceDoesNotHaveIsRarelyLookedUp(t *testing.T) {
	dz := newSource("deezer")
	w := newWorld(t, dz)
	w.lib.artists["lib-1"] = "Unknown"
	w.follow("ann", "library", "lib-1")
	w.run()
	for i := 0; i < 5; i++ {
		w.day()
	}
	if dz.calls != 1 {
		t.Fatalf("%d lookups in 5 days, want 1", dz.calls)
	}
}

func TestManyReleasesMakeOneNotification(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	for i := 0; i < 25; i++ {
		dz.add("1", single(fmt.Sprintf("Song %02d", i), "2027-03-11"))
	}
	w.day()
	w.wantNotes("ann", "25 new releases from Zed: Song 00, Song 01, Song 02 and 22 more")
	d := w.bus.sent[0].Notification.Data
	if d.ReleaseCount != 25 || len(d.Releases) != maxInMessage {
		t.Fatalf("data = %d of %d", len(d.Releases), d.ReleaseCount)
	}
}

func TestNotificationsAreSpacedOut(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Abe", album("Old", "2010-01-01"))
	dz.artist("2", "Zed", album("Old", "2010-01-01"))
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	w.run()
	w.now = w.now.Add(2 * time.Hour)
	w.follow("ann", "deezer", "2")
	w.run()
	dz.add("1", album("First", "2027-03-11"))
	dz.add("2", album("Second", "2027-03-11"))
	w.now = w.now.Add(22*time.Hour + time.Minute)
	w.run()
	w.now = w.now.Add(2 * time.Hour)
	w.run() // found, but Ann heard from us two hours ago
	w.wantNotes("ann", "New release from Abe: First")
	w.restart()
	w.now = w.now.Add(5 * time.Hour)
	w.run()
	w.wantNotes("ann", "New release from Abe: First", "New release from Zed: Second")
}

func TestNotificationsOffIsPerUserAndLeavesNoBacklog(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed", album("Old", "2010-01-01"))
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	w.follow("bob", "deezer", "1")
	w.run()
	ctx := context.Background()
	if err := w.s.SetPrefs(ctx, w.users["ann"], Prefs{}); err != nil {
		t.Fatal(err)
	}
	dz.add("1", album("Fresh", "2027-03-11"))
	w.day()
	w.wantNotes("ann")
	w.wantNotes("bob", "New release from Zed: Fresh")
	if len(w.feed("ann")) != 1 {
		t.Fatal("the release should still be listed")
	}
	if err := w.s.SetPrefs(ctx, w.users["ann"], Prefs{Notify: true}); err != nil {
		t.Fatal(err)
	}
	w.day()
	w.wantNotes("ann")
}

func TestFeedOwnership(t *testing.T) {
	dz := newSource("deezer")
	untold := album("Untold", "2027-03-04")
	untold.TotalTracks = 0
	dz.artist("1", "Zed",
		album("Missing", "2027-03-08"), album("Some", "2027-03-07"), single("Hit", "2027-03-06"),
		untold, album("Too old", "2026-11-01"))
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	w.libraryTrack("Zed", "Some", "A")
	w.libraryTrack("Zed", "Some (Deluxe Edition)", "B")
	w.libraryTrack("Zed", "Whole Album", "Hit")
	w.run()
	got := ""
	for _, r := range w.feed("ann") {
		got += fmt.Sprintf("%s %s %d/%d; ", r.Name, r.State, r.OwnedCount, r.TotalTracks)
	}
	if want := "Missing none 0/10; Some partial 1/10; Hit full 1/1; Untold none 0/9; "; got != want {
		t.Fatalf("feed = %q, want %q", got, want)
	}
	if len(w.feed("bob")) != 0 {
		t.Fatal("bob sees releases of ann's artists")
	}
}

// The artist page reads a cache that nothing else refreshes.
func TestCheckRefreshesTheDiscographyCache(t *testing.T) {
	w, dz := followed(t, album("Old", "2010-01-01"))
	dz.add("1", album("Fresh", "2027-03-11"))
	w.day()
	row, err := w.st.Q().GetDiscographyCache(context.Background(), db.GetDiscographyCacheParams{Source: "deezer", ExternalArtistID: "1"})
	if err != nil || row.FetchedAt != w.now.Unix() {
		t.Fatalf("cache = %+v %v", row, err)
	}
}

func TestUnfollowedArtistsAreForgottenInTheEnd(t *testing.T) {
	w, _ := followed(t, album("Old", "2010-01-01"))
	ctx := context.Background()
	a := w.follow("ann", "deezer", "1")
	if err := w.s.Unfollow(ctx, w.users["ann"], a.ID); err != nil {
		t.Fatal(err)
	}
	w.day()
	if _, err := w.st.Q().GetFollowedArtist(ctx, a.ID); err != nil {
		t.Fatalf("forgotten too soon: %v", err)
	}
	w.now = w.now.Add(keepUnused + 24*time.Hour)
	w.run()
	if _, err := w.st.Q().GetFollowedArtist(ctx, a.ID); err == nil {
		t.Fatal("still there")
	}
	if rels, _ := w.st.Q().ListArtistReleases(ctx, a.ID); len(rels) != 0 {
		t.Fatal("releases left behind")
	}
}

func TestStartChecksSoonAfterAFollow(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed", album("Old", "2010-01-01"))
	w := newWorld(t, dz)
	done := make(chan struct{}, 8)
	dz.onDisco = func() { done <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.s.Start(ctx, 0, time.Hour)
	w.follow("ann", "deezer", "1")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no check after a follow")
	}
	cancel()
	w.s.runMu.Lock() // let the run finish before the database goes
	defer w.s.runMu.Unlock()
}

var _ Source = (*fakeSource)(nil)
var _ coverage.DiscoSource = (*fakeSource)(nil)

func TestFollowDuringACheckKeepsItsLink(t *testing.T) {
	dz, sp := newSource("deezer"), newSource("spotify")
	dz.artist("1", "Zed", album("Old", "2010-01-01"))
	sp.artist("s1", "Zed", album("Old", "2010-01-01"))
	order := sp.order
	sp.order = nil // search doesn't find them there
	w := newWorld(t, dz, sp)
	w.follow("ann", "deezer", "1")
	sp.onFind = func() {
		sp.onFind = nil
		w.follow("bob", "spotify", "s1")
	}
	w.run()
	w.now = w.now.Add(2 * time.Hour)
	w.run()
	if sp.onFind != nil {
		t.Fatal("nobody searched")
	}
	sp.order = order
	row, err := w.st.Q().GetFollowedArtistByExternal(context.Background(), db.GetFollowedArtistByExternalParams{Source: "spotify", ExternalID: "s1"})
	if err != nil || row.Name != "Zed" {
		t.Fatalf("bob's link is gone: %+v %v", row, err)
	}
}
