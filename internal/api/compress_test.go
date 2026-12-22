package api

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/download"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/search"
)

// rawClient doesn't undo gzip, so tests see what is on the wire.
var rawClient = &http.Client{Transport: &http.Transport{DisableCompression: true}}

func rawGet(t *testing.T, url string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	res, err := rawClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestCompressJSON(t *testing.T) {
	hs := httptest.NewServer(newTestServer(t).Handler())
	defer hs.Close()

	res := rawGet(t, hs.URL+"/api/v1/setup/status", nil)
	if res.Header.Get("Content-Encoding") != "gzip" || !strings.Contains(res.Header.Get("Vary"), "Accept-Encoding") {
		t.Fatalf("headers = %v", res.Header)
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]bool
	if err := json.NewDecoder(zr).Decode(&out); err != nil || !out["setupRequired"] {
		t.Fatalf("body = %v, %v", out, err)
	}

	for _, enc := range []string{"", "deflate", "br"} {
		res := rawGet(t, hs.URL+"/api/v1/setup/status", map[string]string{"Accept-Encoding": enc})
		if ce := res.Header.Get("Content-Encoding"); ce != "" {
			t.Errorf("Accept-Encoding %q got %q", enc, ce)
		}
	}
}

func TestCompressLeavesAudioAndCoversAlone(t *testing.T) {
	srv, cookie := libTestServer(t, &fakeLibrary{})
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	auth := map[string]string{"Cookie": cookie.String()}

	for _, path := range []string{"/api/v1/stream/t1", "/api/v1/cover/al-1"} {
		res := rawGet(t, hs.URL+path, auth)
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s = %d, encoding %q", path, res.StatusCode, res.Header.Get("Content-Encoding"))
		}
	}
	auth["Range"] = "bytes=0-3"
	res := rawGet(t, hs.URL+"/api/v1/stream/t1", auth)
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" || res.Header.Get("Content-Range") == "" {
		t.Errorf("range = %d %v", res.StatusCode, res.Header)
	}
}

// steppedAgg sends one envelope, then waits for the test before the next.
type steppedAgg struct{ next chan struct{} }

func (a steppedAgg) Stream(ctx context.Context, _ string, _ core.EntityType) <-chan search.Envelope {
	ch := make(chan search.Envelope)
	go func() {
		defer close(ch)
		for _, src := range []string{"one", "two"} {
			select {
			case ch <- search.Envelope{Source: src, Status: search.StatusOK}:
			case <-ctx.Done():
				return
			}
			select {
			case <-a.next:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

func TestCompressLetsSSEThroughEventByEvent(t *testing.T) {
	agg := steppedAgg{next: make(chan struct{}, 2)}
	srv, cookie := searchTestServer(t, agg)
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	res := rawGet(t, hs.URL+"/api/v1/search/everywhere?q=x&type=track", map[string]string{"Cookie": cookie.String()})
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("sse = %d, encoding %q", res.StatusCode, res.Header.Get("Content-Encoding"))
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	// The first event must arrive while the second is still being held back.
	for _, want := range []string{`"one"`, `"two"`} {
		deadline := time.After(3 * time.Second)
		for found := false; !found; {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended before %s", want)
				}
				found = strings.Contains(l, want)
			case <-deadline:
				t.Fatalf("event %s was not flushed", want)
			}
		}
		agg.next <- struct{}{}
	}
}

func TestCompressLetsCoverageSSEThrough(t *testing.T) {
	srv, cookie := coverageTestServer(t, &fakeCoverage{}, nil)
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	res := rawGet(t, hs.URL+"/api/v1/artist/spotify/a1/coverage", map[string]string{"Cookie": cookie.String()})
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") ||
		res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("coverage = %d %v", res.StatusCode, res.Header)
	}
}

func TestCompressLetsWebSocketUpgrade(t *testing.T) {
	hs, bus, tok := wsTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http")+"/api/v1/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}, "Accept-Encoding": {"gzip"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(websocket.StatusNormalClosure, "")
	go func() {
		for ctx.Err() == nil {
			bus.Publish(events.Event{Topic: download.TopicProgress, Payload: core.DownloadEvent{JobID: "j1"}})
			time.Sleep(20 * time.Millisecond)
		}
	}()
	var f wsFrame
	if err := wsjson.Read(ctx, c, &f); err != nil || f.Type != download.TopicProgress {
		t.Fatalf("frame %+v, %v", f, err)
	}
}

func TestServeSPA(t *testing.T) {
	js := strings.Repeat("console.log('reverb');", 100)
	dist := fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><title>Reverb</title>")},
		"favicon.svg":           {Data: []byte("<svg/>")},
		"assets/index-a1b2.js":  {Data: []byte(js)},
		"assets/logo-c3d4.woff": {Data: []byte("font")},
	}
	hs := httptest.NewServer(compress(serveSPA(dist)))
	defer hs.Close()

	const forever, check = "public, max-age=31536000, immutable", "no-cache"
	for path, want := range map[string]struct{ cache, encoding, body string }{
		"/":                      {check, "gzip", "Reverb"},
		"/settings/sessions":     {check, "gzip", "Reverb"},
		"/favicon.svg":           {check, "", "<svg/>"},
		"/assets/index-a1b2.js":  {forever, "gzip", "reverb"},
		"/assets/logo-c3d4.woff": {forever, "", "font"},
		// A file from an older build gets the page, which must not be kept as the script.
		"/assets/index-old.js": {check, "gzip", "Reverb"},
		"/assets/":             {check, "gzip", "Reverb"},
	} {
		res := rawGet(t, hs.URL+path, nil)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s = %d", path, res.StatusCode)
			continue
		}
		if got := res.Header.Get("Cache-Control"); got != want.cache {
			t.Errorf("%s Cache-Control = %q, want %q", path, got, want.cache)
		}
		if got := res.Header.Get("Content-Encoding"); got != want.encoding {
			t.Errorf("%s Content-Encoding = %q, want %q", path, got, want.encoding)
		}
		var body io.Reader = res.Body
		if want.encoding == "gzip" {
			zr, err := gzip.NewReader(res.Body)
			if err != nil {
				t.Errorf("%s: %v", path, err)
				continue
			}
			body = zr
		}
		if b, _ := io.ReadAll(body); !strings.Contains(string(b), want.body) {
			t.Errorf("%s body = %q", path, b)
		}
	}

	// A byte range of a script must come back as plain bytes.
	res := rawGet(t, hs.URL+"/assets/index-a1b2.js", map[string]string{"Range": "bytes=0-6"})
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" || string(b) != "console" {
		t.Errorf("range = %d %q %q", res.StatusCode, res.Header.Get("Content-Encoding"), b)
	}
}

