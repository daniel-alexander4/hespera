package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
)

// ErrHasSubtitles says a video already carries a subtitle stream, so
// MuxCaptions left it alone.
var ErrHasSubtitles = errors.New("the video already has subtitles")

// MuxCaptions writes dst: src with the SubRip file srt added as an MP4
// text subtitle track (mov_text) tagged lang, everything else copied. Hespera
// reads a file's own text subtitles and nothing beside it, so this is how a
// caption file comes along (TV → Free shows: MIT publishes some lectures'
// captions only as an .srt). A src that already has a subtitle stream is
// left alone (ErrHasSubtitles) — most of MIT's lectures carry their captions
// inside the MP4 already (8 of 9 sampled, 2026-12-05).
//
// Video and audio are mapped, never data tracks: an MP4 muxer can't take
// the hint/timecode tracks some old uploads carry.
func MuxCaptions(ctx context.Context, src, srt, lang, dst string) error {
	in, err := probeWaiting(ctx, src)
	if err != nil {
		return fmt.Errorf("read the video: %w", err)
	}
	for _, s := range in.Streams {
		if s.CodecType == "subtitle" {
			return ErrHasSubtitles
		}
	}
	args := []string{"-nostdin", "-v", "error", "-y", "-i", src, "-i", srt,
		"-map", "0:v", "-map", "0:a?", "-map", "1:s",
		"-c", "copy", "-c:s", "mov_text", "-metadata:s:s:0", "language=" + lang,
		"-movflags", "+faststart", "-f", "mp4", dst}
	// Background work: wait for a slot as long as the caller allows.
	release, err := acquireOn(ctx, ffmpegSem, false)
	if err != nil {
		return fmt.Errorf("ffmpeg acquire slot: %w", err)
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	release()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil {
		return fmt.Errorf("ffmpeg captions: %v: %s", runErr, tail(errBuf.String(), 300))
	}
	out, err := probeWaiting(ctx, dst)
	if err != nil {
		return fmt.Errorf("read the captioned video: %w", err)
	}
	return checkCaptioned(in, out)
}

// checkCaptioned accepts the muxed file only when it gained a subtitle
// track, kept every video and audio track, and runs as long as the original
// (within 2 s plus 1%).
func checkCaptioned(in, out *ProbeResult) error {
	count := func(p *ProbeResult, kind string) int {
		n := 0
		for _, s := range p.Streams {
			if s.CodecType == kind {
				n++
			}
		}
		return n
	}
	if count(out, "subtitle") != 1 {
		return errors.New("the captioned video has no subtitle track")
	}
	for _, kind := range []string{"video", "audio"} {
		if count(out, kind) != count(in, kind) {
			return fmt.Errorf("the captioned video lost a %s track", kind)
		}
	}
	a, _ := strconv.ParseFloat(in.Format.Duration, 64)
	b, _ := strconv.ParseFloat(out.Format.Duration, 64)
	if math.Abs(a-b) > 2+a/100 {
		return fmt.Errorf("the captioned video runs %.0fs, not %.0fs", b, a)
	}
	return nil
}
