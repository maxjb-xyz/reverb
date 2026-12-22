// Package transcode makes smaller AAC copies of library songs with ffmpeg and
// keeps them on disk. A finished copy is an ordinary file with a known length,
// so it can be served with byte ranges, which iOS needs to play and seek.
package transcode

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Quality names accepted by the stream endpoint.
const (
	Original = "original"
	High     = "high"
	Normal   = "normal"
	Low      = "low"
)

// ContentType is what every transcode is served as (AAC in an M4A file).
const ContentType = "audio/mp4"

// DefaultCacheBytes is the cache size when REVERB_TRANSCODE_CACHE_MB is unset:
// about 400 songs at normal quality.
const DefaultCacheBytes = 2048 << 20

const (
	defaultWorkers = 2
	// A few seconds is typical. The limit keeps a request well inside the 60 s
	// that players and reverse proxies commonly allow.
	defaultWait       = 25 * time.Second
	defaultRunTimeout = 15 * time.Minute
	// How long a song stays on its original after a fallback, counted from its
	// last request. See pin.
	pinFor = 30 * time.Minute

	fileExt = ".m4a"
	tmpExt  = ".tmp"
	// recipe is part of the cache key. Bump it when the ffmpeg arguments change.
	recipe = "aac-1"
)

// ErrUseOriginal means there is no transcode to serve, so the caller should
// send the original file.
var ErrUseOriginal = errors.New("transcode unavailable")

// Bitrate returns the target in kbit/s for a quality. It is 0 for Original;
// ok is false for an unknown name.
func Bitrate(quality string) (kbps int, ok bool) {
	switch quality {
	case Original:
		return 0, true
	case High:
		return 256, true
	case Normal:
		return 160, true
	case Low:
		return 96, true
	}
	return 0, false
}

// AlreadySmall reports whether a file is lossy, no bigger than the target, and
// in a format iOS and browsers play, so converting it would only lose quality.
// Ogg and Opus are left out because AVPlayer can't open them.
func AlreadySmall(suffix string, sourceKbps, targetKbps int) bool {
	switch strings.ToLower(strings.TrimPrefix(suffix, ".")) {
	case "mp3", "m4a", "mp4", "aac":
		return sourceKbps > 0 && sourceKbps <= targetKbps
	}
	return false
}

// CacheBytes reads the REVERB_TRANSCODE_CACHE_MB value. 0 turns transcoding off.
func CacheBytes(v string) int64 {
	if v == "" {
		return DefaultCacheBytes
	}
	mb, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || mb < 0 || mb > 1<<40 {
		log.Printf("transcode: ignoring REVERB_TRANSCODE_CACHE_MB=%q: want a number of megabytes", v)
		return DefaultCacheBytes
	}
	return mb << 20
}

// Source is the song to convert.
type Source struct {
	// ID is only used in log lines.
	ID string
	// Version identifies the exact file. It must change when the file does.
	Version string
	// Path is the file on this machine, if it is reachable.
	Path string
	// Open fetches the file when Path is empty.
	Open func(ctx context.Context) (io.ReadCloser, error)
}

// Encoder converts the file at in to an M4A at out, which already exists.
type Encoder func(ctx context.Context, in, out string, kbps int) error

// Options configures a Service. Zero values take the defaults, except MaxBytes.
type Options struct {
	Dir        string
	MaxBytes   int64
	Encode     Encoder
	Workers    int
	Wait       time.Duration
	RunTimeout time.Duration
	Now        func() time.Time
}

// Service makes and caches transcodes. Safe for concurrent use.
type Service struct {
	opts  Options
	slots chan struct{}
	ctx   context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup

	mu     sync.Mutex
	files  map[string]*list.Element
	lru    *list.List // of *entry, most recently used first
	size   int64
	jobs   map[string]*job
	pinned map[string]time.Time
	closed bool
}

type entry struct {
	name string
	size int64
}

type job struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	started bool
}

