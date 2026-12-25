package playback

import "sort"

// Queue is a play order: whatever sits after Index plays next, shuffled or not.
// It follows the same rules as the web player's queue (web/src/lib/playQueue.ts)
// so a session handed from one device to another keeps its order:
//
//	[ ...played, current, ...queued by the listener, ...rest of the context ]
//
// Tracks the listener queued carry Queued and play before the rest. Context
// tracks remember their place in the original list (Pos), so turning shuffle
// off can restore it.
type Queue struct {
	Items []Track
	Index int // -1 when empty
}

func (q *Queue) clampIndex(i int) int {
	if len(q.Items) == 0 {
		return -1
	}
	return min(max(i, 0), len(q.Items)-1)
}

func (q *Queue) nextPos() int {
	next := 0
	for _, t := range q.Items {
		if t.Pos != nil && *t.Pos >= next {
			next = *t.Pos + 1
		}
	}
	return next
}

func inContext(t Track, pos int) Track {
	t.Queued, t.Pos = false, &pos
	return t
}

func asQueued(t Track) Track {
	t.Queued, t.Pos = true, nil
	return t
}

// StartQueue makes a new queue from a list of tracks.
func StartQueue(tracks []Track, index int) Queue {
	q := Queue{Items: make([]Track, len(tracks))}
	for i, t := range tracks {
		q.Items[i] = inContext(t, i)
	}
	q.Index = q.clampIndex(index)
	return q
}

// RestoreQueue takes over a queue from another device, order and all. Queues
// saved before tracks remembered their place get one now.
func RestoreQueue(items []Track, index int) Queue {
	q := Queue{Items: append([]Track(nil), items...)}
	known := false
	for _, t := range items {
		known = known || t.Pos != nil
	}
	if !known {
		for i, t := range q.Items {
			if !t.Queued {
				q.Items[i] = inContext(t, i)
			}
		}
	}
	q.Index = q.clampIndex(index)
	return q
}

// Current is the track at the queue position, if any.
func (q *Queue) Current() (Track, bool) {
	if q.Index < 0 || q.Index >= len(q.Items) {
		return Track{}, false
	}
	return q.Items[q.Index], true
}

// QueuedCount is how many tracks right after the current one the listener queued.
func (q *Queue) QueuedCount() int {
	n := 0
	for i := q.Index + 1; i < len(q.Items) && q.Items[i].Queued; i++ {
		n++
	}
	return n
}

func (q *Queue) insertQueued(tracks []Track, at int) {
	if len(tracks) == 0 {
		return
	}
	if len(q.Items) == 0 {
		*q = StartQueue(tracks, 0)
		return
	}
	items := make([]Track, 0, len(q.Items)+len(tracks))
	items = append(items, q.Items[:at]...)
	for _, t := range tracks {
		items = append(items, asQueued(t))
	}
	q.Items = append(items, q.Items[at:]...)
}

// PlayNext queues tracks right after the current one.
func (q *Queue) PlayNext(tracks []Track) { q.insertQueued(tracks, q.Index+1) }

// AddToQueue queues tracks after those already queued, before the rest.
func (q *Queue) AddToQueue(tracks []Track) { q.insertQueued(tracks, q.Index+1+q.QueuedCount()) }

// ClearQueued drops the upcoming tracks the listener queued.
func (q *Queue) ClearQueued() {
	n := q.QueuedCount()
	at := q.Index + 1
	q.Items = append(q.Items[:at:at], q.Items[at+n:]...)
}

// Append continues the context: the track goes to the very end.
func (q *Queue) Append(t Track) {
	q.Items = append(q.Items[:len(q.Items):len(q.Items)], inContext(t, q.nextPos()))
	if q.Index < 0 {
		q.Index = 0
	}
}

