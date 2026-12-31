// Package spotdl is the spotDL Downloader adapter. It shells out via an injectable
// Runner and parses progress from stdout, DEGRADING GRACEFULLY: an unparseable
// line yields unknown progress (-1), never an error.
//
// VERSION PIN: spotDL output formatting is fragile. The Docker image pins spotDL
// (see deployment docs / docker-compose); if upgrading spotDL, re-verify the
// progress regex below against the new output format.
package spotdl

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/download"
	"github.com/maxjb-xyz/reverb/internal/registry"
)

var _ download.Downloader = (*Adapter)(nil)

// progressRe extracts an integer percentage from a stdout line, e.g. "...: 80%".
var progressRe = regexp.MustCompile(`(\d{1,3})\s*%`)

// failureRe matches the fatal spotDL errors that mean no file was produced even
// though the process exits 0 (per-song failures don't change the exit code).
var failureRe = regexp.MustCompile(`AudioProviderError|YT-DLP download error|LookupError|DownloaderError`)

// classifyFailure turns the captured spotDL failure context into a FailureClass
// plus a human-readable reason and an optional operator hint. Order matters:
// the specific YouTube-side classes (rate limit, bot challenge) are checked
// before the generic AudioProviderError/YT-DLP-download-error fallback, since
// a real failure blob may contain both the outer wrapper text AND the more
// specific inner detail.
func classifyFailure(raw string) (class download.FailureClass, reason, hint string) {
	raw = strings.TrimSpace(raw)
	low := strings.ToLower(raw)
	switch {
	case strings.Contains(low, "429"), strings.Contains(low, "too many requests"):
		return download.ClassRateLimited,
			"YouTube is rate-limiting this server (HTTP 429 Too Many Requests)",
			"downloads will pause and resume automatically; configuring authenticated YouTube cookies in this downloader's settings reduces how often this happens"
	case strings.Contains(low, "sign in to confirm"), strings.Contains(low, "login_required"):
		return download.ClassBotChallenge,
			"YouTube is requiring sign-in to confirm this request isn't a bot",
			"configure YouTube cookies in this downloader's settings to authenticate as a real browser session"
	case strings.Contains(low, "lookuperror"):
		return download.ClassNoMatch, "track not found on the audio source", ""
	case strings.Contains(low, "video unavailable"), strings.Contains(low, "not available in your country"):
		return download.ClassUnavailable, "the track is unavailable or region-locked on the audio source", ""
	case strings.Contains(low, "spotifyexception"), strings.Contains(low, "invalid_client"):
		return download.ClassSpotifyAPIError, "Spotify API request failed", ""
	case strings.Contains(low, "yt-dlp download error"), strings.Contains(low, "audioprovidererror"):
		return download.ClassUnknown,
			"YouTube download failed (yt-dlp): the bundled yt-dlp is likely out of date, or the track is unavailable or region-locked",
			"if downloads are failing across the board, update yt-dlp — rebuild the image, or run 'pip install --upgrade yt-dlp' inside the container"
	default:
		return download.ClassUnknown, raw, ""
	}
}

// stageProgress maps spotDL's --simple-tui STAGE labels to coarse progress. When
// piped, spotDL prints stages ("...: Downloading", "...: Embedding metadata",
// "...: Done") rather than a percentage, so there is no per-% to parse — these
// give honest, monotonic movement instead of a stuck ring. A real "NN%" line, if
// one ever appears (e.g. under a PTY), still wins via progressRe.
var stageProgress = []struct {
	re  *regexp.Regexp
	pct int
}{
	{regexp.MustCompile(`(?i):\s*Downloading\b`), 25},
	{regexp.MustCompile(`(?i):\s*Converting\b`), 60},
	{regexp.MustCompile(`(?i):\s*Embedding\b`), 90},
	{regexp.MustCompile(`(?i):\s*Done\b`), 100},
}

