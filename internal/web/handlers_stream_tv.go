package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hespera/internal/pathguard"
	"hespera/internal/playback"
	"hespera/internal/video"
)

// tvHLSCacheRoot is where built HLS assets live, under the data dir (not /tmp).
func (h *Handler) tvHLSCacheRoot() string {
	return filepath.Join(h.cfg.DataDir, "cache", "tv-hls")
}

// pruneTVCacheLoop periodically bounds the HLS cache by the configured size and
// age budgets. Runs for the process lifetime, like the job service.
func (h *Handler) pruneTVCacheLoop() {
	t := time.NewTicker(15 * time.Minute)
	defer t.Stop()
	for range t.C {
		h.pruneTVCacheOnce()
	}
}

// pruneTVCacheOnce runs one cache-prune sweep, recovering from any panic so a
// fault in PruneCache can't crash the whole process — this runs on a
// handler-spawned goroutine, which net/http's recovery does not cover.
func (h *Handler) pruneTVCacheOnce() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("tv cache prune panicked", "recover", r)
		}
	}()
	_ = video.PruneCache(h.tvHLSCacheRoot(), h.cfg.TVHLSCacheMaxBytes, h.cfg.TVCacheMaxAge)
	// The trickplay sprite cache is a sibling root the sweep must visit
	// explicitly (PruneCache only knows the one root it's handed). Sprites are
	// durable and content-keyed, so NO age TTL (maxAge 0) — a TTL would evict
	// sets the next scan immediately regenerates. Size-cap eviction is LRU
	// (serving touches the dir); dead sets are reclaimed by the trickplay
	// job's orphan sweep, not by age.
	_ = video.PruneCache(h.trickplayCacheRoot(), h.cfg.TrickplayCacheMaxBytes, 0)
	_ = video.PruneCache(h.tvArtCacheRoot(), tvArtCacheMaxBytes, 0)
	_ = video.PruneCache(h.musicEQCacheRoot(), musicEQCacheMaxBytes, 0)
}

type tvFileSource struct {
	absPath    string
	container  string
	size       int64
	streamJSON string
}

func (h *Handler) loadTVFileSource(ctx context.Context, fileID int64) (tvFileSource, error) {
	var s tvFileSource
	err := h.db.QueryRowContext(ctx,
		"SELECT abs_path, COALESCE(container,''), COALESCE(file_size_bytes,0), COALESCE(stream_info_json,'{}') FROM tv_series_files WHERE id=?",
		fileID,
	).Scan(&s.absPath, &s.container, &s.size, &s.streamJSON)
	return s, err
}

// resolveTVPath maps a stored abs_path to a real, contained path under the media root.
func (h *Handler) resolveTVPath(absPath string) (string, error) {
	return pathguard.ResolveExistingUnderRoot(filepath.Clean(h.cfg.MediaRoot), absPath)
}

type sessionTrack struct {
	Ordinal  int    `json:"ordinal"`
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"`
	Title    string `json:"title,omitempty"`
	Default  bool   `json:"default"`
	Text     bool   `json:"text,omitempty"`
}

