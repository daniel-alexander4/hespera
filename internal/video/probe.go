package video

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ffmpegSem bounds total concurrent ffprobe/ffmpeg processes (probe, remux, and
// on-demand HLS segment transcodes). nil means unlimited. Configured once at
// startup via SetConcurrency, before any use.
var (
	ffmpegSem     chan struct{}
	ffmpegTimeout time.Duration
	segmentSem    chan struct{} // sub-cap on concurrent HLS segment transcodes
)

// SetConcurrency configures the global ffprobe/ffmpeg concurrency cap. A limit
// of <= 0 means unlimited (no semaphore). acquireTimeout bounds how long work
// waits for a slot; <= 0 waits indefinitely (subject to the caller's context).
func SetConcurrency(limit int, acquireTimeout time.Duration) {
	if limit <= 0 {
		ffmpegSem = nil
	} else {
		ffmpegSem = make(chan struct{}, limit)
	}
	ffmpegTimeout = acquireTimeout
}

// SetSegmentConcurrency caps how many on-demand HLS segment transcodes run at
// once — a sub-limit beneath the general gate. hls.js prefetches several segments
// to fill its forward buffer; without this, a prefetch burst spawns a transcode
// per segment and they collectively saturate the CPU (the per-segment spike).
// Serialising them (cap 1) keeps the peak to a single encode while still filling
// the buffer faster than realtime. <= 0 means unlimited (general gate only).
func SetSegmentConcurrency(limit int) {
	if limit <= 0 {
		segmentSem = nil
	} else {
		segmentSem = make(chan struct{}, limit)
	}
}

// ErrBusy marks an ffmpeg-gate acquire failure — a transient scheduling
// condition (every slot momentarily occupied), not a property of the input
// file. A caller that records a permanent per-file failure must treat an
// errors.Is(err, ErrBusy) error as retryable instead.
var ErrBusy = errors.New("ffmpeg gate busy")

// acquire blocks for a general ffmpeg concurrency slot and returns a release
// func. A nil semaphore (the default) means unlimited and never blocks. It
// honours ffmpegTimeout so foreground work (remux/burn-in/probe) fails fast when
// every slot is busy rather than hanging the request.
func acquire(ctx context.Context) (func(), error) { return acquireOn(ctx, ffmpegSem, true) }

// acquireSegment blocks for an HLS-segment-transcode slot (the sub-cap set by
// SetSegmentConcurrency); nil means unlimited. Unlike acquire it does NOT apply
// the short ffmpegTimeout: serialised prefetch bursts legitimately wait their
// turn (one builds in ~1.7s, so a few queue for a handful of seconds), and the
// caller's buildCtx (segBuildTimeout) is the real ceiling — a 2s fail-fast here
// would 500 the later segments in a burst.
func acquireSegment(ctx context.Context) (func(), error) { return acquireOn(ctx, segmentSem, false) }

// acquireOn blocks for a slot on sem and returns a release func. withTimeout
// wraps the wait in ffmpegTimeout (fail-fast); without it the wait is bounded
// only by ctx. A nil sem means unlimited and never blocks.
func acquireOn(ctx context.Context, sem chan struct{}, withTimeout bool) (func(), error) {
	if sem == nil {
		return func() {}, nil
	}
	if withTimeout && ffmpegTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ffmpegTimeout)
		defer cancel()
	}
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type ProbeResult struct {
	Format   ProbeFormat    `json:"format"`
	Streams  []ProbeStream  `json:"streams"`
	Chapters []ProbeChapter `json:"chapters,omitempty"`
}

// ProbeChapter is an embedded chapter marker (start/end in seconds + its title).
// Powers marker-based intro/recap/commercial skipping (skipsegments.go).
type ProbeChapter struct {
	StartSec float64 `json:"start_sec"`
	EndSec   float64 `json:"end_sec"`
	Title    string  `json:"title"`
}

type ProbeFormat struct {
	Duration string `json:"duration"`
	Size     string `json:"size"`
	BitRate  string `json:"bit_rate"`
	// CreationTime is the container's creation_time tag (RFC3339, usually UTC)
	// when present — a home clip's capture timestamp (photoscan's By Date view).
	CreationTime string `json:"creation_time,omitempty"`
}

