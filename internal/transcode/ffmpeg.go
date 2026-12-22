package transcode

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// FFmpeg encodes with the ffmpeg at path, or the one on PATH when it is empty.
func FFmpeg(path string) Encoder {
	if path == "" {
		path = "ffmpeg"
	}
	return func(ctx context.Context, in, out string, kbps int) error {
		cmd := exec.CommandContext(ctx, path, ffmpegArgs(in, out, kbps)...)
		cmd.WaitDelay = 2 * time.Second
		var stderr tail
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(stderr)))
		}
		return nil
	}
}

func ffmpegArgs(in, out string, kbps int) []string {
	return []string{
		"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		// Local files only, so a playlist posing as a song can't fetch URLs.
		"-protocol_whitelist", "file",
		"-i", "file:" + in,
		"-map", "0:a:0", "-map_chapters", "-1",
		"-c:a", "aac", "-b:a", strconv.Itoa(kbps) + "k",
		// Surround and high sample rates would starve these bitrates.
		"-af", "aformat=sample_rates=44100|48000:channel_layouts=stereo|mono",
		// The index goes first so playback can start before the end arrives.
		"-movflags", "+faststart",
		// No timestamps or version tags: the same song gives the same bytes.
		"-fflags", "+bitexact", "-flags:a", "+bitexact",
		"-f", "ipod", "file:" + out,
	}
}

// tail keeps the end of what is written to it.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	const limit = 500
	*t = append(*t, p...)
	if n := len(*t); n > limit {
		*t = append((*t)[:0], (*t)[n-limit:]...)
	}
	return len(p), nil
}
