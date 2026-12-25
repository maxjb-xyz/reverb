// Package loudness works out how much to turn each song up or down so that
// songs play equally loud. It uses the ReplayGain tags already in the files and
// measures the rest with ffmpeg, in the background and only for songs somebody
// is about to hear.
package loudness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/maxjb-xyz/reverb/internal/store/db"
)

const (
	// Target is the loudness songs are brought to, in LUFS: what Spotify and
	// YouTube use.
	Target = -14.0
	// replayGainReference is the loudness ReplayGain 2 tags aim for.
	replayGainReference = -18.0

	maxGain = 12.0
	minGain = -24.0

	// silence: ffmpeg reports -70 LUFS for a file with nothing to measure.
	silence = -69.0

	queueSize      = 64
	measureTimeout = 3 * time.Minute
	retryAfter     = 24 * time.Hour
	maxBytes       = 1 << 30
)

// ErrUnavailable means ffmpeg isn't installed, so nothing can be measured.
var ErrUnavailable = errors.New("loudness: ffmpeg not available")

// Querier is the store surface the service needs.
type Querier interface {
	ListTrackLoudness(ctx context.Context, ids []string) ([]db.TrackLoudness, error)
	UpsertTrackLoudness(ctx context.Context, arg db.UpsertTrackLoudnessParams) error
}

// TagSource reads a song's ReplayGain track gain in dB. ok is false when the
// song has no tag.
type TagSource func(ctx context.Context, id string) (gain float64, ok bool, err error)

// AudioSource opens a library song's audio.
type AudioSource func(ctx context.Context, id, suffix string) (name string, audio io.ReadCloser, err error)

// Measurer returns a file's integrated loudness in LUFS.
type Measurer func(ctx context.Context, path string) (float64, error)

// Service serves stored gains and fills in missing ones.
type Service struct {
	q       Querier
	tags    TagSource
	audio   AudioSource
	measure Measurer
	now     func() time.Time

	mu      sync.Mutex
	pending map[string]bool
	queue   chan string
}

// New builds the service. tags and audio may be nil.
func New(q Querier, tags TagSource, audio AudioSource, measure Measurer, now func() time.Time) *Service {
	return &Service{q: q, tags: tags, audio: audio, measure: measure, now: now,
		pending: map[string]bool{}, queue: make(chan string, queueSize)}
}

// Start measures queued songs one at a time until ctx ends.
func (s *Service) Start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case id := <-s.queue:
				s.fill(ctx, id)
				s.mu.Lock()
				delete(s.pending, id)
				s.mu.Unlock()
			}
		}
	}()
}

// Gains returns the known gains in dB by song id, and which songs are being
// worked out now: ask again for those in a few seconds. Songs in neither can't
// be measured and should play as they are.
func (s *Service) Gains(ctx context.Context, ids []string) (map[string]float64, []string, error) {
	gains, pending := map[string]float64{}, []string{}
	if len(ids) == 0 {
		return gains, pending, nil
	}
	rows, err := s.q.ListTrackLoudness(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	failed := map[string]bool{}
	for _, r := range rows {
		if r.Error == "" {
			gains[r.LibraryTrackID] = r.GainDb
		} else if s.now().Unix()-r.MeasuredAt < int64(retryAfter/time.Second) {
			failed[r.LibraryTrackID] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if _, ok := gains[id]; ok || failed[id] || id == "" {
			continue
		}
		if !s.pending[id] {
			select {
			case s.queue <- id:
				s.pending[id] = true
			default: // busy: the next ask will queue it
			}
		}
		pending = append(pending, id)
	}
	return gains, pending, nil
}

func (s *Service) fill(ctx context.Context, id string) {
	gain, source, err := s.work(ctx, id)
	if ctx.Err() != nil {
		return
	}
	row := db.UpsertTrackLoudnessParams{LibraryTrackID: id, Source: source, MeasuredAt: s.now().Unix()}
	if err != nil {
		row.Error = err.Error()
		if !errors.Is(err, ErrUnavailable) {
			log.Printf("loudness: %s: %v", id, err)
		}
	} else {
		row.GainDb = math.Max(minGain, math.Min(maxGain, gain))
	}
	if err := s.q.UpsertTrackLoudness(ctx, row); err != nil {
		log.Printf("loudness: store %s: %v", id, err)
	}
}

func (s *Service) work(ctx context.Context, id string) (gain float64, source string, err error) {
	if s.tags != nil {
		if g, ok, err := s.tags(ctx, id); err == nil && ok {
			return g + (Target - replayGainReference), "tag", nil
		}
	}
	if s.audio == nil || s.measure == nil {
		return 0, "measured", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, measureTimeout)
	defer cancel()
	_, audio, err := s.audio(ctx, id, "")
	if err != nil {
		return 0, "measured", err
	}
	defer audio.Close()
	path := ""
	if f, ok := audio.(*os.File); ok {
		path = f.Name()
	} else {
		tmp, err := os.CreateTemp("", "reverb-loudness-*")
		if err != nil {
			return 0, "measured", err
		}
		defer os.Remove(tmp.Name())
		_, err = io.Copy(tmp, io.LimitReader(audio, maxBytes))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return 0, "measured", err
		}
		path = tmp.Name()
	}
	lufs, err := s.measure(ctx, path)
	if err != nil {
		return 0, "measured", err
	}
	if lufs <= silence {
		return 0, "measured", nil
	}
	return Target - lufs, "measured", nil
}

// FFmpeg measures with ffmpeg's EBU R128 filter. An empty path uses the ffmpeg
// on PATH.
func FFmpeg(ffmpegPath string) Measurer {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	return func(ctx context.Context, path string) (float64, error) {
		if _, err := exec.LookPath(ffmpegPath); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		cmd := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-nostats", "-nostdin",
			"-threads", "1", "-i", "file:"+path, "-map", "0:a:0", "-af", "ebur128=framelog=quiet", "-f", "null", "-")
		out, err := cmd.CombinedOutput()
		if err != nil {
			return 0, fmt.Errorf("ffmpeg: %w", err)
		}
		return parseIntegrated(string(out))
	}
}

var integrated = regexp.MustCompile(`(?m)^\s*I:\s+(-?[0-9.]+|-inf|nan) LUFS`)

func parseIntegrated(out string) (float64, error) {
	all := integrated.FindAllStringSubmatch(out, -1)
	if len(all) == 0 {
		return 0, errors.New("no loudness in ffmpeg output")
	}
	v := all[len(all)-1][1]
	if v == "-inf" || v == "nan" {
		return silence, nil
	}
	return strconv.ParseFloat(v, 64)
}
