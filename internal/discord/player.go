package discord

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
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

	mu      sync.Mutex
	q       playback.Queue
	playing bool
	shuffle bool
	repeat  string
	volume  float64
	posMs   int64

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
	return &Player{opener: opener, log: log, changed: changed, q: playback.Queue{Index: -1}, repeat: "off", volume: 1}
}

// State is the player's state as the playback hub wants it.
func (p *Player) State() playback.State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return playback.State{
		Queue:      append([]playback.Track(nil), p.q.Items...),
		Index:      p.q.Index,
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
	return p.q.Current()
}

// Upcoming lists up to n tracks after the current one, in play order.
func (p *Player) Upcoming(n int) []playback.Track {
	p.mu.Lock()
	defer p.mu.Unlock()
	rest := p.q.Items[p.q.Index+1:]
	return append([]playback.Track(nil), rest[:min(n, len(rest))]...)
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
		if !p.closed && p.q.Index >= 0 && p.q.Index < len(p.q.Items) {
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
	if p.q.Index < 0 || p.q.Index >= len(p.q.Items) {
		return false
	}
	d := int64(p.q.Items[p.q.Index].DurationMs)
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
	if p.closed || p.q.Index < 0 || p.q.Index >= len(p.q.Items) {
		return
	}
	gen := p.gen
	id := p.q.Items[p.q.Index].ID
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
			if p.failures < len(p.q.Items) {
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

// stepLocked moves the queue position one place. False at the end with repeat off.
func (p *Player) stepLocked(dir int) bool { return p.q.Step(dir, p.repeat == "all") }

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
	if fromEnded && p.repeat == "one" && p.q.Index >= 0 {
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
		p.q = playback.Queue{Index: -1}
		p.playing = false
		p.posMs = 0
		p.failures = 0
		if st != nil {
			p.q = playback.RestoreQueue(st.Queue, st.Index)
			p.shuffle = st.Shuffle
			p.repeat = st.Repeat
			if p.repeat == "" {
				p.repeat = "off"
			}
			if st.Volume > 0 {
				p.volume = st.Volume
			}
			p.posMs = st.PositionMs
		}
		if play && p.q.Index >= 0 {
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
		p.q = playback.StartQueue(tracks, index)
		p.failures = 0
		p.shuffleLocked()
		p.playing = true
		p.loadLocked(0)
		return true
	})
}

// PlayNext puts t right after the current track and skips to it.
func (p *Player) PlayNext(t playback.Track) {
	p.do(func() bool {
		p.q.PlayNext([]playback.Track{t})
		if len(p.q.Items) > 1 {
			p.q.Index++
		}
		p.failures = 0
		p.playing = true
		p.loadLocked(0)
		return true
	})
}

// Enqueue adds t to the end.
func (p *Player) Enqueue(t playback.Track) {
	p.do(func() bool {
		p.q.Append(t)
		return true
	})
}

// QueueNext adds tracks right after the current one, leaving it playing.
func (p *Player) QueueNext(tracks []playback.Track) {
	p.do(func() bool {
		p.q.PlayNext(tracks)
		return len(tracks) > 0
	})
}

// AddToQueue adds tracks after those already queued, before the rest.
func (p *Player) AddToQueue(tracks []playback.Track) {
	p.do(func() bool {
		p.q.AddToQueue(tracks)
		return len(tracks) > 0
	})
}

// ClearQueued drops the upcoming tracks the listener queued.
func (p *Player) ClearQueued() {
	p.do(func() bool {
		n := p.q.QueuedCount()
		p.q.ClearQueued()
		return n > 0
	})
}

// Play resumes (or starts the current track).
func (p *Player) Play() {
	p.do(func() bool {
		if p.playing || p.q.Index < 0 {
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
		if p.q.Index < 0 {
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
		if p.q.Index < 0 {
			return false
		}
		if d := int64(p.q.Items[p.q.Index].DurationMs); d > 0 && ms > d {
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
		if index < 0 || index >= len(p.q.Items) {
			return false
		}
		p.q.Index = index
		p.retries = 0
		p.playing = true
		p.loadLocked(0)
		return true
	})
}

// RemoveAt drops the track at index.
func (p *Player) RemoveAt(index int) {
	p.do(func() bool {
		if index < 0 || index >= len(p.q.Items) {
			return false
		}
		wasCurrent := index == p.q.Index
		p.q.RemoveAt(index)
		if wasCurrent {
			if p.q.Index < 0 {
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
		if from < 0 || from >= len(p.q.Items) || to < 0 || to >= len(p.q.Items) || from == to {
			return false
		}
		p.q.Move(from, to)
		return true
	})
}

// ToggleShuffle flips shuffle.
func (p *Player) ToggleShuffle() {
	p.do(func() bool {
		p.shuffle = !p.shuffle
		if p.shuffle {
			p.shuffleLocked()
		} else {
			p.q.Unshuffle()
		}
		return true
	})
}

// shuffleLocked mixes the upcoming tracks when shuffle is on.
func (p *Player) shuffleLocked() {
	if p.shuffle {
		p.q.Shuffle(rand.Shuffle)
	}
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
		if cmd.Track != nil {
			p.Enqueue(*cmd.Track)
		}
	case "playNext":
		p.QueueNext(cmd.Tracks)
	case "addToQueue":
		p.AddToQueue(cmd.Tracks)
	case "clearQueued":
		p.ClearQueued()
	case "playTracks":
		p.PlayTracks(cmd.Tracks, cmd.Index)
	}
}

// waitBriefly paces the pump while the frame buffer is full.
func waitBriefly() { time.Sleep(10 * time.Millisecond) }