type ProbeStream struct {
	Index     int    `json:"index"`
	CodecType string `json:"codec_type"`
	CodecName string `json:"codec_name"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Channels  int    `json:"channels"`
	// ColorTransfer is the video transfer characteristic (ffprobe's
	// color_transfer): "smpte2084" (PQ) or "arib-std-b67" (HLG) flag HDR, so a
	// frame grab can tonemap to SDR instead of producing a grey/washed thumbnail.
	ColorTransfer string `json:"color_transfer,omitempty"`
	// SampleAspectRatio / DisplayAspectRatio ("a:b" strings) flag anamorphic
	// video — e.g. a PAL DVD rip stored 702×576 but meant to display at 16:9.
	// The player corrects the picture when the browser misses the flag.
	// DisplayAspectRatio is deliberately NOT omitempty: its key's presence in
	// stored stream_info_json is the marker the reprobe jobs use to backfill
	// rows probed before these fields existed (omitempty would re-select
	// square-pixel files forever).
	SampleAspectRatio  string `json:"sample_aspect_ratio,omitempty"`
	DisplayAspectRatio string `json:"display_aspect_ratio"`
	Language           string
	Title              string
	IsDefault          bool
	// AttachedPic marks embedded cover art carried as a video stream (ffprobe's
	// disposition.attached_pic). It is deliberately NOT omitempty for the same
	// reason as DisplayAspectRatio: the key's presence in stored
	// stream_info_json is the marker the reprobe jobs use to backfill rows
	// probed before the field existed.
	AttachedPic bool `json:"attached_pic"`
}

// VideoDisplayAspect returns the first video stream's display aspect ratio as a
// float (width/height as intended for display), or 0 when unknown. Prefers the
// explicit DAR; falls back to storage dimensions × SAR for files that carry
// only a sample aspect. A square-pixel file returns its plain w/h.
func (p *ProbeResult) VideoDisplayAspect() float64 {
	for _, s := range p.Streams {
		if s.CodecType != "video" {
			continue
		}
		if r := parseAspect(s.DisplayAspectRatio); r > 0 {
			return r
		}
		if s.Width > 0 && s.Height > 0 {
			base := float64(s.Width) / float64(s.Height)
			if sar := parseAspect(s.SampleAspectRatio); sar > 0 {
				return base * sar
			}
			return base
		}
		return 0
	}
	return 0
}

// parseAspect parses ffprobe's "a:b" ratio strings; 0 for absent/degenerate
// values ("", "N/A", "0:1").
func parseAspect(ratio string) float64 {
	a, b, ok := strings.Cut(ratio, ":")
	if !ok {
		return 0
	}
	num, err1 := strconv.ParseFloat(a, 64)
	den, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || num <= 0 || den <= 0 {
		return 0
	}
	return num / den
}

// rawProbeStream matches ffprobe's JSON output, including nested tags/disposition.
type rawProbeStream struct {
	Index              int    `json:"index"`
	CodecType          string `json:"codec_type"`
	CodecName          string `json:"codec_name"`
	Width              int    `json:"width"`
	Height             int    `json:"height"`
	Channels           int    `json:"channels"`
	ColorTransfer      string `json:"color_transfer"`
	SampleAspectRatio  string `json:"sample_aspect_ratio"`
	DisplayAspectRatio string `json:"display_aspect_ratio"`
	Tags               struct {
		Language string `json:"language"`
		Title    string `json:"title"`
	} `json:"tags"`
	Disposition struct {
		Default     int `json:"default"`
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
}

type rawProbeChapter struct {
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	Tags      struct {
		Title string `json:"title"`
	} `json:"tags"`
}

type rawProbeFormat struct {
	Duration string `json:"duration"`
	Size     string `json:"size"`
	BitRate  string `json:"bit_rate"`
	Tags     struct {
		CreationTime string `json:"creation_time"`
	} `json:"tags"`
}

type rawProbeResult struct {
	Format   rawProbeFormat    `json:"format"`
	Streams  []rawProbeStream  `json:"streams"`
	Chapters []rawProbeChapter `json:"chapters"`
}

func Probe(ctx context.Context, filePath string) (*ProbeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	release, err := acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("ffprobe acquire slot: %w", err)
	}
	defer release()
	return runProbe(ctx, filePath)
}

// probeWaiting is Probe for background work: it waits for a slot for as long
// as ctx allows instead of failing fast, then gives ffprobe Probe's 30s.
func probeWaiting(ctx context.Context, filePath string) (*ProbeResult, error) {
	release, err := acquireOn(ctx, ffmpegSem, false)
	if err != nil {
		return nil, fmt.Errorf("ffprobe acquire slot: %w", err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return runProbe(ctx, filePath)
}

func runProbe(ctx context.Context, filePath string) (*ProbeResult, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "quiet",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-show_chapters",
		filePath,
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", filePath, err)
	}

	return parseProbeJSON(out)
}

func parseProbeJSON(data []byte) (*ProbeResult, error) {
	var raw rawProbeResult
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe json: %w", err)
	}
	result := &ProbeResult{
		Format: ProbeFormat{
			Duration:     raw.Format.Duration,
			Size:         raw.Format.Size,
			BitRate:      raw.Format.BitRate,
			CreationTime: raw.Format.Tags.CreationTime,
		},
		Streams: make([]ProbeStream, len(raw.Streams)),
	}
	for i, s := range raw.Streams {
		result.Streams[i] = ProbeStream{
			Index:              s.Index,
			CodecType:          s.CodecType,
			CodecName:          s.CodecName,
			Width:              s.Width,
			Height:             s.Height,
			Channels:           s.Channels,
			ColorTransfer:      s.ColorTransfer,
			SampleAspectRatio:  s.SampleAspectRatio,
			DisplayAspectRatio: s.DisplayAspectRatio,
			Language:           s.Tags.Language,
			Title:              s.Tags.Title,
			IsDefault:          s.Disposition.Default == 1,
			AttachedPic:        s.Disposition.AttachedPic == 1,
		}
	}
	for _, c := range raw.Chapters {
		start, err1 := strconv.ParseFloat(c.StartTime, 64)
		end, err2 := strconv.ParseFloat(c.EndTime, 64)
		if err1 != nil || err2 != nil || end <= start {
			continue
		}
		result.Chapters = append(result.Chapters, ProbeChapter{StartSec: start, EndSec: end, Title: c.Tags.Title})
	}
	return result, nil
}