type playbackSessionResponse struct {
	OK             bool              `json:"ok"`
	Decision       string            `json:"decision"`
	Protocol       string            `json:"protocol"`
	URL            string            `json:"url"`
	SubtitleURL    string            `json:"subtitle_url,omitempty"`
	Reasons        []playback.Reason `json:"reasons"`
	Container      string            `json:"container"`
	VideoCodec     string            `json:"video_codec"`
	AudioCodec     string            `json:"audio_codec"`
	DurationSecs   float64           `json:"duration_seconds"`
	ResumePosition float64           `json:"resume_position_seconds"`
	// ResumeUnknown: the saved place could not be read, so ResumePosition says
	// nothing. A player opening at the saved place must not start (setResume).
	ResumeUnknown bool `json:"resume_unknown,omitempty"`
	// StreamStart is where a progressive stream for the resume/seek position
	// will actually begin: a remux stream-copies video, so its input -ss lands
	// on the previous keyframe — up to one GOP before the requested position.
	// The client anchors streamStartOffset here so absolute-timed subtitle cues
	// and reported progress sit on the real timeline. Equals the requested
	// position whenever no snap applies (burn-in/direct/HLS, start 0,
	// non-indexed container, probe failure). See effectiveStreamStart.
	StreamStart    float64        `json:"stream_start_seconds"`
	Completed      bool           `json:"completed"`
	AudioTracks    []sessionTrack `json:"audio_tracks,omitempty"`
	SubtitleTracks []sessionTrack `json:"subtitle_tracks,omitempty"`
	// The track ordinals the server actually applied, echoing back any
	// defaults it resolved (language-preference audio, subtitles-on) so the
	// client's pickers stay in sync with the served stream. 0 = none/unpinned.
	AppliedAudio    int `json:"applied_audio"`
	AppliedSubtitle int `json:"applied_subtitle"`
	// Where each applied track came from: "request" (pinned by the client),
	// "show" / "film" (the show's or the film's saved choice), "settings" (a
	// playback default) or "file" (the file's own default). TV and movies only;
	// empty on the other players.
	AppliedAudioFrom    string        `json:"applied_audio_from,omitempty"`
	AppliedSubtitleFrom string        `json:"applied_subtitle_from,omitempty"`
	SkipSegments        []skipSegment `json:"skip_segments,omitempty"`
	Chapters            []chapterMark `json:"chapters,omitempty"`
	// VideoDAR is the source's intended display aspect ratio (width/height as a
	// float, 0 = unknown). The player compares it to the browser's rendered
	// aspect and corrects anamorphic video whose flag was lost in the pipeline.
	VideoDAR float64 `json:"video_dar,omitempty"`
	// Boost: this stream carries the dialogue boost the client asked for
	// (?boost=1, the Roku app; a browser makes its own). TV only.
	Boost bool `json:"boost,omitempty"`
}

