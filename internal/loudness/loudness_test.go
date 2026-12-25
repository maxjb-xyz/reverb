package loudness

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/l.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	return st
}

func body() AudioSource {
	return func(context.Context, string, string) (string, io.ReadCloser, error) {
		return "song.mp3", io.NopCloser(strings.NewReader("audio")), nil
	}
}

// settle asks until nothing is pending.
func settle(t *testing.T, s *Service, ids ...string) map[string]float64 {
	t.Helper()
	for i := 0; i < 500; i++ {
		g, pending, err := s.Gains(context.Background(), ids)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			return g
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("never settled")
	return nil
}

func TestGains_TagsFirstThenMeasured(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tags := func(_ context.Context, id string) (float64, bool, error) { return -9.5, id == "tagged", nil }
	measured := 0
	var tmp string
	measure := func(_ context.Context, path string) (float64, error) {
		measured++
		tmp = path
		if b, err := os.ReadFile(path); err != nil || string(b) != "audio" {
			t.Errorf("measured file = %q, %v", b, err)
		}
		return -8, nil
	}
	s := New(testStore(t).Q(), tags, body(), measure, time.Now)
	s.Start(ctx)
	g := settle(t, s, "tagged", "plain")
	if g["tagged"] != -5.5 { // ReplayGain aims at -18 LUFS, we play at -14
		t.Errorf("tagged gain = %v, want -5.5", g["tagged"])
	}
	if g["plain"] != -6 {
		t.Errorf("measured gain = %v, want -6", g["plain"])
	}
	settle(t, s, "tagged", "plain")
	if measured != 1 {
		t.Errorf("measured %d times, want once", measured)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}
}

func TestGains_FailureIsRememberedThenRetried(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	at := time.Unix(1_800_000_000, 0)
	fail := errors.New("broken file")
	calls := 0
	s := New(testStore(t).Q(), nil, body(), func(context.Context, string) (float64, error) {
		calls++
		return -20, fail
	}, func() time.Time { return at })
	s.Start(ctx)
	if g := settle(t, s, "x"); len(g) != 0 || calls != 1 {
		t.Fatalf("gains %v after %d calls", g, calls)
	}
	settle(t, s, "x")
	if calls != 1 {
		t.Fatalf("retried at once (%d calls)", calls)
	}
	at, fail = at.Add(25*time.Hour), nil
	if g := settle(t, s, "x"); g["x"] != 6 {
		t.Fatalf("a day later gains = %v, want 6 dB", g)
	}
}

func TestGains_ExtremesAreCappedAndSilenceLeftAlone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lufs := map[string]float64{"quiet": -50, "loud": 30, "silent": -70}
	cur := ""
	audio := func(_ context.Context, id, _ string) (string, io.ReadCloser, error) {
		cur = id
		return "x", io.NopCloser(strings.NewReader("")), nil
	}
	s := New(testStore(t).Q(), nil, audio, func(context.Context, string) (float64, error) { return lufs[cur], nil }, time.Now)
	s.Start(ctx)
	g := settle(t, s, "quiet", "loud", "silent")
	if g["quiet"] != maxGain || g["loud"] != minGain || g["silent"] != 0 {
		t.Fatalf("gains = %v", g)
	}
}

func TestParseIntegrated(t *testing.T) {
	const out = `[Parsed_ebur128_0 @ 0x1] Summary:

  Integrated loudness:
    I:         -11.3 LUFS
    Threshold: -21.5 LUFS

  Loudness range:
    LRA:         5.1 LU
`
	if v, err := parseIntegrated(out); err != nil || v != -11.3 {
		t.Fatalf("= %v, %v", v, err)
	}
	if _, err := parseIntegrated("nothing here"); err == nil {
		t.Fatal("want an error without a summary")
	}
}

func TestFFmpeg_MeasuresARealFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	p := filepath.Join(t.TempDir(), "tone.wav")
	// A full-scale 1 kHz sine measures about -3 LUFS per channel; at -20 dB, -23.
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i",
		"aevalsrc=0.1*sin(2*PI*1000*t):s=48000:d=5", p).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	v, err := FFmpeg("")(context.Background(), p)
	if err != nil || math.Abs(v+23) > 1 {
		t.Fatalf("loudness = %v, %v; want about -23", v, err)
	}
	if _, err := FFmpeg("no-such-ffmpeg")(context.Background(), p); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing ffmpeg = %v", err)
	}
}
