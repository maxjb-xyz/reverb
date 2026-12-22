package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/transcode"
)

// describedLibrary is a fakeLibrary that can say what file is behind a track.
type describedLibrary struct {
	*fakeLibrary
	file library.SourceFile
	err  error
}

func (d *describedLibrary) SourceFile(context.Context, string) (library.SourceFile, error) {
	return d.file, d.err
}

func qualityServer(t *testing.T, lib library.LibraryAdapter, enc transcode.Encoder) (*Server, *http.Cookie) {
	t.Helper()
	srv, cookie := stubLibTestServer(t, lib)
	tc, err := transcode.New(transcode.Options{Dir: t.TempDir(), MaxBytes: 1 << 30, Encode: enc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tc.Close)
	srv.deps.Transcode = tc
	return srv, cookie
}

func getStream(srv *Server, cookie *http.Cookie, method, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func fakeEncoder(runs *atomic.Int32) transcode.Encoder {
	return func(_ context.Context, _, out string, _ int) error {
		runs.Add(1)
		return os.WriteFile(out, []byte("0123456789"), 0o600)
	}
}

func TestStreamQualityServesRangesOfTheTranscode(t *testing.T) {
	var runs atomic.Int32
	lib := &describedLibrary{fakeLibrary: &fakeLibrary{}, file: library.SourceFile{Suffix: "flac", BitRate: 900, Version: "v1"}}
	srv, cookie := qualityServer(t, lib, fakeEncoder(&runs))

	rec := getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=normal")
	etag := rec.Header().Get("ETag")
	if rec.Code != 200 || rec.Body.String() != "0123456789" || rec.Header().Get("Content-Length") != "10" ||
		rec.Header().Get("Content-Type") != "audio/mp4" || rec.Header().Get(qualityHeader) != "normal" ||
		rec.Header().Get("Accept-Ranges") != "bytes" || etag == "" {
		t.Fatalf("full: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	rec = getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=normal", "Range", "bytes=0-1", "If-Range", etag)
	if rec.Code != 206 || rec.Body.String() != "01" || rec.Header().Get("Content-Range") != "bytes 0-1/10" || rec.Header().Get(qualityHeader) != "normal" {
		t.Fatalf("range: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	if rec = getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=normal", "Range", "bytes=50-"); rec.Code != 416 {
		t.Fatalf("past the end: %d", rec.Code)
	}
	rec = getStream(srv, cookie, http.MethodHead, "/api/v1/stream/t1?quality=normal")
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != "10" {
		t.Fatalf("HEAD: %d %v", rec.Code, rec.Header())
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}
	// A replaced file must not play from the old copy.
	lib.file.Version = "v2"
	if rec = getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=normal"); rec.Header().Get("ETag") == etag || runs.Load() != 2 {
		t.Fatalf("stale transcode after the file changed (runs %d)", runs.Load())
	}
}

func TestStreamQualitySendsOriginal(t *testing.T) {
	flac := library.SourceFile{Suffix: "flac", BitRate: 900, Version: "v"}
	fails := func(context.Context, string, string, int) error { return errors.New("no ffmpeg") }
	for name, c := range map[string]struct {
		query string
		file  library.SourceFile
		enc   transcode.Encoder
	}{
		"no quality":        {"", flac, nil},
		"asked for it":      {"?quality=original", flac, nil},
		"already small":     {"?quality=high", library.SourceFile{Suffix: "mp3", BitRate: 192, Version: "v"}, nil},
		"conversion failed": {"?quality=low", flac, fails},
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			enc := c.enc
			if enc == nil {
				enc = fakeEncoder(&runs)
			}
			lib := &describedLibrary{fakeLibrary: &fakeLibrary{}, file: c.file}
			srv, cookie := qualityServer(t, lib, enc)
			rec := getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1"+c.query, "Range", "bytes=0-3")
			if rec.Code != 206 || rec.Body.String() != "abcd" || rec.Header().Get(qualityHeader) != "original" ||
				rec.Header().Get("Content-Type") != "audio/mpeg" || rec.Header().Get("Content-Range") != "bytes 0-3/100" {
				t.Fatalf("%d %q %v", rec.Code, rec.Body, rec.Header())
			}
			if lib.lastRange != "bytes=0-3" || runs.Load() != 0 {
				t.Fatalf("range upstream %q, runs %d", lib.lastRange, runs.Load())
			}
		})
	}
}

func TestStreamFallbackDoesNotResumeATranscodeWithOriginalBytes(t *testing.T) {
	lib := &describedLibrary{fakeLibrary: &fakeLibrary{}, file: library.SourceFile{Suffix: "flac", Version: "v"}}
	srv, cookie := qualityServer(t, lib, func(context.Context, string, string, int) error { return errors.New("boom") })
	rec := getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=low", "Range", "bytes=50-", "If-Range", `"old"`)
	if rec.Code != 200 || lib.lastRange != "" {
		t.Fatalf("code %d, range upstream %q; want the whole file", rec.Code, lib.lastRange)
	}
}

func TestStreamQualityErrors(t *testing.T) {
	var runs atomic.Int32
	lib := &describedLibrary{fakeLibrary: &fakeLibrary{}}
	srv, cookie := qualityServer(t, lib, fakeEncoder(&runs))
	if rec := getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=best"); rec.Code != 400 {
		t.Fatalf("unknown quality: %d", rec.Code)
	}
	if rec := getStream(srv, nil, http.MethodGet, "/api/v1/stream/t1?quality=low"); rec.Code != 401 {
		t.Fatalf("no session: %d", rec.Code)
	}
	lib.err = core.ErrLibraryItemNotFound
	if rec := getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=low"); rec.Code != 404 {
		t.Fatalf("unknown track: %d", rec.Code)
	}
	lib.err = errors.New("down")
	if rec := getStream(srv, cookie, http.MethodGet, "/api/v1/stream/t1?quality=low"); rec.Code != 502 {
		t.Fatalf("library down: %d", rec.Code)
	}
}

