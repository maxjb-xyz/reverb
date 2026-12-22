package discord

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/maxjb-xyz/reverb/internal/playback"
)

// frameMs is the length of one Opus frame Discord takes.
const frameMs = 20

// frameBuffer is how far ahead of playback a track is decoded (2 s).
const frameBuffer = 100

// Player is the bot's audio engine for one voice channel: a queue like the web
// player's, fed to Discord one 20 ms Opus frame at a time. Discord's audio
// sender calls ProvideOpusFrame every 20 ms; time only moves while it does.
type Player struct {
	opener SourceOpener
	log    *slog.Logger
	// changed is called (without the lock) after anything a viewer would see
	// changed: track, play/pause, queue, shuffle, repeat.
	changed func()

	mu       sync.Mutex
	queue    []playback.Track
	index    int
	playing  bool
	shuffle  bool
	order    []int // shuffle order of queue indices
	orderPos int
	// pins are queue indices added with "play next" and not played yet, in
	// play order. Shuffling keeps them right after the current track.
	pins   []int
	repeat string
	volume float64
	posMs  int64

	// The track being decoded. gen invalidates loads and pumps that belong to
	// an earlier track.
	gen     int
	src     FrameSource
	frames  chan []byte
	srcErr  error
	retries int
	// consecutive tracks that failed to open
	failures int
	closed   bool
}

// NewPlayer makes an empty player.
func NewPlayer(opener SourceOpener, log *slog.Logger, changed func()) *Player {
	if log == nil {
		log = slog.Default()
	}
	if changed == nil {
		changed = func() {}
	}
	return &Player{opener: opener, log: log, changed: changed, index: -1, repeat: "off", volume: 1}
}

// State is the player's state as the playback hub wants it.
func (p *Player) State() playback.State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return playback.State{
		Queue:      append([]playback.Track(nil), p.queue...),
		Index:      p.index,
		PositionMs: p.posMs,
		Playing:    p.playing,
		Shuffle:    p.shuffle,
		Repeat:     p.repeat,
		Volume:     p.volume,
	}
}

// Current is the track at the queue position, if any.
func (p *Player) Current() (playback.Track, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.index < 0 || p.index >= len(p.queue) {
		return playback.Track{}, false
	}
	return p.queue[p.index], true
}

// Upcoming lists up to n tracks after the current one, in play order.
func (p *Player) Upcoming(n int) []playback.Track {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []playback.Track
	if p.shuffle {
		for i := p.orderPos + 1; i < len(p.order) && len(out) < n; i++ {
			out = append(out, p.queue[p.order[i]])
		}
		return out
	}
	for i := p.index + 1; i < len(p.queue) && len(out) < n; i++ {
		out = append(out, p.queue[i])
	}
	return out
}

// ProvideOpusFrame implements disgo's voice.OpusFrameProvider. It never
// blocks: while paused or buffering it returns no frame and Discord sends
// silence.
func (p *Player) ProvideOpusFrame() ([]byte, error) {
	p.mu.Lock()
	if !p.playing {
		p.mu.Unlock()
		return nil, nil
	}
	if p.frames == nil {
		// Decoding stopped while playing (the audio sender was replaced
		// after a voice reconnect): pick the track up where it was.
		if !p.closed && p.index >= 0 && p.index < len(p.queue) {
			p.loadLocked(p.posMs)
		}
		p.mu.Unlock()
		return nil, nil
	}
	select {
	case f, ok := <-p.frames:
		if ok {
			p.posMs += frameMs
			p.mu.Unlock()
			return f, nil
		}
		// The track's frames ran out.
		err := p.srcErr
		if err == nil {
			err = io.EOF
		}
		// A track that ends well short of its length was cut off (the
		// upstream request dropped after a long pause, a network blip).
		if errors.Is(err, io.EOF) && p.endedEarlyLocked() {
			err = io.ErrUnexpectedEOF
		}
		changed := false
		switch {
		case errors.Is(err, io.EOF):
			changed = p.advanceLocked(1, true)
		case p.retries < 2:
			// Pick the track up where it stopped.
			p.retries++
			p.log.Warn("discord: stream broke; resuming", "err", err, "atMs", p.posMs)
			p.loadLocked(p.posMs)
		default:
			// It keeps breaking: move on (even on repeat one).
			changed = p.skipLocked()
		}
		p.mu.Unlock()
		if changed {
			p.changed()
		}
		return nil, nil
	default:
		p.mu.Unlock()
		return nil, nil // still buffering
	}
}