// RemoveAt drops one entry.
func (q *Queue) RemoveAt(i int) {
	if i < 0 || i >= len(q.Items) {
		return
	}
	q.Items = append(q.Items[:i:i], q.Items[i+1:]...)
	if i < q.Index {
		q.Index--
	}
	q.Index = q.clampIndex(q.Index)
}

// Move moves one entry; the current track stays current.
func (q *Queue) Move(from, to int) {
	n := len(q.Items)
	if from < 0 || from >= n || to < 0 || to >= n || from == to {
		return
	}
	item := q.Items[from]
	rest := append(q.Items[:from:from], q.Items[from+1:]...)
	q.Items = append(rest[:to:to], append([]Track{item}, rest[to:]...)...)
	// Follow the current entry by position: duplicates share ids.
	switch {
	case from == q.Index:
		q.Index = to
	case from < q.Index && to >= q.Index:
		q.Index--
	case from > q.Index && to <= q.Index:
		q.Index++
	}
	// Dropped into the queued block an entry joins it; dragged out, it leaves.
	if to > q.Index {
		after := to+1 < n && q.Items[to+1].Queued
		before := to-1 > q.Index && q.Items[to-1].Queued
		joins := after || (item.Queued && (before || to == q.Index+1))
		switch {
		case joins && !item.Queued:
			q.Items[to].Queued = true
		case !joins && item.Queued:
			pos := q.nextPos()
			if item.Pos != nil {
				pos = *item.Pos
			}
			q.Items[to] = inContext(item, pos)
		}
	}
}

// Shuffle mixes everything the context still has to offer behind the current
// track; queued tracks stay next. shuffle is rand.Shuffle or a test stand-in.
func (q *Queue) Shuffle(shuffle func(n int, swap func(i, j int))) {
	cur, ok := q.Current()
	if !ok {
		return
	}
	items := append([]Track{cur}, q.Items[q.Index+1:q.Index+1+q.QueuedCount()]...)
	var rest []Track
	for i, t := range q.Items {
		if i != q.Index && !t.Queued {
			rest = append(rest, t)
		}
	}
	shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	q.Items, q.Index = append(items, rest...), 0
}

// Unshuffle puts the context back in order, continuing from the current track.
func (q *Queue) Unshuffle() {
	cur, ok := q.Current()
	if !ok {
		return
	}
	queued := append([]Track(nil), q.Items[q.Index+1:q.Index+1+q.QueuedCount()]...)
	place := -1
	// A queued track has no place of its own: carry on after the last context
	// track that played before it.
	for i := q.Index; i >= 0; i-- {
		if !q.Items[i].Queued && q.Items[i].Pos != nil {
			place = *q.Items[i].Pos
			break
		}
	}
	var before, after []Track
	for i, t := range q.Items {
		if i == q.Index || t.Queued {
			continue
		}
		if t.Pos != nil && *t.Pos <= place {
			before = append(before, t)
		} else {
			after = append(after, t)
		}
	}
	byPos := func(ts []Track) func(i, j int) bool {
		return func(i, j int) bool {
			a, b := ts[i].Pos, ts[j].Pos
			return a != nil && (b == nil || *a < *b)
		}
	}
	sort.SliceStable(before, byPos(before))
	sort.SliceStable(after, byPos(after))
	q.Index = len(before)
	q.Items = append(append(append(before, cur), queued...), after...)
}

// Step moves the position one place. At the end it starts over when repeat is
// set (queued tracks were for one play and do not come around again), and
// otherwise reports false.
func (q *Queue) Step(dir int, repeat bool) bool {
	if len(q.Items) == 0 {
		return false
	}
	ni := q.Index + dir
	if ni >= len(q.Items) {
		if !repeat {
			return false
		}
		var context []Track
		for _, t := range q.Items {
			if !t.Queued {
				context = append(context, t)
			}
		}
		if len(context) > 0 {
			q.Items = context
		}
		q.Index = 0
		return true
	}
	q.Index = max(0, ni)
	return true
}
