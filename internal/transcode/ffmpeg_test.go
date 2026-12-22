package transcode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not installed")
		}
	}
}

// makeAudio renders seconds of a tone with the given output arguments.
func makeAudio(t *testing.T, name string, seconds float64, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	all := append([]string{"-loglevel", "error", "-f", "lavfi", "-i", "sine=440:duration=" + strconv.FormatFloat(seconds, 'f', -1, 64)}, args...)
	if out, err := exec.Command("ffmpeg", append(all, path)...).CombinedOutput(); err != nil {
		t.Fatalf("make %s: %v %s", name, err, out)
	}
	return path
}

func probe(t *testing.T, path string) map[string]string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries",
		"stream=codec_name,sample_rate,channels:format=duration", "-of", "default=nw=1", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, l := range strings.Fields(string(out)) {
		k, v, _ := strings.Cut(l, "=")
		m[k] = v
	}
	return m
}

func TestFFmpegMakesPlayableM4A(t *testing.T) {
	needFFmpeg(t)
	for _, c := range []struct {
		name           string
		args           []string
		rate, channels string
	}{
		{"cd.flac", []string{"-ac", "2"}, "44100", "2"},
		{"it's a \"song\"; -y.flac", nil, "44100", "1"},
		{"surround.flac", []string{"-ac", "6", "-ar", "96000"}, "48000", "2"},
		// Variable bitrate without a length header: players guess its length wrong.
		{"vbr.mp3", []string{"-q:a", "9", "-write_xing", "0"}, "44100", "1"},
		// Index at the end, so it can't be read from a pipe.
		{"alac.m4a", []string{"-c:a", "alac"}, "44100", "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := makeAudio(t, c.name, 7.5, c.args...)
			s := newService(t, Options{MaxBytes: 1 << 30})
			f, _, err := s.Get(context.Background(), Source{ID: c.name, Version: c.name, Open: func(context.Context) (io.ReadCloser, error) {
				return os.Open(in)
			}}, 96)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			p := probe(t, f.Name())
			if p["codec_name"] != "aac" || p["sample_rate"] != c.rate || p["channels"] != c.channels {
				t.Fatalf("probe = %v", p)
			}
			if d, _ := strconv.ParseFloat(p["duration"], 64); math.Abs(d-7.5) > 0.1 {
				t.Fatalf("duration = %v, want 7.5", d)
			}
			b, err := io.ReadAll(f)
			if err != nil {
				t.Fatal(err)
			}
			moov, mdat := bytes.Index(b, []byte("moov")), bytes.Index(b, []byte("mdat"))
			if moov < 0 || mdat < moov {
				t.Fatalf("index is not at the front: moov %d, mdat %d", moov, mdat)
			}
		})
	}
}

func TestFFmpegIsRepeatable(t *testing.T) {
	needFFmpeg(t)
	in := makeAudio(t, "a.flac", 2)
	var got [2][]byte
	for i := range got {
		out := filepath.Join(t.TempDir(), "o.tmp")
		if err := FFmpeg("")(context.Background(), in, out, 160); err != nil {
			t.Fatal(err)
		}
		got[i], _ = os.ReadFile(out)
	}
	if !bytes.Equal(got[0], got[1]) {
		t.Fatal("the same song gave different bytes")
	}
}

func TestFFmpegMissingOrBrokenInputFallsBack(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.mp3")
	if err := os.WriteFile(bad, []byte("not audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newService(t, Options{Encode: FFmpeg("/nonexistent/ffmpeg")})
	if _, _, err := s.Get(context.Background(), Source{ID: "x", Version: "x", Path: bad}, 96); !errors.Is(err, ErrUseOriginal) {
		t.Fatalf("missing ffmpeg: %v", err)
	}
	needFFmpeg(t)
	s = newService(t, Options{})
	if _, _, err := s.Get(context.Background(), Source{ID: "x", Version: "x", Path: bad}, 96); !errors.Is(err, ErrUseOriginal) {
		t.Fatalf("broken input: %v", err)
	}
}
