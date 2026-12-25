package playback

import (
	"testing"

	"github.com/maxjb-xyz/reverb/internal/core"
)

func tracks(ids string) []Track {
	var out []Track
	for _, r := range ids {
		out = append(out, Track{Track: core.Track{ID: string(r)}})
	}
	return out
}

func ids(q Queue) string {
	s := ""
	for _, t := range q.Items {
		s += t.ID
	}
	return s
}

func check(t *testing.T, q Queue, want, current string) {
	t.Helper()
	cur, _ := q.Current()
	if ids(q) != want || cur.ID != current {
		t.Fatalf("queue = %q playing %q; want %q playing %q", ids(q), cur.ID, want, current)
	}
}

// reverse stands in for rand.Shuffle.
func reverse(n int, swap func(i, j int)) {
	for i := 0; i < n/2; i++ {
		swap(i, n-1-i)
	}
}

func TestQueue_QueuedTracksPlayBeforeTheRest(t *testing.T) {
	q := StartQueue(tracks("abcd"), 1)
	q.AddToQueue(tracks("x"))
	q.AddToQueue(tracks("y"))
	q.PlayNext(tracks("z"))
	check(t, q, "abzxycd", "b")
	q.Append(tracks("e")[0])
	check(t, q, "abzxycde", "b")
	q.ClearQueued()
	check(t, q, "abcde", "b")
}

func TestQueue_ShuffleAndBack(t *testing.T) {
	q := StartQueue(tracks("abcde"), 2)
	q.AddToQueue(tracks("x"))
	q.Shuffle(reverse)
	check(t, q, "cxedba", "c")
	q.Index = 3 // d
	q.Unshuffle()
	check(t, q, "abcde", "d")
}

func TestQueue_UnshuffleWhileAQueuedTrackPlays(t *testing.T) {
	q := StartQueue(tracks("abcd"), 1)
	q.Shuffle(reverse)
	q.AddToQueue(tracks("xy"))
	q.Index = 1
	q.Unshuffle()
	check(t, q, "abxycd", "x")
}

func TestQueue_MoveJoinsAndLeavesTheQueuedBlock(t *testing.T) {
	q := StartQueue(tracks("abcd"), 0)
	q.AddToQueue(tracks("xy"))
	q.Move(5, 1)
	check(t, q, "adxybc", "a")
	if q.QueuedCount() != 3 {
		t.Fatalf("queued = %d, want 3", q.QueuedCount())
	}
	q.Move(2, 5)
	check(t, q, "adybcx", "a")
	if q.QueuedCount() != 2 {
		t.Fatalf("queued = %d, want 2", q.QueuedCount())
	}
}

func TestQueue_RepeatDropsPlayedQueuedTracks(t *testing.T) {
	q := StartQueue(tracks("ab"), 0)
	q.AddToQueue(tracks("x"))
	q.Index = 2
	if q.Step(1, false) {
		t.Fatal("stepped past the end with repeat off")
	}
	if !q.Step(1, true) {
		t.Fatal("repeat did not start over")
	}
	check(t, q, "ab", "a")
}

func TestQueue_RestoreGivesOldQueuesPositions(t *testing.T) {
	q := RestoreQueue(tracks("abc"), 9)
	check(t, q, "abc", "c")
	q.Shuffle(reverse)
	q.Unshuffle()
	check(t, q, "abc", "c")
}

func TestQueue_RemoveKeepsTheCurrentTrack(t *testing.T) {
	q := StartQueue(tracks("abc"), 1)
	q.RemoveAt(0)
	check(t, q, "bc", "b")
	q.RemoveAt(1)
	q.RemoveAt(0)
	if q.Index != -1 || len(q.Items) != 0 {
		t.Fatalf("queue = %+v, want empty", q)
	}
}

func TestSanitizeCommand_QueueActions(t *testing.T) {
	for _, a := range []string{"playNext", "addToQueue"} {
		if sanitizeCommand(&Command{Action: a}) {
			t.Errorf("%s without tracks was accepted", a)
		}
		if !sanitizeCommand(&Command{Action: a, Tracks: tracks("a")}) {
			t.Errorf("%s with a track was refused", a)
		}
	}
	if !sanitizeCommand(&Command{Action: "clearQueued"}) {
		t.Error("clearQueued was refused")
	}
}