func TestStreamErrorHidesLibraryCredentials(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("refused") })}
	_, err := client.Get("http://nd/rest/stream?t=secrettoken")
	srv, cookie := stubLibTestServer(t, &stubLibrary{streamErr: err})
	rec := doAuthed(t, srv, http.MethodGet, "/api/v1/stream/t1", cookie)
	if rec.Code != 502 || strings.Contains(rec.Body.String(), "secrettoken") || !strings.Contains(rec.Body.String(), "refused") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Real ffmpeg over a real connection, fetched the way iOS does: two bytes
// first, then the rest in pieces.
func TestStreamQualityWithFFmpegOverHTTP(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not installed")
		}
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "in.flac")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "sine=duration=5", in).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	lib := &describedLibrary{fakeLibrary: &fakeLibrary{}, file: library.SourceFile{Suffix: "flac", BitRate: 700, Path: in, Version: "v"}}
	srv, cookie := qualityServer(t, lib, transcode.FFmpeg(""))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	fetch := func(rng string) (*http.Response, []byte) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/stream/t1?quality=low", nil)
		req.AddCookie(cookie)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, b
	}
	res, probe := fetch("bytes=0-1")
	_, total, _ := strings.Cut(res.Header.Get("Content-Range"), "/")
	size, err := strconv.Atoi(total)
	if res.StatusCode != 206 || len(probe) != 2 || err != nil {
		t.Fatalf("probe: %d %v", res.StatusCode, res.Header)
	}
	var joined []byte
	for at := 0; at < size; at += size/3 + 1 {
		res, part := fetch("bytes=" + strconv.Itoa(at) + "-" + strconv.Itoa(at+size/3))
		if res.StatusCode != 206 {
			t.Fatalf("part at %d: %d", at, res.StatusCode)
		}
		joined = append(joined, part...)
	}
	res, whole := fetch("")
	if res.ContentLength != int64(size) || !bytes.Equal(joined, whole) {
		t.Fatalf("parts don't add up: %d of %d bytes", len(joined), size)
	}
	got := filepath.Join(dir, "got.m4a")
	if err := os.WriteFile(got, joined, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", got).Output()
	if d, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); err != nil || d < 4.95 || d > 5.05 {
		t.Fatalf("duration %q %v", out, err)
	}
}