// Adapter implements download.Downloader for spotDL.
type Adapter struct {
	runner       Runner
	outputDir    string
	binary       string
	clientID     string
	clientSecret string
	cookiesFile  string // path to a written cookies.txt, or "" if not configured
}

func New() *Adapter {
	return &Adapter{runner: ExecRunner{}, binary: "spotdl"}
}

// WithRunner injects a Runner (test seam). Call before Init.
func (a *Adapter) WithRunner(r Runner) *Adapter {
	a.runner = r
	return a
}

func (a *Adapter) Type() string { return "downloader" }
func (a *Adapter) Name() string { return "spotdl" }
func (a *Adapter) SupportedGranularities() []core.DownloadGranularity {
	return []core.DownloadGranularity{core.GranularityTrack, core.GranularityAlbum}
}

func (a *Adapter) ConfigSchema() registry.ConfigSchema {
	return registry.ConfigSchema{Fields: []registry.ConfigField{
		{Key: "output_dir", Label: "Output directory", Type: "string", Required: true},
		{Key: "binary_path", Label: "spotDL binary path", Type: "string", Required: false},
		{
			Key: "client_id", Label: "Spotify Client ID", Type: "string", Required: false,
			Help: "Optional credentials for spotDL downloads only. Playlist imports require Spotify enabled under Settings > Providers > Search.",
		},
		{Key: "client_secret", Label: "Spotify Client Secret", Type: "string", Required: false, Secret: true},
		{
			Key: "youtube_cookies", Label: "YouTube cookies (Netscape format) — optional",
			Type: "textarea", Required: false, Secret: true,
			Help: "Export cookies while logged into YouTube using a browser extension (e.g. \"Get cookies.txt LOCALLY\"), then paste the entire file's contents here. This ties downloads to that Google account, and heavy automated use carries some risk of that account being flagged by YouTube.",
		},
	}}
}

func (a *Adapter) Init(cfg map[string]any) error {
	if v, ok := cfg["output_dir"].(string); ok && v != "" {
		a.outputDir = v
	}
	if a.outputDir == "" {
		return fmt.Errorf("spotdl: output_dir is required")
	}
	if v, ok := cfg["binary_path"].(string); ok && v != "" {
		a.binary = v
	}
	// Optional own Spotify app credentials — spotDL's bundled/shared client gets
	// rate-limited (429 + long backoff); using your own avoids that.
	if v, ok := cfg["client_id"].(string); ok {
		a.clientID = v
	}
	if v, ok := cfg["client_secret"].(string); ok {
		a.clientSecret = v
	}
	if v, ok := cfg["youtube_cookies"].(string); ok {
		if strings.TrimSpace(v) != "" {
			path, err := writeCookiesFile(v)
			if err != nil {
				return fmt.Errorf("spotdl: writing youtube cookies file: %w", err)
			}
			a.cookiesFile = path
		} else {
			a.cookiesFile = ""
		}
	}
	if a.runner == nil {
		a.runner = ExecRunner{}
	}
	return nil
}

// TestConnection runs `<binary> --version` to confirm spotDL is present/runnable.
func (a *Adapter) TestConnection(ctx context.Context) error {
	err := a.runner.Run(ctx, a.binary, []string{"--version"}, func(string) {})
	if err != nil {
		return fmt.Errorf("spotdl --version: %w", err)
	}
	return nil
}

// CanDownload is a cheap heuristic: spotDL can attempt any track that has at least
// a title and an artist. No network call.
func (a *Adapter) CanDownload(ctx context.Context, req core.DownloadRequest) (bool, error) {
	return req.Title != "" && req.Artist != "", nil
}

// redactArgs renders args for logging with the --client-secret value masked.
func redactArgs(args []string) string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 1; i < len(out); i++ {
		if out[i-1] == "--client-secret" {
			out[i] = "****"
		}
	}
	return strings.Join(out, " ")
}