// tvPlaybackSession resolves how a given client should play a TV file: the
// decision (direct/remux/transcode), the source URL for that decision, the
// available audio/subtitle tracks, and any resume position. The browser player
// calls this, then loads the returned URL.
func (h *Handler) tvPlaybackSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("file")), 10, 64)
	if err != nil || fileID <= 0 {
		jsonError(w, "invalid file id", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	aud := atoiDefault(q.Get("aud"), 0)
	sub := atoiDefault(q.Get("sub"), 0)
	// sub == -1 is the client's explicit "Off": without it, 0 can't distinguish
	// "initial load" (subtitles-on default applies) from "user switched them off"
	// (it must not re-apply and fight the user).
	subExplicitOff := sub < 0
	if subExplicitOff {
		sub = 0
	}
	mode := q.Get("mode")
	client := q.Get("client")

	src, err := h.loadTVFileSource(r.Context(), fileID)
	if err != nil {
		jsonError(w, "file not found", http.StatusNotFound)
		return
	}

	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(src.streamJSON), &probe)

	// When the client didn't pin an audio track, the user's default-audio-language
	// setting picks one first; else, when the default audio isn't stream index 0,
	// pin aud to its concrete 1-based ordinal so the decision (FromProbe→pickStream
	// evaluates the disposition default) and the served track (audioMap→0:a:(N-1),
	// via the emitted ?aud=N URL) agree. Otherwise Decide could green-light remux
	// on the default's codec while ffmpeg copies a different, incompatible index-0
	// track. A default that IS index 0 (ordinal 1) already agrees, so leave aud==0
	// (URL unchanged).
	//
	// The show's saved choice comes before the Settings defaults (pickTracks).
	t := h.pickTracks(r.Context(), &probe, aud, sub, subExplicitOff, "show", func() (trackChoice, bool) {
		return h.loadShowTrackChoice(r.Context(), fileID)
	})
	aud, sub, autoSub := t.aud, t.sub, t.autoSub

	mi := playback.FromProbe(&probe, src.container, src.size, aud, sub)
	// Dialogue boost is made while converting, so asking for it asks for a
	// conversion. A file without sound has nothing to boost.
	boost := q.Get("boost") == "1" && mi.AudioCodec != ""
	if boost {
		mode = "transcode"
	}
	profile, clientKey := sessionProfile(r, client, "tvPlaybackSession")
	profile = profile.WithCodecs(q.Get("can"))
	out := playback.Decide(profile, mi, mode)
	if autoSub && out.SubtitleBurnIn {
		// A default setting must never trigger a transcode. The auto pick is
		// text-only, but a profile that disallows text sidecars burns even text
		// subs in — drop the pick and re-decide without it.
		sub = 0
		mi = playback.FromProbe(&probe, src.container, src.size, aud, sub)
		out = playback.Decide(profile, mi, mode)
	}

	// A selected bitmap subtitle must be burned in, which the segment-on-demand
	// HLS path can't do (per-segment input seeks drop stateful display sets). Route
	// it to the continuous progressive burn-in transcode instead, played as a
	// direct <video src> (protocol "file"), like the remux path.
	streamU := streamURL(out.Decision, fileID, aud)
	protocol := string(out.Protocol)
	if out.SubtitleBurnIn && sub > 0 {
		streamU = fmt.Sprintf("/stream/tv-burnin/%d?sub=%d&aud=%d", fileID, sub, aud)
		protocol = string(playback.ProtocolFile)
		boost = false // the burn-in stream has none
	}
	streamU = withClientHint(streamU, clientKey)
	if boost {
		streamU += "&boost=1"
		if !strings.Contains(streamU, "?") {
			streamU = strings.Replace(streamU, "&", "?", 1)
		}
	}

	resp := playbackSessionResponse{
		OK:              true,
		Decision:        string(out.Decision),
		Protocol:        protocol,
		URL:             streamU,
		Reasons:         out.Reasons,
		Container:       mi.Container,
		VideoCodec:      mi.VideoCodec,
		AudioCodec:      mi.AudioCodec,
		DurationSecs:    durationSeconds(probe.Format.Duration),
		AudioTracks:     audioTracks(&probe),
		SubtitleTracks:  subtitleTracks(&probe),
		AppliedAudio:    aud,
		AppliedSubtitle: sub,
		VideoDAR:        probe.VideoDisplayAspect(),
		Boost:           boost,

		AppliedAudioFrom:    t.audFrom,
		AppliedSubtitleFrom: t.subFrom,
	}
	cleanPath, perr := h.resolveTVPath(src.absPath)
	if perr != nil {
		cleanPath = ""
	}
	resp.SkipSegments = skipSegmentsFor(&probe, cleanPath)
	resp.Chapters = chapterMarks(&probe)
	resp.SkipSegments = append(resp.SkipSegments, h.dbTVSkipSegments(r.Context(), fileID)...)
	// Lazily fingerprint this episode's season for intros, once, in the background
	// (gentle on I/O — only seasons you play, gated by a per-season marker). Its
	// segments land on a later session for the season; this play isn't blocked.
	h.maybeAutoDetectIntros(r.Context(), fileID)
	if out.SubtitleSidecar && sub > 0 {
		resp.SubtitleURL = fmt.Sprintf("/stream/tv-subtitles/%d?track=%d", fileID, sub)
	}
	// Watched and resume are independent: a completed item still resumes a genuine
	// partial re-watch. resumePosition is the sole owner of "is there anything to
	// resume" — it drops a position sitting at the end of a finished playthrough,
	// which would otherwise seek to the credits and instantly auto-advance Up Next.
	h.setResume(r.Context(), &resp, "tv", fileID, h.loadTVProgress)
	// Where the progressive stream will actually begin, for the position the
	// client is about to request: the seek target it sent (?start=, present on
	// in-play seeks) else the resume position it will adopt from this response.
	startReq := resp.ResumePosition
	if raw := q.Get("start"); raw != "" {
		startReq = parseStartParam(raw, resp.DurationSecs)
	}
	isRemux := out.Decision == playback.DirectStream && !(out.SubtitleBurnIn && sub > 0)
	resp.StreamStart = h.effectiveStreamStart(r.Context(), cleanPath, mi.Container, isRemux, startReq)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func streamURL(d playback.Decision, fileID int64, aud int) string {
	switch d {
	case playback.DirectPlay:
		return fmt.Sprintf("/stream/tv/%d", fileID)
	case playback.DirectStream:
		return fmt.Sprintf("/stream/tv-remux/%d?aud=%d", fileID, aud)
	default:
		if aud > 0 {
			return fmt.Sprintf("/stream/tv-hls/%d/index.m3u8?aud=%d", fileID, aud)
		}
		return fmt.Sprintf("/stream/tv-hls/%d/index.m3u8", fileID)
	}
}

func (h *Handler) loadTVProgress(ctx context.Context, fileID int64) (pos, dur float64, completed bool, err error) {
	return scanProgress(h.db.QueryRowContext(ctx,
		"SELECT position_seconds, duration_seconds, completed FROM tv_playback_progress WHERE file_id=?", fileID))
}

// streamTVRemux repackages the source into a fragmented MP4 (codecs copied) and
// streams it. Used for the direct-stream decision (compatible codecs, wrong
// container). HEAD does not spawn ffmpeg.
func (h *Handler) streamTVRemux(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := pathID(r, "/stream/tv-remux/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	src, err := h.loadTVFileSource(r.Context(), fileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveTVPath(src.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "video/mp4")
	if r.Method == http.MethodHead {
		return
	}
	aud := atoiDefault(r.URL.Query().Get("aud"), 0)
	total := storedDuration(src)
	start := parseStartParam(r.URL.Query().Get("start"), total)
	ch, encodeAudio := h.remuxAudioPlan(r, src.streamJSON, src.container, src.size, aud)
	args := video.RemuxArgs(clean, aud, start, ch, encodeAudio)
	streamProgressive(w, r, args, maxf(total-start, 0), "tv remux stream", fileID)
}

// countingWriter reports whether any response bytes have reached the client.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// streamProgressive runs a progressive (remux / burn-in) ffmpeg stream and — this is
// the whole point — ABORTS the connection if ffmpeg dies after bytes have already
// gone out, instead of letting net/http finish the response cleanly.
//
// A clean EOF is a lie the browser cannot see through. These streams carry a moov
// whose duration we patch to the FULL episode length, so when the body simply ends,
// the browser concludes the file is complete. Verified in a live Chrome by killing
// the ffmpeg behind a playing episode: at the truncation point it set currentTime,
// duration AND buffered.end all to the declared 1767s and fired 'ended' — so the
// episode was marked WATCHED and Up Next auto-advanced into the next one, 12 seconds
// into a 29-minute show. There is no client-side signal left to detect this with;
// every one of them reports a complete file. So the server must not claim one.
//
// panic(http.ErrAbortHandler) is net/http's documented way to drop a connection
// without a clean terminator (and without logging a stack). The browser then sees a
// broken stream — which is the truth — and the player's stall watchdog recovers it.
func streamProgressive(w http.ResponseWriter, r *http.Request, args []string, streamDurSec float64, logMsg string, fileID int64) {
	cw := &countingWriter{w: w}
	err := video.StreamFFmpegPatchMoov(r.Context(), cw, args, streamDurSec)
	if err == nil || r.Context().Err() != nil {
		return // finished, or the client simply went away mid-stream
	}
	slog.Warn(logMsg, "file_id", fileID, "err", err)
	if cw.n > 0 {
		panic(http.ErrAbortHandler) // never hand the browser a clean end to a dead stream
	}
	http.Error(w, "stream failed", http.StatusInternalServerError)
}

// remuxAudioPlan resolves what a remux must do with its audio: re-encode it to
// AAC (and with how many source channels, for the shared downmix filter) or copy
// it through. It is derived from the same stored probe and client profile the
// playback session used, deliberately rather than from an encode/copy query
// parameter — the stream that gets served must agree with the decision the
// session published, and a client must not be able to ask for a copy the muxer
// cannot perform (fmp4CopyableAudio gates that whatever profile is named). The
// profile comes from the ?client= hint the session put on the URL, else the UA
// (streamRequestProfile). Shared by the TV, movie, photo and audiobook remux
// handlers.
func (h *Handler) remuxAudioPlan(r *http.Request, streamJSON, container string, size int64, aud int) (srcChannels int, encodeAudio bool) {
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(streamJSON), &probe)
	mi := playback.FromProbe(&probe, container, size, aud, 0)
	profile := streamRequestProfile(r)
	return audioChannels(&probe, aud), playback.RemuxAudioNeedsTranscode(profile, mi.AudioCodec, mi.HasAudio)
}

// streamTVBurnIn transcodes the file with a bitmap subtitle (PGS/DVD/DVB) burned
// into the video, streamed as a progressive fragmented MP4. Used when a selected
// subtitle can't be a text sidecar; the decision layer forces this via
// Output.SubtitleBurnIn. The whole file is decoded continuously (the bitmap sub
// decoder is stateful), so unlike the HLS path this stream is not seekable. HEAD
// does not spawn ffmpeg.
func (h *Handler) streamTVBurnIn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := pathID(r, "/stream/tv-burnin/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	src, err := h.loadTVFileSource(r.Context(), fileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Burn-in is only for bitmap subs; a text track is delivered as a sidecar, so
	// 404 a text or out-of-range ordinal (mirrors the subtitle endpoint, inverted).
	sub := atoiDefault(r.URL.Query().Get("sub"), 0)
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(src.streamJSON), &probe)
	subs := subtitleTracks(&probe)
	if sub < 1 || sub > len(subs) || subs[sub-1].Text {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveTVPath(src.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "video/mp4")
	if r.Method == http.MethodHead {
		return
	}
	aud := atoiDefault(r.URL.Query().Get("aud"), 0)
	total := durationSeconds(probe.Format.Duration)
	start := parseStartParam(r.URL.Query().Get("start"), total)
	streamProgressive(w, r, video.BurnInArgs(clean, sub, aud, 1080, start, audioChannels(&probe, aud)), maxf(total-start, 0), "tv burn-in stream", fileID)
}

var hlsAssetName = regexp.MustCompile(`^(index\.m3u8|seg\d+\.ts)$`)

// hlsMaxHeight is the segment-transcode downscale ceiling. One constant for the
// playlist and the segment so the v=<cache key> on each segment URL
// (VODPlaylist) names the segments EnsureSegment actually builds. A client
// profile may set a lower one for TV (hlsHeight).
const hlsMaxHeight = 1080

// streamTVHLS serves a segment-on-demand HLS asset for a file. The manifest is a
// synthetic VOD playlist (all segments listed up front from the source duration,
// #EXT-X-ENDLIST) so the player knows the full episode length immediately and
// can seek anywhere; each segment is transcoded lazily on first request and
// cached. This is what lets the scrubber span the whole episode and seek
// forward/back during a transcode, instead of waiting for a linear encode.
func (h *Handler) streamTVHLS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rest := pathSegment(r, "/stream/tv-hls/")
	idStr, name, _ := strings.Cut(rest, "/")
	if name == "" {
		name = "index.m3u8"
	}
	if !hlsAssetName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	fileID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || fileID <= 0 {
		http.NotFound(w, r)
		return
	}
	src, err := h.loadTVFileSource(r.Context(), fileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveTVPath(src.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}
	st, err := os.Stat(clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	dur := h.tvDuration(r.Context(), src, clean)
	if dur <= 0 {
		httpError(w, http.StatusInternalServerError, "transcode failed", "unknown source duration", "handler", "streamTVHLS", "file_id", fileID)
		return
	}

	if strings.HasSuffix(name, ".m3u8") {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			return
		}
		fmt.Fprint(w, segmentsForClient(video.VODPlaylist(dur, clean, st.ModTime(), st.Size(), hlsHeight(r), atoiDefault(r.URL.Query().Get("aud"), 0), r.URL.Query().Get("boost") == "1"), r))
		return
	}

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if r.Method == http.MethodHead {
		return // don't transcode a segment just to answer a HEAD
	}
	index, err := segmentIndex(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(src.streamJSON), &probe)
	aud := atoiDefault(r.URL.Query().Get("aud"), 0)
	segPath, err := video.EnsureSegment(r.Context(), h.tvHLSCacheRoot(), clean, st.ModTime(), st.Size(), hlsHeight(r), index, dur, audioChannels(&probe, aud), aud, r.URL.Query().Get("boost") == "1")
	if err != nil {
		if r.Context().Err() != nil {
			return // client gave up while the segment built
		}
		httpError(w, http.StatusInternalServerError, "transcode failed", "hls segment", "handler", "streamTVHLS", "file_id", fileID, "seg", index, "err", err)
		return
	}
	f, err := os.Open(segPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// tvDuration returns the source's duration in seconds, preferring the stored
// probe (written at scan time) and falling back to a live ffprobe only when it's
// absent — the synthetic VOD manifest needs the full length up front.
func (h *Handler) tvDuration(ctx context.Context, src tvFileSource, clean string) float64 {
	if d := storedDuration(src); d > 0 {
		return d
	}
	if p, err := video.Probe(ctx, clean); err == nil {
		return durationSeconds(p.Format.Duration)
	}
	return 0
}

// segmentIndex parses the N from a "segNNNNN.ts" asset name (already whitelisted
// by hlsAssetName).
func segmentIndex(name string) (int, error) {
	return strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "seg"), ".ts"))
}