// New opens the cache directory, picks up what an earlier run left there and
// removes half-written files.
func New(o Options) (*Service, error) {
	if o.Workers <= 0 {
		o.Workers = defaultWorkers
	}
	if o.Wait <= 0 {
		o.Wait = defaultWait
	}
	if o.RunTimeout <= 0 {
		o.RunTimeout = defaultRunTimeout
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Encode == nil {
		o.Encode = FFmpeg("")
	}
	s := &Service{
		opts:   o,
		slots:  make(chan struct{}, o.Workers),
		files:  map[string]*list.Element{},
		lru:    list.New(),
		jobs:   map[string]*job{},
		pinned: map[string]time.Time{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s, nil
}

func (s *Service) load() error {
	if err := os.MkdirAll(s.opts.Dir, 0o755); err != nil {
		return err
	}
	des, err := os.ReadDir(s.opts.Dir)
	if err != nil {
		return err
	}
	var found []fs.FileInfo
	for _, de := range des {
		if !de.Type().IsRegular() {
			continue
		}
		switch filepath.Ext(de.Name()) {
		case tmpExt:
			_ = os.Remove(filepath.Join(s.opts.Dir, de.Name()))
		case fileExt:
			if fi, err := de.Info(); err == nil {
				found = append(found, fi)
			}
		}
	}
	// A file's modification time is when it was last served.
	sort.Slice(found, func(i, j int) bool { return found[i].ModTime().After(found[j].ModTime()) })
	for _, fi := range found {
		s.files[fi.Name()] = s.lru.PushBack(&entry{name: fi.Name(), size: fi.Size()})
		s.size += fi.Size()
	}
	s.evictLocked()
	return nil
}

// Close stops running conversions and waits for them to clean up.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
	s.wg.Wait()
}

// Get returns the transcode of src at kbps, making it first if needed, and an
// entity tag for it. The caller closes the file.
//
// The first request waits for the whole conversion. Requests for the same song
// and bitrate share one run, which carries on when they disconnect. A run that
// is still queued is dropped once nobody waits for it, so skipping through
// songs doesn't build up a backlog.
//
// It returns ErrUseOriginal when conversion failed or took too long, and
// ctx's error when the caller went away.
func (s *Service) Get(ctx context.Context, src Source, kbps int) (*os.File, string, error) {
	sum := sha256.Sum256([]byte(recipe + "\n" + strconv.Itoa(kbps) + "\n" + src.Version))
	key := hex.EncodeToString(sum[:])
	name := key + fileExt
	timer := time.NewTimer(s.opts.Wait)
	defer timer.Stop()

	// Twice, in case the file is evicted between being made and being opened.
	for range 2 {
		s.mu.Lock()
		if s.closed || s.pinnedLocked(name) {
			s.mu.Unlock()
			return nil, "", ErrUseOriginal
		}
		if f := s.openLocked(name); f != nil {
			s.mu.Unlock()
			return f, `"` + key + `"`, nil
		}
		j := s.jobs[name]
		if j == nil {
			j = s.startLocked(name, src, kbps)
		}
		j.waiters++
		s.mu.Unlock()

		var err error
		select {
		case <-j.done:
		case <-ctx.Done():
			err = ctx.Err()
		case <-timer.C:
			err = ErrUseOriginal
			log.Printf("transcode %s at %dk: not ready after %s, sending the original", src.ID, kbps, s.opts.Wait)
		}

		s.mu.Lock()
		j.waiters--
		if j.waiters == 0 && !j.started && s.jobs[name] == j {
			delete(s.jobs, name)
			j.cancel()
		}
		if errors.Is(err, ErrUseOriginal) {
			s.pinLocked(name)
		}
		s.mu.Unlock()
		if err != nil {
			return nil, "", err
		}
	}
	s.mu.Lock()
	s.pinLocked(name)
	s.mu.Unlock()
	return nil, "", ErrUseOriginal
}

// pinLocked keeps a song on its original for a while. A player fetches one song
// in several range requests; if the first got the original and a later one got
// the transcode, it would join bytes of two different files. It also stops a
// broken file from being retried on every request.
func (s *Service) pinLocked(name string) {
	now := s.opts.Now()
	for k, until := range s.pinned {
		if now.After(until) {
			delete(s.pinned, k)
		}
	}
	s.pinned[name] = now.Add(pinFor)
}

func (s *Service) pinnedLocked(name string) bool {
	until, ok := s.pinned[name]
	if !ok {
		return false
	}
	now := s.opts.Now()
	if now.After(until) {
		delete(s.pinned, name)
		return false
	}
	s.pinned[name] = now.Add(pinFor)
	return true
}

// openLocked opens a cached file and marks it as used, or returns nil.
func (s *Service) openLocked(name string) *os.File {
	el := s.files[name]
	if el == nil {
		return nil
	}
	path := filepath.Join(s.opts.Dir, name)
	f, err := os.Open(path)
	if err != nil {
		// Someone cleared the directory.
		s.forgetLocked(el)
		return nil
	}
	s.lru.MoveToFront(el)
	now := s.opts.Now()
	_ = os.Chtimes(path, now, now)
	return f
}

func (s *Service) forgetLocked(el *list.Element) {
	e := s.lru.Remove(el).(*entry)
	delete(s.files, e.name)
	s.size -= e.size
}

// evictLocked removes the least recently used files until the cache fits. The
// newest one stays even if it is over the limit alone: it is about to be
// played. A file being sent stays readable until its request ends.
func (s *Service) evictLocked() {
	for s.size > s.opts.MaxBytes && s.lru.Len() > 1 {
		el := s.lru.Back()
		if err := os.Remove(filepath.Join(s.opts.Dir, el.Value.(*entry).name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("transcode: evict: %v", err)
		}
		s.forgetLocked(el)
	}
}

func (s *Service) startLocked(name string, src Source, kbps int) *job {
	// Not tied to the request: other listeners may be waiting for the result.
	ctx, cancel := context.WithCancel(s.ctx)
	j := &job{done: make(chan struct{}), cancel: cancel}
	s.jobs[name] = j
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer close(j.done)
		s.run(ctx, j, name, src, kbps)
	}()
	return j
}

func (s *Service) run(ctx context.Context, j *job, name string, src Source, kbps int) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
	}
	s.mu.Lock()
	if ctx.Err() != nil { // dropped while queued, or shutting down
		if s.jobs[name] == j {
			delete(s.jobs, name)
		}
		s.mu.Unlock()
		return
	}
	j.started = true
	s.mu.Unlock()

	size, err := s.convert(ctx, name, src, kbps)

	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, name)
	if err != nil {
		if s.ctx.Err() == nil {
			log.Printf("transcode %s at %dk failed, sending the original: %v", src.ID, kbps, err)
			s.pinLocked(name)
		}
		return
	}
	s.files[name] = s.lru.PushFront(&entry{name: name, size: size})
	s.size += size
	s.evictLocked()
}