// ensureSpotdlTempDir creates spotDL's shared temp directory if it doesn't yet
// exist, so concurrent spotDL processes don't race on creating it. spotDL derives
// it as <user-config-dir>/spotdl/temp (e.g. ~/.config/spotdl/temp on Linux), which
// is exactly what os.UserConfigDir resolves (it honors XDG_CONFIG_HOME). MkdirAll
// is concurrency-safe and a no-op when the dir already exists; any error is ignored
// (spotDL will surface its own if the path is genuinely unwritable).
func ensureSpotdlTempDir() {
	cfg, err := os.UserConfigDir()
	if err != nil || cfg == "" {
		return
	}
	_ = os.MkdirAll(filepath.Join(cfg, "spotdl", "temp"), 0o755)
}

// cookiesFilePath returns the path spotDL/yt-dlp's --cookie-file should point
// at, alongside spotDL's own config dir (the same <user-config-dir>/spotdl
// directory ensureSpotdlTempDir uses for its temp dir). Returns "" if the
// user config dir can't be resolved.
func cookiesFilePath() string {
	cfg, err := os.UserConfigDir()
	if err != nil || cfg == "" {
		return ""
	}
	return filepath.Join(cfg, "spotdl", "cookies.txt")
}

// writeCookiesFile persists the admin-pasted cookies.txt content to disk so it
// can be handed to yt-dlp as a real file path. Mode 0600: this is authenticated
// session data.
func writeCookiesFile(content string) (string, error) {
	path := cookiesFilePath()
	if path == "" {
		return "", fmt.Errorf("could not resolve user config dir")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	// os.WriteFile's mode argument only applies when the file is newly created;
	// if cookies.txt already existed (e.g. from an earlier run or created with
	// looser permissions some other way), rewriting its content would not
	// correct its mode. Chmod explicitly so 0600 is enforced on every write.
	if err := os.Chmod(path, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// spotifyTargetURL returns the Spotify URL for the given request. It chooses the
// "album" path segment when req.Granularity is GranularityAlbum, otherwise "track".
func spotifyTargetURL(req core.DownloadRequest) string {
	segment := "track"
	if req.Granularity == core.GranularityAlbum {
		segment = "album"
	}
	return "https://open.spotify.com/" + segment + "/" + req.ExternalID
}

// normalizeManualURL strips YouTube playlist/radio parameters so yt-dlp fetches only
// the single video. Without this, a URL like ?v=abc&list=RDabc&start_radio=1 causes
// yt-dlp to download the entire radio playlist — hanging the job for minutes.
// For non-YouTube URLs (e.g. SoundCloud) the input is returned unchanged.
func normalizeManualURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	switch host {
	case "youtube.com", "m.youtube.com", "music.youtube.com":
		v := u.Query().Get("v")
		if v == "" {
			return raw
		}
		return "https://www.youtube.com/watch?v=" + v
	case "youtu.be":
		id := strings.TrimPrefix(u.Path, "/")
		if id == "" {
			return raw
		}
		return "https://www.youtube.com/watch?v=" + id
	default:
		return raw
	}
}

// Start shells out to spotDL and streams progress. Unparseable lines degrade to
// unknown progress (onProgress(-1) once), never an error. On success it returns
// the output directory as the path hint (spotDL writes the file under output_dir;
// the scan picks it up — the exact filename is spotDL's concern).
func (a *Adapter) Start(ctx context.Context, req core.DownloadRequest, onProgress func(int)) (string, error) {
	// Query construction — three cases in priority order:
	//
	// 1. Spotify + ExternalID + ManualURL: pipe syntax preserves Spotify metadata
	//    (title/artist/album/ISRC from the configured client creds) while sourcing
	//    the audio from the user-supplied URL (e.g. a specific YouTube video that
	//    spotDL's own YouTube-Music search missed). spotDL's pipe form is:
	//      "<audio-url>|<spotify-track-url>"
	//    The order is REQUIRED: spotDL validates that the SECOND half contains
	//    "spotify" (and raises QueryError otherwise), so the manual/audio URL comes
	//    first and the Spotify track URL second — audio from the first half, metadata
	//    from the second. (Getting the order backwards is the QueryError "please use
	//    YouTubeURL|SpotifyURL".)
	//
	// 2. ManualURL only (non-Spotify or no ExternalID): download directly from the
	//    user-supplied URL without any Spotify metadata lookup.
	//
	// 3. Default: Spotify URL when available (most reliable for metadata + matching),
	//    else "<artist> - <title>" text search for non-Spotify sources.
	// Sanitize ManualURL: strip any "|" characters before building the pipe query.
	// spotDL uses "|" as its metadata|audio separator; a "|" inside the user-supplied
	// URL would create extra pipe tokens and break the metadata/audio split.
	manualURL := strings.ReplaceAll(strings.TrimSpace(req.ManualURL), "|", "")
	// Normalize YouTube URLs to a single-video URL — strips list/start_radio/pp/index/t/etc.
	// so yt-dlp fetches only the one video instead of the entire playlist or radio queue.
	manualURL = normalizeManualURL(manualURL)

	var query string
	if manualURL != "" && req.Source == "spotify" && req.ExternalID != "" {
		// Pipe: manual audio source FIRST, Spotify metadata URL SECOND (spotDL
		// requires "<audio-url>|<spotify-url>" — the spotify URL must be the 2nd half).
		query = manualURL + "|" + "https://open.spotify.com/track/" + req.ExternalID
	} else if manualURL != "" {
		// Direct manual URL (non-Spotify or missing ID).
		query = manualURL
	} else if req.Source == "spotify" && req.ExternalID != "" {
		query = spotifyTargetURL(req)
	} else {
		query = strings.TrimSpace(req.Artist + " - " + req.Title)
	}
	// spotDL's CLI is `spotdl [options] <operation> <query>`. It does NOT accept a
	// "--" end-of-options separator (it reports it as an unrecognized argument), so
	// every option must come BEFORE the "download" operation, query trailing.
	//
	// --output is a FILENAME TEMPLATE, not just a directory. A bare directory is
	// unreliable — spotDL falls back to its default (the current working
	// directory), which is why downloads "completed" yet never appeared in the
	// output dir. Give it an explicit "<dir>/{artists} - {title}.{output-ext}"
	// template so the file is written into outputDir with a sane name.
	//
	// --simple-tui makes spotDL emit plain, pipe-friendly progress lines; its rich
	// TUI is suppressed when stdout is not a terminal (our case), which is why the
	// terminal shows a progress bar but our captured output didn't.
	outputTemplate := strings.TrimRight(a.outputDir, "/") + "/{artists} - {title}.{output-ext}"
	args := []string{}
	if a.clientID != "" && a.clientSecret != "" {
		args = append(args, "--client-id", a.clientID, "--client-secret", a.clientSecret)
	}
	if a.cookiesFile != "" {
		args = append(args, "--cookie-file", a.cookiesFile)
	}
	// Prefer YouTube Music but fall back to plain YouTube when a track is absent
	// from YT-Music's catalog (common for obscure/regional/classical releases).
	args = append(args, "--audio", "youtube-music", "youtube")
	// spotDL's default id3_separator is "/", which Navidrome deliberately does NOT
	// split on (bare "/" would break artists like AC/DC) — multi-artist tracks then
	// index as one combined artist ("A/B/C"). "; " is in Navidrome's default split
	// set, so each collaborator becomes a real artist.
	args = append(args, "--id3-separator", "; ")
	// spotDL's default log level (INFO) drops the real yt-dlp failure detail
	// (e.g. "HTTP Error 429", "Sign in to confirm you're not a bot") on the
	// floor — its own source only logs that detail via logger.debug(exception)
	// immediately before raising the terse "AudioProviderError: YT-DLP download
	// error - <url>" that failureRe matches. --log-level DEBUG (independent of
	// --simple-tui, which only controls the progress-display format, not
	// logging) is what actually makes that detail reach stdout, where
	// classifyFailure can see it.
	args = append(args, "--log-level", "DEBUG")
	args = append(args, "--simple-tui", "--output", outputTemplate, "download", query)

	// Pre-create spotDL's shared temp dir to defeat a concurrency race: spotDL does
	// `if not temp.exists(): os.mkdir(temp)` with no lock, so when two downloads run
	// in parallel (we run multiple workers) both see "not exists" and the loser dies
	// with `FileExistsError: ... /.config/spotdl/temp`. MkdirAll is safe under
	// concurrency (it swallows EEXIST) and idempotent, so ensuring the dir up front
	// means spotDL's check always passes and never races on the create.
	ensureSpotdlTempDir()

	log.Printf("spotdl: exec %s %s", a.binary, redactArgs(args))

	sawProgress := false
	// failureBuf accumulates the classifiable context around a fatal-marker line
	// (bounded). Critically, spotDL logs the real yt-dlp detail (via --log-level
	// DEBUG above) BEFORE it raises the terse "AudioProviderError: YT-DLP
	// download error - <url>" that failureRe matches — so the useful detail
	// arrives on a line BEFORE the marker, not just after it. recentLines is a
	// small rolling window of recent output; once the marker fires, that window
	// is prepended to failureBuf so classifyFailure sees the DEBUG detail too,
	// then subsequent lines (e.g. the offending URL) keep appending as before.
	const failureContextLines = 8
	var recentLines []string
	var failureBuf []string
	rerr := a.runner.Run(ctx, a.binary, args, func(line string) {
		// Echo spotDL's own output (stdout+stderr) so a slow/stuck/failing
		// download is diagnosable from the Reverb logs.
		if s := strings.TrimSpace(line); s != "" {
			log.Printf("spotdl> %s", s)
		}
		// spotDL exits 0 even when a song fails to download (it just logs the
		// error and moves on), so the exit code alone would report a non-existent
		// file as a success. Detect the fatal markers and surface them as an error.
		s := strings.TrimSpace(line)
		switch {
		case len(failureBuf) > 0:
			if len(failureBuf) < failureContextLines {
				failureBuf = append(failureBuf, s)
			}
		case failureRe.MatchString(line):
			failureBuf = append(append([]string{}, recentLines...), s)
		default:
			recentLines = append(recentLines, s)
			if len(recentLines) > failureContextLines {
				recentLines = recentLines[1:]
			}
		}
		if m := progressRe.FindStringSubmatch(line); m != nil {
			if p, err := strconv.Atoi(m[1]); err == nil && p >= 0 && p <= 100 {
				sawProgress = true
				onProgress(p)
				return
			}
		}
		// No percentage — fall back to stage-based progress.
		for _, st := range stageProgress {
			if st.re.MatchString(line) {
				sawProgress = true
				onProgress(st.pct)
				return
			}
		}
		// Unparseable line: ignore (graceful degradation).
	})
	if rerr != nil {
		log.Printf("spotdl: %q failed: %v", query, rerr)
		return "", fmt.Errorf("spotdl download %q: %w", query, rerr)
	}
	if len(failureBuf) > 0 {
		class, reason, hint := classifyFailure(strings.Join(failureBuf, "\n"))
		log.Printf("spotdl: %q failed: %s", query, failureBuf[0])
		if hint != "" {
			log.Printf("spotdl: hint — %s", hint)
		}
		return "", download.ClassifiedError{Class: class, Err: fmt.Errorf("spotdl download %q: %s", query, reason)}
	}
	if !sawProgress {
		onProgress(-1) // indeterminate: spotDL gave no parseable percentage
	}
	log.Printf("spotdl: %q finished (output_dir=%s)", query, a.outputDir)
	return a.outputDir, nil
}
