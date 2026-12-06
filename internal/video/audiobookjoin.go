package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// BookTags is what JoinAudiobook writes into the joined file, so the
// audiobooks scanner reads the right book from the file itself on every scan
// (m4b convention: album = title, artist = author).
type BookTags struct {
	Title, Author string
	// Cover is a JPEG to attach as the cover picture; "" for none.
	Cover string
	// PartTitles, when set, makes each part exactly one chapter named by its
	// entry (one per part, in order), whatever chapters the part carries: an
	// Open Yale course joins its MP3 lectures one chapter per lecture. nil
	// keeps each part's own chapters (LibriVox).
	PartTitles []string
}

// JoinAudiobook writes parts, in order, into one m4b at dst with every part's
// chapters (each shifted by the parts before it), tags and an optional cover.
// Stream copy, no re-encode: m4b (AAC) parts and MP3 parts alike, since the
// MP4 muxer carries MP3. A part with no chapters becomes one chapter named
// "Part N" (its PartTitles entry when the caller names the parts). The output is probed before it is accepted: its chapter
// count and duration must match the parts'.
//
// The plain concat demuxer drops chapters (measured: 0 of 28 survived), which
// is why they go through an ffmetadata file instead.
func JoinAudiobook(ctx context.Context, parts []string, tags BookTags, dst string) error {
	if len(parts) == 0 {
		return errors.New("no parts to join")
	}
	if tags.PartTitles != nil && len(tags.PartTitles) != len(parts) {
		return fmt.Errorf("%d part titles for %d parts", len(tags.PartTitles), len(parts))
	}
	dir := filepath.Dir(dst)
	var meta strings.Builder
	meta.WriteString(";FFMETADATA1\n")
	for _, kv := range [][2]string{{"title", tags.Title}, {"album", tags.Title}, {"artist", tags.Author}, {"album_artist", tags.Author}, {"genre", "Audiobook"}} {
		if kv[1] != "" {
			meta.WriteString(kv[0] + "=" + ffmetaEscape(kv[1]) + "\n")
		}
	}
	offset, chapters := 0.0, 0
	for i, p := range parts {
		pr, err := probeWaiting(ctx, p)
		if err != nil {
			return fmt.Errorf("read part %d: %w", i+1, err)
		}
		dur, _ := strconv.ParseFloat(pr.Format.Duration, 64)
		if dur <= 0 {
			return fmt.Errorf("part %d has no length", i+1)
		}
		chs := pr.Chapters
		switch {
		case tags.PartTitles != nil:
			chs = []ProbeChapter{{StartSec: 0, EndSec: dur, Title: tags.PartTitles[i]}}
		case len(chs) == 0:
			chs = []ProbeChapter{{StartSec: 0, EndSec: dur, Title: fmt.Sprintf("Part %d", i+1)}}
		}
		for _, c := range chs {
			fmt.Fprintf(&meta, "[CHAPTER]\nTIMEBASE=1/1000\nSTART=%d\nEND=%d\ntitle=%s\n",
				int64(math.Round((offset+c.StartSec)*1000)), int64(math.Round((offset+c.EndSec)*1000)), ffmetaEscape(c.Title))
			chapters++
		}
		offset += dur
	}

	metaPath := filepath.Join(dir, ".join-meta.txt")
	listPath := filepath.Join(dir, ".join-list.txt")
	defer os.Remove(metaPath)
	defer os.Remove(listPath)
	if err := os.WriteFile(metaPath, []byte(meta.String()), 0o600); err != nil {
		return err
	}
	var list strings.Builder
	for _, p := range parts {
		abs, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		list.WriteString("file '" + strings.ReplaceAll(abs, "'", `'\''`) + "'\n")
	}
	if err := os.WriteFile(listPath, []byte(list.String()), 0o600); err != nil {
		return err
	}

	args := []string{"-nostdin", "-v", "error", "-y",
		"-f", "concat", "-safe", "0", "-i", listPath, "-i", metaPath}
	if tags.Cover != "" {
		args = append(args, "-i", tags.Cover)
	}
	args = append(args, "-map", "0:a", "-map_metadata", "1", "-map_chapters", "1")
	if tags.Cover != "" {
		args = append(args, "-map", "2", "-disposition:v:0", "attached_pic")
	}
	args = append(args, "-c", "copy", "-movflags", "+faststart", "-f", "mp4", dst)

	// Wait for a slot as long as the caller allows: this is background work,
	// not a request that should fail fast when every slot is busy.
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
		return fmt.Errorf("ffmpeg join: %v: %s", runErr, tail(errBuf.String(), 300))
	}

	out, err := probeWaiting(ctx, dst)
	if err != nil {
		return fmt.Errorf("read the joined book: %w", err)
	}
	return checkJoined(out, chapters, offset)
}

// checkJoined accepts a joined book only when it has every chapter of its
// parts and runs as long as they do together (within 2 s plus 1%).
func checkJoined(out *ProbeResult, wantChapters int, wantSec float64) error {
	got, _ := strconv.ParseFloat(out.Format.Duration, 64)
	if len(out.Chapters) != wantChapters {
		return fmt.Errorf("the joined book has %d chapters, not %d", len(out.Chapters), wantChapters)
	}
	if math.Abs(got-wantSec) > 2+wantSec/100 {
		return fmt.Errorf("the joined book runs %.0fs, not %.0fs", got, wantSec)
	}
	return nil
}

// ffmetaEscape escapes the characters ffmetadata files treat specially.
func ffmetaEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '=', ';', '#', '\\', '\n':
			b.WriteRune('\\')
		case '\r':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