// streamTVSubtitles extracts a text subtitle track and streams it as WebVTT.
func (h *Handler) streamTVSubtitles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := pathID(r, "/stream/tv-subtitles/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	track := atoiDefault(r.URL.Query().Get("track"), 1)
	src, err := h.loadTVFileSource(r.Context(), fileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Only text subtitle tracks are deliverable as a WebVTT sidecar; validate the
	// 1-based index against the probed streams (and that it's text) so a bad or
	// bitmap track gets a clean 404 instead of an empty 200 — ffmpeg would
	// otherwise fail after the text/vtt header was already written. Bitmap subs are
	// delivered by burn-in instead (streamTVBurnIn), not as a sidecar here.
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(src.streamJSON), &probe)
	subs := subtitleTracks(&probe)
	if track < 1 || track > len(subs) || !subs[track-1].Text {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveTVPath(src.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-i", clean,
		"-map", fmt.Sprintf("0:s:%d", track-1),
		"-f", "webvtt", "pipe:1",
	}
	vtt, err := extractVTT(r.Context(), args)
	if err != nil {
		slog.Warn("tv subtitle extract", "file_id", fileID, "track", track, "err", err)
		http.Error(w, "subtitle extract failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(vtt)
}

func audioTracks(p *video.ProbeResult) []sessionTrack {
	return tracksOfType(p, "audio", false)
}

// defaultAudioOrdinal returns the 1-based ordinal (among audio streams) of the
// disposition-default audio track, or 1 if none is flagged / there are no audio
// streams. Used to pin "which track is track 0" so the playback decision and the
// served ffmpeg map agree (audioMap(N)→0:a:(N-1), pickStream(N)→audio[N-1]).
func defaultAudioOrdinal(p *video.ProbeResult) int {
	if p == nil {
		return 1
	}
	idx := 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, "audio") {
			continue
		}
		idx++
		if s.IsDefault {
			return idx
		}
	}
	return 1
}

// preferredAudioOrdinal returns the 1-based ordinal (among audio streams) of
// the stream whose language tag matches the user's default-audio-language
// setting, or 0 when the preference is empty or nothing matches. Among several
// matches the disposition-default stream wins (usually the main mix), else the
// first. Untagged streams never match — the preference silently no-ops on them.
func preferredAudioOrdinal(p *video.ProbeResult, pref string) int {
	if p == nil || pref == "" {
		return 0
	}
	first, idx := 0, 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, "audio") {
			continue
		}
		idx++
		if !langsMatch(pref, s.Language) {
			continue
		}
		if s.IsDefault {
			return idx
		}
		if first == 0 {
			first = idx
		}
	}
	return first
}