// coverLibrary serves one image, or a body that breaks off.
type coverLibrary struct {
	library.LibraryAdapter
	body io.Reader
}

func (c *coverLibrary) CoverArt(context.Context, string, int) (core.CoverArt, error) {
	return core.CoverArt{Body: io.NopCloser(c.body), ContentType: "image/jpeg"}, nil
}

func TestCoverETag(t *testing.T) {
	lib := &coverLibrary{LibraryAdapter: &stubLibrary{}}
	srv, cookie := stubLibTestServer(t, lib)
	get := func(img, inm string) *httptest.ResponseRecorder {
		lib.body = strings.NewReader(img)
		return send(srv, http.MethodGet, "/api/v1/cover/al-1", "", func(r *http.Request) {
			r.AddCookie(cookie)
			if inm != "" {
				r.Header.Set("If-None-Match", inm)
			}
		})
	}

	first := get("picture", "")
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || first.Body.String() != "picture" || tag == "" {
		t.Fatalf("first = %d %q, ETag %q", first.Code, first.Body, tag)
	}
	if cc := first.Header().Get("Cache-Control"); cc != "private, max-age=86400" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	for _, inm := range []string{tag, `"other", ` + tag, "W/" + tag} {
		rec := get("picture", inm)
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Errorf("If-None-Match %s = %d with %d bytes, want an empty 304", inm, rec.Code, rec.Body.Len())
		}
		if rec.Header().Get("ETag") != tag || !strings.HasPrefix(rec.Header().Get("Cache-Control"), "private") {
			t.Errorf("304 headers = %v", rec.Header())
		}
	}
	if rec := get("new picture", tag); rec.Code != http.StatusOK || rec.Body.String() != "new picture" || rec.Header().Get("ETag") == tag {
		t.Fatalf("changed cover = %d %q", rec.Code, rec.Body)
	}
	// A 304 still needs a login.
	rec := send(srv, http.MethodGet, "/api/v1/cover/al-1", "", func(r *http.Request) { r.Header.Set("If-None-Match", tag) })
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("signed out = %d, want 401", rec.Code)
	}

	lib.body = io.MultiReader(strings.NewReader("pic"), brokenReader{})
	if rec := do(t, srv, cookie, http.MethodGet, "/api/v1/cover/al-1", ""); rec.Code != http.StatusBadGateway || rec.Header().Get("Cache-Control") != "" {
		t.Fatalf("broken cover = %d %v, want an uncached 502", rec.Code, rec.Header())
	}

	lib.body = io.LimitReader(zeros{}, maxHashedCover+100)
	big := do(t, srv, cookie, http.MethodGet, "/api/v1/cover/al-1", "")
	if big.Code != http.StatusOK || big.Body.Len() != maxHashedCover+100 || big.Header().Get("ETag") != "" {
		t.Fatalf("huge cover = %d, %d bytes, ETag %q", big.Code, big.Body.Len(), big.Header().Get("ETag"))
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