// convert writes the finished file into the cache and returns its size.
func (s *Service) convert(ctx context.Context, name string, src Source, kbps int) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.RunTimeout)
	defer cancel()
	if err := os.MkdirAll(s.opts.Dir, 0o755); err != nil {
		return 0, err
	}
	in := src.Path
	if in == "" {
		// Fetched whole rather than piped: ffmpeg must seek to read many M4A
		// files, and a broken fetch must not look like a short song.
		tmp, err := s.fetch(ctx, src)
		if err != nil {
			return 0, fmt.Errorf("fetch source: %w", err)
		}
		defer func() { _ = os.Remove(tmp) }()
		in = tmp
	}
	out, err := os.CreateTemp(s.opts.Dir, "out-*"+tmpExt)
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(out.Name()) }()
	defer out.Close()
	if err := s.opts.Encode(ctx, in, out.Name(), kbps); err != nil {
		return 0, err
	}
	fi, err := out.Stat()
	if err != nil {
		return 0, err
	}
	if fi.Size() == 0 {
		return 0, errors.New("empty output")
	}
	if err := out.Sync(); err != nil {
		return 0, err
	}
	return fi.Size(), os.Rename(out.Name(), filepath.Join(s.opts.Dir, name))
}

func (s *Service) fetch(ctx context.Context, src Source) (path string, err error) {
	if src.Open == nil {
		return "", errors.New("no source")
	}
	body, err := src.Open(ctx)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(s.opts.Dir, "src-*"+tmpExt)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