// preferredTextSubOrdinal returns the 1-based ordinal (among subtitle streams)
// of the text subtitle to auto-enable when subtitles default on: a
// language-matching text track when a preference is set (no match → no auto
// pick, never a surprise wrong-language sub), else any text track. Bitmap
// tracks are never picked — burn-in forces a transcode, which a default
// setting must not silently trigger. Disposition-default wins among
// candidates, else the first.
func preferredTextSubOrdinal(p *video.ProbeResult, pref string) int {
	if p == nil {
		return 0
	}
	first, idx := 0, 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, "subtitle") {
			continue
		}
		idx++
		if !playback.IsTextSubtitle(s.CodecName) {
			continue
		}
		if pref != "" && !langsMatch(pref, s.Language) {
			continue
		}
		if s.IsDefault {
			return idx
		}
		if first == 0 {
			first = idx
		}
	}
	return first
}

func subtitleTracks(p *video.ProbeResult) []sessionTrack {
	return tracksOfType(p, "subtitle", true)
}

// audioChannels returns the channel count of the selected audio stream (ordinal
// 1-based among audio streams, 0 = first/default), so a transcode can choose a
// dialogue-forward downmix for multichannel sources. 0 if unknown — the arg
// builder then keeps the standard stereo fold.
func audioChannels(p *video.ProbeResult, ordinal int) int {
	if p == nil {
		return 0
	}
	idx := 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, "audio") {
			continue
		}
		idx++
		if (ordinal <= 0 && idx == 1) || idx == ordinal {
			return s.Channels
		}
	}
	return 0
}

