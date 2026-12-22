package transcode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newService(t *testing.T, o Options) *Service {
	t.Helper()
	if o.Dir == "" {
		o.Dir = t.TempDir()
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 1 << 20
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func song(version string) Source {
	return Source{ID: version, Version: version, Path: "/music/" + version}
}

// writes returns an encoder that writes n bytes and counts its runs.
func writes(n int, runs *atomic.Int32) Encoder {
	return func(_ context.Context, _, out string, _ int) error {
		runs.Add(1)
		return os.WriteFile(out, bytes.Repeat([]byte("x"), n), 0o600)
	}
}

func mustGet(t *testing.T, s *Service, src Source, kbps int) string {
	t.Helper()
	f, etag, err := s.Get(context.Background(), src, kbps)
	if err != nil {
		t.Fatalf("Get %s: %v", src.ID, err)
	}
	f.Close()
	return etag
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (s *Service) waiting() (jobs, waiters int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		waiters += j.waiters
	}
	return len(s.jobs), waiters
}

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*"+tmpExt))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestGetCachesPerVersionAndBitrate(t *testing.T) {
	var runs atomic.Int32
	s := newService(t, Options{Encode: writes(10, &runs)})
	a := mustGet(t, s, song("v1"), 96)
	if b := mustGet(t, s, song("v1"), 96); a != b || runs.Load() != 1 {
		t.Fatalf("second request: etag %s vs %s, runs %d", a, b, runs.Load())
	}
	if b := mustGet(t, s, song("v1"), 160); a == b || runs.Load() != 2 {
		t.Fatalf("another bitrate shared the file (runs %d)", runs.Load())
	}
	if b := mustGet(t, s, song("v2"), 96); a == b || runs.Load() != 3 {
		t.Fatalf("a changed file shared the old transcode (runs %d)", runs.Load())
	}
}

func TestConcurrentRequestsShareOneRunAndSurviveADisconnect(t *testing.T) {
	var runs atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	enc := writes(10, &runs)
	s := newService(t, Options{Encode: func(ctx context.Context, in, out string, k int) error {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return enc(ctx, in, out, k)
	}})

	ctx, disconnect := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, _, err := s.Get(ctx, song("a"), 96)
		first <- err
	}()
	<-started
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, _, err := s.Get(context.Background(), song("a"), 96)
			if err == nil {
				f.Close()
			}
			errs <- err
		}()
	}
	eventually(t, "six waiters", func() bool { _, w := s.waiting(); return w == 6 })
	disconnect()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("disconnected request: %v", err)
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}
}

// This is how preloading the next song warms it: the browser may drop the
// request, but the copy is there when the song starts.
func TestARunNobodyWaitsForStillFinishes(t *testing.T) {
	var runs atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	enc := writes(10, &runs)
	s := newService(t, Options{Encode: func(ctx context.Context, in, out string, k int) error {
		close(started)
		<-release
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return enc(ctx, in, out, k)
	}})
	ctx, disconnect := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _, _, _ = s.Get(ctx, song("next"), 96); close(done) }()
	<-started
	disconnect()
	<-done
	close(release)
	mustGet(t, s, song("next"), 96)
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}
}

func TestLimitsRunsAndDropsQueuedOnesNobodyWants(t *testing.T) {
	var running, most, total atomic.Int32
	release := make(chan struct{})
	s := newService(t, Options{Workers: 2, Encode: func(_ context.Context, _, out string, _ int) error {
		total.Add(1)
		n := running.Add(1)
		defer running.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-release
		return os.WriteFile(out, []byte("x"), 0o600)
	}})
	var wg sync.WaitGroup
	get := func(ctx context.Context, v string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if f, _, err := s.Get(ctx, song(v), 96); err == nil {
				f.Close()
			}
		}()
	}
	get(context.Background(), "a")
	get(context.Background(), "b")
	eventually(t, "two running", func() bool { return running.Load() == 2 })
	ctx, skip := context.WithCancel(context.Background())
	get(ctx, "skipped")
	get(context.Background(), "c")
	eventually(t, "two queued", func() bool { _, w := s.waiting(); return w == 4 })
	skip()
	eventually(t, "queued run dropped", func() bool { n, _ := s.waiting(); return n == 3 })
	close(release)
	wg.Wait()
	if most.Load() != 2 || total.Load() != 3 {
		t.Fatalf("at once = %d, total = %d; want 2 and 3", most.Load(), total.Load())
	}
}

func TestTooSlowFallsBackAndStaysOnTheOriginal(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	enc := writes(10, &runs)
	now := time.Now()
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s := newService(t, Options{Wait: 20 * time.Millisecond, Now: clock, Encode: func(ctx context.Context, in, out string, k int) error {
		<-release
		return enc(ctx, in, out, k)
	}})
	if _, _, err := s.Get(context.Background(), song("a"), 96); !errors.Is(err, ErrUseOriginal) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	eventually(t, "run to finish", func() bool { n, _ := s.waiting(); return n == 0 })
	// The copy exists now, but this listener already has part of the original.
	if _, _, err := s.Get(context.Background(), song("a"), 96); !errors.Is(err, ErrUseOriginal) {
		t.Fatalf("switched files mid-song: %v", err)
	}
	mu.Lock()
	now = now.Add(pinFor + time.Second)
	mu.Unlock()
	mustGet(t, s, song("a"), 96)
	if runs.Load() != 1 {
		t.Fatalf("runs = %d", runs.Load())
	}
}