// endedEarlyLocked reports whether the current track stopped more than 5 s
// before its known length.
func (p *Player) endedEarlyLocked() bool {
	if p.index < 0 || p.index >= len(p.queue) {
		return false
	}
	d := int64(p.queue[p.index].DurationMs)
	return d > 0 && p.posMs+5000 < d
}

// Close implements voice.OpusFrameProvider. Discord's audio sender calls it
// when it stops (a voice reconnect, leaving), so it only stops decoding: the
// queue and position stay, and playback resumes when a new sender pulls
// frames. Shutdown ends the player for good.
func (p *Player) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopSourceLocked()
}

// Shutdown stops the player for good (the bot left the channel).
func (p *Player) Shutdown() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.playing = false
	p.stopSourceLocked()
}

func (p *Player) stopSourceLocked() {
	p.gen++
	if p.src != nil {
		p.src.Close()
		p.src = nil
	}
	p.frames = nil
	p.srcErr = nil
}

// loadLocked starts decoding the current track from startMs. The source opens
// in the background; ProvideOpusFrame plays silence until frames arrive.
func (p *Player) loadLocked(startMs int64) {
	p.stopSourceLocked()
	p.posMs = startMs
	// The track playing is no longer waiting to play next.
	p.mapPinsLocked(func(i int) int {
		if i == p.index {
			return -1
		}
		return i
	})
	if p.closed || p.index < 0 || p.index >= len(p.queue) {
		return
	}
	gen := p.gen
	id := p.queue[p.index].ID
	frames := make(chan []byte, frameBuffer)
	p.frames = frames
	go func() {
		src, err := p.opener.Open(context.Background(), id, startMs)
		p.mu.Lock()
		if gen != p.gen {
			p.mu.Unlock()
			if src != nil {
				src.Close()
			}
			return
		}
		if err != nil {
			p.log.Warn("discord: open track", "track", id, "err", err)
			p.failures++
			p.frames = nil
			changed := true
			if p.failures < len(p.queue) {
				// Skip it, even on repeat one (replaying it would fail again).
				p.skipLocked()
			} else {
				p.playing = false
			}
			p.mu.Unlock()
			if changed {
				p.changed()
			}
			return
		}
		p.failures = 0
		p.src = src
		p.mu.Unlock()
		p.pump(gen, src, frames)
	}()
}