func tracksOfType(p *video.ProbeResult, codecType string, classifyText bool) []sessionTrack {
	if p == nil {
		return nil
	}
	var out []sessionTrack
	ordinal := 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, codecType) {
			continue
		}
		ordinal++
		t := sessionTrack{
			Ordinal:  ordinal,
			Codec:    strings.ToLower(s.CodecName),
			Language: s.Language,
			Title:    s.Title,
			Default:  s.IsDefault,
		}
		if classifyText {
			t.Text = playback.IsTextSubtitle(s.CodecName)
		}
		out = append(out, t)
	}
	return out
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func durationSeconds(s string) float64 {
	if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
		return f
	}
	return 0
}

// storedDuration parses the source's duration from its stored probe (no live
// ffprobe). Used to clamp the resume offset; 0 if unknown.
func storedDuration(src tvFileSource) float64 {
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(src.streamJSON), &probe)
	return durationSeconds(probe.Format.Duration)
}

// parseStartParam reads the ?start= resume offset for the progressive stream
// endpoints (remux, burn-in), clamped to [0, duration). Absent/invalid → 0 so
// the stream begins at the top. These paths can't byte-range/segment-seek, so a
// server-side input -ss is the only way they can resume mid-file.
func parseStartParam(raw string, durationSec float64) float64 {
	s, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || s <= 0 {
		return 0
	}
	if durationSec > 1 && s > durationSec-1 {
		s = durationSec - 1
	}
	return s
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// --- Watched flag + resume point: one fix, two halves (neither works alone) ---
//
// Why the three playback-progress upserts write `completed = MAX(completed,
// excluded.completed)` rather than taking the client's value: the client reports
// `completed` on EVERY progress beacon — the 15s tick, `pause`, `beforeunload`,
// `turbo:before-cache` — and reports `false` unless it has personally watched this
// playthrough reach the end (`completedReported` starts false on every page load
// and is never seeded from the session). So `false` means "I haven't seen it
// finish", NOT "this is unwatched" — and a blind `completed=excluded.completed`
// upsert read it as the latter and revoked the flag. Three sequences cleared a ✓
// the user had earned: a genuine finish (the unload beacon, fired after Up Next
// advanced), the 90%-watched auto-complete (the very next tick), and merely
// OPENING a watched episode (its first tick). Earn-only at the upsert is the
// structural fix — it holds for a stale cached client, a second device, and any
// future client, none of which a client-side guard would cover. Clearing keeps its
// own dedicated owner, markWatched, which also zeroes the position, so "mark
// unwatched" still yields a clean slate.

// resumeEndGuardSecs is how close to the end a stored position may be before it
// stops being a resume point and becomes the residue of a finished playthrough.
const resumeEndGuardSecs = 15

// resumePosition decides what the player actually starts at, and is the ONLY
// owner of that decision (the client no longer second-guesses it).
//
// A position within resumeEndGuardSecs of the end is not somewhere you left off —
// it is where a finished playthrough stopped. Handing it back seeks the player to
// the credits, which fires `ended` immediately, which auto-advances Up Next into
// the NEXT episode. That is not hypothetical: because the watched flag was being
// revoked on unload (above), every finished episode has been left at
// `completed=0, position≈duration`, so re-opening one already skips straight past
// it. Which is why this guard is deliberately NOT conditioned on `completed` —
// gating it on the flag would leave exactly those already-written rows still
// auto-skipping.
//
// Everything short of that resumes as stored, INCLUDING a completed item: once the
// flag is sticky, a partial re-watch of a watched episode keeps both its ✓ and its
// resume point, which is the whole point of holding the two independent. An unknown
// duration (0) can't be judged, so the stored position is honored.
func resumePosition(pos, dur float64) float64 {
	if dur > 0 && pos >= dur-resumeEndGuardSecs {
		return 0
	}
	return pos
}

// indexBackedContainer reports whether the container's demuxer seek is
// reproducible — i.e. ffprobe's -read_intervals lands where ffmpeg's input -ss
// will (measured identical on mp4 and mkv). mpegts is deliberately absent: its
// index-less seek OVERSHOOTS the request and ffprobe and ffmpeg land in
// different places, so no reliable stream start exists to report there — a
// wrong correction would be worse than none.
func indexBackedContainer(container string) bool {
	switch container {
	case "mkv", "webm", "mp4", "m4v", "mov":
		return true
	}
	return false
}

// effectiveStreamStart resolves where the progressive stream for startSec will
// actually begin (the session's stream_start_seconds). Only a remux needs the
// correction: it stream-copies video, so an input -ss lands on the previous
// keyframe, up to one GOP before the request. Burn-in re-encodes (accurate
// seek → exact) and direct/HLS seek natively, so everything else — including
// any lookup failure and non-index-backed containers — answers startSec
// unchanged, which is exactly the pre-correction behavior.
func (h *Handler) effectiveStreamStart(ctx context.Context, cleanPath, container string, isRemux bool, startSec float64) float64 {
	if !isRemux || startSec <= 0 || cleanPath == "" || !indexBackedContainer(container) {
		return startSec
	}
	landing, err := video.SeekLanding(ctx, cleanPath, startSec)
	if err != nil {
		return startSec
	}
	return landing
}