func TestFailureFallsBackWithoutRetryingEveryRequest(t *testing.T) {
	var runs atomic.Int32
	dir := t.TempDir()
	s := newService(t, Options{Dir: dir, Encode: func(_ context.Context, _, out string, _ int) error {
		runs.Add(1)
		_ = os.WriteFile(out, []byte("half"), 0o600)
		return errors.New("boom")
	}})
	for range 3 {
		if _, _, err := s.Get(context.Background(), song("a"), 96); !errors.Is(err, ErrUseOriginal) {
			t.Fatalf("err = %v", err)
		}
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}
	if des, _ := os.ReadDir(dir); len(des) != 0 {
		t.Fatalf("left behind: %v", des)
	}
}

func TestEvictsLeastRecentlyUsedAcrossRestart(t *testing.T) {
	var runs atomic.Int32
	dir := t.TempDir()
	now := time.Now().Add(-time.Hour)
	tick := func() time.Time { now = now.Add(time.Second); return now }
	o := Options{Dir: dir, MaxBytes: 25, Encode: writes(10, &runs), Now: tick}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, song("a"), 96)
	mustGet(t, s, song("b"), 96)
	mustGet(t, s, song("a"), 96) // b is now the oldest
	s.Close()

	if err := os.WriteFile(filepath.Join(dir, "out-1"+tmpExt), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	s = newService(t, o)
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temp files kept: %v", l)
	}
	mustGet(t, s, song("c"), 96)
	if runs.Load() != 3 {
		t.Fatalf("runs = %d, want 3", runs.Load())
	}
	mustGet(t, s, song("a"), 96)
	if runs.Load() != 3 {
		t.Fatal("a was evicted; b was older")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*"+fileExt)); len(m) != 2 {
		t.Fatalf("files on disk = %d, want 2", len(m))
	}
	mustGet(t, s, song("b"), 96)
	if runs.Load() != 4 {
		t.Fatal("b should have been evicted")
	}
}

func TestShrinkingTheLimitTrimsOnStart(t *testing.T) {
	var runs atomic.Int32
	dir := t.TempDir()
	s := newService(t, Options{Dir: dir, Encode: writes(10, &runs)})
	for _, v := range []string{"a", "b", "c"} {
		mustGet(t, s, song(v), 96)
	}
	newService(t, Options{Dir: dir, MaxBytes: 10, Encode: writes(10, &runs)})
	if m, _ := filepath.Glob(filepath.Join(dir, "*"+fileExt)); len(m) != 1 {
		t.Fatalf("files on disk = %d, want 1", len(m))
	}
}

func TestClearedDirectoryIsRebuilt(t *testing.T) {
	var runs atomic.Int32
	dir := filepath.Join(t.TempDir(), "cache")
	s := newService(t, Options{Dir: dir, Encode: writes(10, &runs)})
	mustGet(t, s, song("a"), 96)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, song("a"), 96)
	if runs.Load() != 2 {
		t.Fatalf("runs = %d", runs.Load())
	}
}

func TestFetchedSourceIsCompleteAndCleanedUp(t *testing.T) {
	dir := t.TempDir()
	var got string
	s := newService(t, Options{Dir: dir, Encode: func(_ context.Context, in, out string, _ int) error {
		b, err := os.ReadFile(in)
		got = string(b)
		if err != nil {
			return err
		}
		return os.WriteFile(out, []byte("ok"), 0o600)
	}})
	open := func(r io.Reader) func(context.Context) (io.ReadCloser, error) {
		return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(r), nil }
	}
	mustGet(t, s, Source{ID: "r", Version: "r", Open: open(strings.NewReader("audio"))}, 96)
	if got != "audio" {
		t.Fatalf("encoder read %q", got)
	}
	got = ""
	cut := io.MultiReader(strings.NewReader("aud"), errReader{})
	if _, _, err := s.Get(context.Background(), Source{ID: "cut", Version: "cut", Open: open(cut)}, 96); !errors.Is(err, ErrUseOriginal) {
		t.Fatalf("err = %v", err)
	}
	if got != "" {
		t.Fatal("encoded a half-fetched song")
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temp files kept: %v", l)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestCloseStopsRuns(t *testing.T) {
	started := make(chan struct{})
	dir := t.TempDir()
	s := newService(t, Options{Dir: dir, Encode: func(ctx context.Context, _, _ string, _ int) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}})
	res := make(chan error, 1)
	go func() { _, _, err := s.Get(context.Background(), song("a"), 96); res <- err }()
	<-started
	s.Close()
	if err := <-res; !errors.Is(err, ErrUseOriginal) {
		t.Fatalf("err = %v", err)
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Fatalf("temp files kept: %v", l)
	}
}

func TestAlreadySmall(t *testing.T) {
	for _, c := range []struct {
		suffix         string
		source, target int
		want           bool
	}{
		{"mp3", 128, 160, true},
		{"MP3", 160, 160, true},
		{"m4a", 256, 256, true},
		{"mp3", 320, 256, false},
		{"mp3", 0, 256, false}, // unknown
		{"flac", 90, 256, false},
		{"opus", 96, 160, false},
		{"ogg", 96, 160, false},
	} {
		if got := AlreadySmall(c.suffix, c.source, c.target); got != c.want {
			t.Errorf("AlreadySmall(%q, %d, %d) = %v", c.suffix, c.source, c.target, got)
		}
	}
}

func TestCacheBytes(t *testing.T) {
	for in, want := range map[string]int64{"": DefaultCacheBytes, "0": 0, "10": 10 << 20, "-1": DefaultCacheBytes, "2GB": DefaultCacheBytes} {
		if got := CacheBytes(in); got != want {
			t.Errorf("CacheBytes(%q) = %d, want %d", in, got, want)
		}
	}
}