// pump moves packets from src into frames until the track ends or is
// replaced. Closing the source (on replace) makes Next fail, ending the loop.
func (p *Player) pump(gen int, src FrameSource, frames chan []byte) {
	var err error
	for {
		var pkt []byte
		pkt, err = src.Next()
		if err != nil {
			break
		}
		// Block while the buffer is full (playback paused or ahead), but
		// give up once this track is no longer the current one.
		for sent := false; !sent; {
			p.mu.Lock()
			stale := gen != p.gen
			p.mu.Unlock()
			if stale {
				return
			}
			select {
			case frames <- pkt:
				sent = true
			default:
				waitBriefly()
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.gen {
		return
	}
	p.srcErr = err
	close(frames)
}

// step moves the queue position one place. False at the end with repeat off.
func (p *Player) stepLocked(dir int) bool {
	if len(p.queue) == 0 {
		return false
	}
	if p.shuffle && len(p.order) == len(p.queue) {
		np := p.orderPos + dir
		if np >= len(p.order) {
			if p.repeat != "all" {
				return false
			}
			np = 0
		}
		if np < 0 {
			np = 0
		}
		p.orderPos = np
		p.index = p.order[np]
		return true
	}
	ni := p.index + dir
	if ni >= len(p.queue) {
		if p.repeat != "all" {
			return false
		}
		ni = 0
	}
	if ni < 0 {
		ni = 0
	}
	p.index = ni
	return true
}

// skipLocked moves past a track that can't be played, ignoring repeat one,
// and stops at the end of the queue.
func (p *Player) skipLocked() bool {
	p.retries = 0
	if !p.stepLocked(1) {
		p.stopSourceLocked()
		p.playing = false
		p.posMs = 0
		return true
	}
	p.loadLocked(0)
	return true
}

// advanceLocked moves on a track. fromEnded is true when the current track
// finished by itself (repeat one replays it). Reports whether anything
// changed.
func (p *Player) advanceLocked(dir int, fromEnded bool) bool {
	p.retries = 0
	if fromEnded && p.repeat == "one" && p.index >= 0 {
		p.loadLocked(0)
		return true
	}
	if !p.stepLocked(dir) {
		if fromEnded {
			p.stopSourceLocked()
			p.playing = false
			p.posMs = 0
			return true
		}
		return false
	}
	p.loadLocked(0)
	return true
}

func (p *Player) rebuildShuffleLocked() {
	if !p.shuffle {
		p.order = nil
		p.orderPos = 0
		return
	}
	// The current track first, then those asked to play next, then the rest.
	p.order = make([]int, 0, len(p.queue))
	if p.index >= 0 && p.index < len(p.queue) {
		p.order = append(p.order, p.index)
	}
	for _, i := range p.pins {
		if i != p.index {
			p.order = append(p.order, i)
		}
	}
	lead := len(p.order)
	for _, i := range rand.Perm(len(p.queue)) {
		if !slices.Contains(p.order[:lead], i) {
			p.order = append(p.order, i)
		}
	}
	p.orderPos = 0
}

// do runs fn under the lock and reports the change.
func (p *Player) do(fn func() bool) {
	p.mu.Lock()
	changed := fn()
	p.mu.Unlock()
	if changed {
		p.changed()
	}
}

// Adopt takes over a session (from another device or the saved state).
func (p *Player) Adopt(st *playback.State, play bool) {
	p.do(func() bool {
		p.stopSourceLocked()
		p.queue = nil
		p.pins = nil
		p.index = -1
		p.playing = false
		p.posMs = 0
		p.failures = 0
		if st != nil {
			p.queue = append([]playback.Track(nil), st.Queue...)
			p.index = st.Index
			p.shuffle = st.Shuffle
			p.repeat = st.Repeat
			if p.repeat == "" {
				p.repeat = "off"
			}
			if st.Volume > 0 {
				p.volume = st.Volume
			}
			if p.index < 0 || p.index >= len(p.queue) {
				p.index = -1
				if len(p.queue) > 0 {
					p.index = 0
				}
			}
			p.rebuildShuffleLocked()
			p.posMs = st.PositionMs
		}
		if play && p.index >= 0 {
			p.playing = true
			p.loadLocked(p.posMs)
		}
		return true
	})
}

// PlayTracks replaces the queue and starts at index.
func (p *Player) PlayTracks(tracks []playback.Track, index int) {
	p.do(func() bool {
		if len(tracks) == 0 {
			return false
		}
		if index < 0 || index >= len(tracks) {
			index = 0
		}
		p.queue = append([]playback.Track(nil), tracks...)
		p.pins = nil
		p.index = index
		p.failures = 0
		p.rebuildShuffleLocked()
		p.playing = true
		p.loadLocked(0)
		return true
	})
}

// PlayNext puts t right after the current track and skips to it.
func (p *Player) PlayNext(t playback.Track) {
	p.do(func() bool {
		at := p.index + 1
		if at < 0 || at > len(p.queue) {
			at = len(p.queue)
		}
		p.insertLocked(at, []playback.Track{t})
		p.index = at
		p.failures = 0
		p.rebuildShuffleLocked()
		p.playing = true
		p.loadLocked(0)
		return true
	})
}

// insertLocked puts tracks into the queue at index at, moving the current
// index, the shuffle order and the pins along with their tracks. The new
// tracks are not in the shuffle order yet.
func (p *Player) insertLocked(at int, tracks []playback.Track) {
	n := len(tracks)
	q := make([]playback.Track, 0, len(p.queue)+n)
	q = append(q, p.queue[:at]...)
	q = append(q, tracks...)
	p.queue = append(q, p.queue[at:]...)
	if p.index >= at {
		p.index += n
	}
	for i, v := range p.order {
		if v >= at {
			p.order[i] = v + n
		}
	}
	p.mapPinsLocked(func(i int) int {
		if i >= at {
			return i + n
		}
		return i
	})
}

// mapPinsLocked renumbers the pins after a queue edit; -1 drops one.
func (p *Player) mapPinsLocked(f func(int) int) {
	var pins []int
	for _, i := range p.pins {
		if j := f(i); j >= 0 {
			pins = append(pins, j)
		}
	}
	p.pins = pins
}

// Enqueue adds t to the end.
func (p *Player) Enqueue(t playback.Track) { p.EnqueueAll([]playback.Track{t}) }

// EnqueueAll adds tracks to the end, up to the queue limit.
func (p *Player) EnqueueAll(tracks []playback.Track) {
	p.do(func() bool {
		tracks = p.roomForLocked(tracks)
		if len(tracks) == 0 {
			return false
		}
		if p.index < 0 {
			p.index = 0
			p.rebuildShuffleLocked()
		}
		for _, t := range tracks {
			p.queue = append(p.queue, t)
			if !p.shuffle {
				continue
			}
			last := len(p.queue) - 1
			if last == 0 {
				p.order, p.orderPos = []int{0}, 0
				continue
			}
			// Shuffle the new track in among those not yet played, but behind
			// the ones asked to play next.
			from := p.orderPos + 1
			for i := from; i < len(p.order); i++ {
				if slices.Contains(p.pins, p.order[i]) {
					from = i + 1
				}
			}
			p.order = slices.Insert(p.order, from+rand.IntN(len(p.order)-from+1), last)
		}
		return true
	})
}

// QueueNext puts tracks right after the current one, in order, without
// skipping to them. They play next even while shuffling.
func (p *Player) QueueNext(tracks []playback.Track) {
	p.do(func() bool {
		tracks = p.roomForLocked(tracks)
		if len(tracks) == 0 {
			return false
		}
		if p.index < 0 {
			// Nothing queued: the first one becomes the current track.
			p.index = 0
			p.queue = append([]playback.Track(nil), tracks...)
			p.pins = nil
			for i := 1; i < len(tracks); i++ {
				p.pins = append(p.pins, i)
			}
			p.rebuildShuffleLocked()
			return true
		}
		at := p.index + 1
		p.insertLocked(at, tracks)
		fresh := make([]int, len(tracks))
		for i := range fresh {
			fresh[i] = at + i
		}
		p.pins = append(append([]int(nil), fresh...), p.pins...)
		if p.shuffle {
			p.order = slices.Insert(p.order, p.orderPos+1, fresh...)
		}
		return true
	})
}

// roomForLocked cuts tracks to what still fits: the session refuses a state
// with a longer queue.
func (p *Player) roomForLocked(tracks []playback.Track) []playback.Track {
	room := max(0, playback.MaxQueue-len(p.queue))
	if len(tracks) > room {
		p.log.Warn("discord: queue is full", "dropped", len(tracks)-room)
		return tracks[:room]
	}
	return tracks
}

// Play resumes (or starts the current track).
func (p *Player) Play() {
	p.do(func() bool {
		if p.playing || p.index < 0 {
			return false
		}
		p.playing = true
		if p.frames == nil {
			p.loadLocked(p.posMs)
		}
		return true
	})
}

// Pause stops sending audio, keeping the place.
func (p *Player) Pause() {
	p.do(func() bool {
		if !p.playing {
			return false
		}
		p.playing = false
		return true
	})
}

// Toggle flips play/pause.
func (p *Player) Toggle() {
	p.mu.Lock()
	playing := p.playing
	p.mu.Unlock()
	if playing {
		p.Pause()
	} else {
		p.Play()
	}
}

// Next skips to the next track.
func (p *Player) Next() {
	p.do(func() bool { return p.advanceLocked(1, false) })
}

// Prev restarts the track if more than 3 s in, else goes back one.
func (p *Player) Prev() {
	p.do(func() bool {
		if p.index < 0 {
			return false
		}
		if p.posMs <= 3000 {
			p.stepLocked(-1) // at the first track this stays put: a restart
		}
		p.retries = 0
		p.loadLocked(0)
		return true
	})
}

// SeekTo moves within the current track.
func (p *Player) SeekTo(ms int64) {
	p.do(func() bool {
		if p.index < 0 {
			return false
		}
		if d := int64(p.queue[p.index].DurationMs); d > 0 && ms > d {
			ms = d
		}
		if ms < 0 {
			ms = 0
		}
		p.retries = 0
		if p.playing {
			p.loadLocked(ms)
		} else {
			p.stopSourceLocked()
			p.posMs = ms
		}
		return true
	})
}

// JumpTo plays the track at index.
func (p *Player) JumpTo(index int) {
	p.do(func() bool {
		if index < 0 || index >= len(p.queue) {
			return false
		}
		p.index = index
		if p.shuffle {
			for i, v := range p.order {
				if v == index {
					p.orderPos = i
				}
			}
		}
		// Jumping past a track that was to play next gives it up.
		p.mapPinsLocked(func(i int) int {
			if p.shuffle && slices.Index(p.order, i) < p.orderPos || !p.shuffle && i < index {
				return -1
			}
			return i
		})
		p.retries = 0
		p.playing = true
		p.loadLocked(0)
		return true
	})
}

// RemoveAt drops the track at index.
func (p *Player) RemoveAt(index int) {
	p.do(func() bool {
		if index < 0 || index >= len(p.queue) {
			return false
		}
		wasCurrent := index == p.index
		p.queue = append(p.queue[:index:index], p.queue[index+1:]...)
		p.mapPinsLocked(func(i int) int {
			switch {
			case i == index:
				return -1
			case i > index:
				return i - 1
			}
			return i
		})
		if index < p.index {
			p.index--
		}
		if p.index >= len(p.queue) {
			p.index = len(p.queue) - 1
		}
		p.rebuildShuffleLocked()
		if wasCurrent {
			if p.index < 0 {
				p.stopSourceLocked()
				p.playing = false
			} else {
				p.loadLocked(0)
			}
		}
		return true
	})
}

// MoveItem moves a queue entry, keeping the current track playing.
func (p *Player) MoveItem(from, to int) {
	p.do(func() bool {
		if from < 0 || from >= len(p.queue) || to < 0 || to >= len(p.queue) || from == to {
			return false
		}
		curIdx := p.index
		t := p.queue[from]
		q := append(p.queue[:from:from], p.queue[from+1:]...)
		q = append(q[:to:to], append([]playback.Track{t}, q[to:]...)...)
		p.queue = q
		// Follow entries by position (duplicates share ids).
		moved := func(i int) int {
			switch {
			case from == i:
				return to
			case from < i && to >= i:
				return i - 1
			case from > i && to <= i:
				return i + 1
			}
			return i
		}
		p.index = moved(curIdx)
		p.mapPinsLocked(moved)
		p.rebuildShuffleLocked()
		return true
	})
}

// ToggleShuffle flips shuffle.
func (p *Player) ToggleShuffle() {
	p.do(func() bool {
		p.shuffle = !p.shuffle
		p.rebuildShuffleLocked()
		return true
	})
}

// CycleRepeat goes off -> all -> one -> off.
func (p *Player) CycleRepeat() {
	p.do(func() bool {
		switch p.repeat {
		case "off":
			p.repeat = "all"
		case "all":
			p.repeat = "one"
		default:
			p.repeat = "off"
		}
		return true
	})
}

// SetVolume stores the volume the session reports. Listeners set their own
// volume for the bot in Discord, so the audio is not scaled.
func (p *Player) SetVolume(v float64) {
	p.do(func() bool {
		if v < 0 || v > 1 {
			return false
		}
		p.volume = v
		return true
	})
}

// Apply runs a remote control command from the session.
func (p *Player) Apply(cmd *playback.Command) {
	switch cmd.Action {
	case "play":
		p.Play()
	case "pause":
		p.Pause()
	case "toggle":
		p.Toggle()
	case "next":
		p.Next()
	case "prev":
		p.Prev()
	case "seek":
		p.SeekTo(cmd.PositionMs)
	case "setVolume":
		p.SetVolume(cmd.Volume)
	case "toggleShuffle":
		p.ToggleShuffle()
	case "cycleRepeat":
		p.CycleRepeat()
	case "jumpTo":
		p.JumpTo(cmd.Index)
	case "removeAt":
		p.RemoveAt(cmd.Index)
	case "moveItem":
		p.MoveItem(cmd.From, cmd.To)
	case "enqueue":
		p.EnqueueAll(cmd.QueueTracks())
	case "enqueueNext":
		p.QueueNext(cmd.QueueTracks())
	case "playTracks":
		p.PlayTracks(cmd.Tracks, cmd.Index)
	}
}

// waitBriefly paces the pump while the frame buffer is full.
func waitBriefly() { time.Sleep(10 * time.Millisecond) }
