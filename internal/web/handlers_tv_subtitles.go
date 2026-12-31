package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hespera/internal/opensubtitles"
	"hespera/internal/tvscan"
)

// langPattern validates an ISO-ish language code used in cache file names and
// queries — lowercase letters with an optional region suffix (en, pt-br, zh-cn).
var langPattern = regexp.MustCompile(`^[a-z]{2,3}(-[a-z]{2,4})?$`)

// tvSubtitlesCacheRoot is where downloaded+converted external subtitles live,
// under the data dir (not /tmp). Keyed by the OpenSubtitles file id + language
// so re-watching a file reuses the cached WebVTT and never spends quota twice.
func (h *Handler) tvSubtitlesCacheRoot() string {
	return filepath.Join(h.cfg.DataDir, "subtitles")
}

// tvIdentityForSubtitles loads the TMDB series id + season + episode for a TV
// file, so an OpenSubtitles search is keyed off the ids we already stored rather
// than a fuzzy title query.
func (h *Handler) tvIdentityForSubtitles(r *http.Request, fileID int64) (seriesID string, season, episode int, ok bool) {
	var epCSV string
	err := h.db.QueryRowContext(r.Context(), `
SELECT i.series_id, i.season_number, i.episode_numbers_csv
FROM tv_series_identities i
WHERE i.file_id = ? AND i.status = 'matched'
`, fileID).Scan(&seriesID, &season, &epCSV)
	// A local show has no TMDB id to search by.
	if err != nil || strings.TrimSpace(seriesID) == "" || season < 0 || tvscan.IsLocalSeries(seriesID) {
		return "", 0, 0, false
	}
	episode = firstEpNum(epCSV)
	if episode <= 0 || episode >= 1<<30 {
		return "", 0, 0, false
	}
	return seriesID, season, episode, true
}

// tvSubtitlesSearch finds candidate subtitles for a TV file on OpenSubtitles.
// GET /tv/subtitles/search?file=<id>&lang=<code>
func (h *Handler) tvSubtitlesSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("file")), 10, 64)
	if err != nil || fileID <= 0 {
		jsonError(w, "invalid file id", http.StatusBadRequest)
		return
	}
	lang := normalizeLang(r.URL.Query().Get("lang"))

	client := opensubtitles.New(h.effectiveOpenSubtitlesKey(r.Context()), h.effectiveOpenSubtitlesUserAgent(r.Context()))
	if client == nil {
		jsonError(w, "subtitle search is not configured (set an OpenSubtitles API key in Settings)", http.StatusServiceUnavailable)
		return
	}

	seriesID, season, episode, ok := h.tvIdentityForSubtitles(r, fileID)
	if !ok {
		jsonError(w, "this file is not matched to a TMDB episode", http.StatusNotFound)
		return
	}

	results, err := client.Search(r.Context(), seriesID, season, episode, lang)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "subtitle search failed", "opensubtitles search", "handler", "tvSubtitlesSearch", "file_id", fileID, "err", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": results})
}

// movieTMDBForSubtitles loads a matched movie file's TMDB id, so an OpenSubtitles
// movie search is keyed off the stored id rather than a fuzzy title query. Movies
// have no season/episode, so this resolves a single id (contrast
// tvIdentityForSubtitles).
func (h *Handler) movieTMDBForSubtitles(r *http.Request, fileID int64) (tmdbID string, ok bool) {
	var id int64
	err := h.db.QueryRowContext(r.Context(), `
SELECT tmdb_id FROM movie_files WHERE id = ? AND match_status = 'matched'
`, fileID).Scan(&id)
	if err != nil || id <= 0 {
		return "", false
	}
	return strconv.FormatInt(id, 10), true
}

// movieSubtitlesSearch finds candidate subtitles for a movie file on OpenSubtitles.
// GET /movie/subtitles/search?file=<id>&lang=<code>
func (h *Handler) movieSubtitlesSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("file")), 10, 64)
	if err != nil || fileID <= 0 {
		jsonError(w, "invalid file id", http.StatusBadRequest)
		return
	}
	lang := normalizeLang(r.URL.Query().Get("lang"))

	client := opensubtitles.New(h.effectiveOpenSubtitlesKey(r.Context()), h.effectiveOpenSubtitlesUserAgent(r.Context()))
	if client == nil {
		jsonError(w, "subtitle search is not configured (set an OpenSubtitles API key in Settings)", http.StatusServiceUnavailable)
		return
	}

	tmdbID, ok := h.movieTMDBForSubtitles(r, fileID)
	if !ok {
		jsonError(w, "this file is not matched to a TMDB movie", http.StatusNotFound)
		return
	}

	results, err := client.SearchMovie(r.Context(), tmdbID, lang)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "subtitle search failed", "opensubtitles search", "handler", "movieSubtitlesSearch", "file_id", fileID, "err", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": results})
}

// subtitlesFetch downloads a chosen subtitle, converts it to WebVTT, caches it,
// and returns a URL the player can attach. Cache-first, so a re-watch costs no
// quota. It is media-agnostic — the cache is keyed by the OpenSubtitles file id
// alone; getPrefix ("/tv" or "/movie") only selects which get-endpoint the
// returned URL names. POST form: file_id, lang.
func (h *Handler) subtitlesFetch(w http.ResponseWriter, r *http.Request, getPrefix string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		jsonError(w, "bad request", http.StatusBadRequest)
		return
	}
	osFileID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("file_id")), 10, 64)
	if err != nil || osFileID <= 0 {
		jsonError(w, "invalid file_id", http.StatusBadRequest)
		return
	}
	lang := normalizeLang(r.FormValue("lang"))

	cachePath := h.subtitleCachePath(osFileID, lang)
	// Cache-first: a previously fetched+converted file is reused without spending
	// any download quota.
	if _, statErr := os.Stat(cachePath); statErr == nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": subtitleGetURL(getPrefix, osFileID, lang)})
		return
	}

	client := h.osClient(r.Context())
	if client == nil {
		jsonError(w, "subtitle download is not configured", http.StatusServiceUnavailable)
		return
	}

	creds := h.effectiveOpenSubtitlesCreds(r.Context())
	link, fileName, signedIn, err := h.osDownload(r.Context(), client, creds, osFileID)
	var quota *opensubtitles.QuotaError
	if errors.As(err, &quota) {
		jsonErr(w, http.StatusTooManyRequests, h.osQuotaMessage(quota, creds, signedIn), "opensubtitles daily limit reached", "handler", "subtitlesFetch", "os_file_id", osFileID, "signed_in", signedIn)
		return
	}
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "subtitle download failed", "opensubtitles download", "handler", "subtitlesFetch", "os_file_id", osFileID, "err", err)
		return
	}
	// SSRF guard: only ever fetch the link OpenSubtitles handed back, and only if
	// it points at opensubtitles.com — never an arbitrary client-supplied URL.
	if !isOpenSubtitlesHost(link) {
		jsonErr(w, http.StatusBadGateway, "subtitle download failed", "download link host rejected", "handler", "subtitlesFetch", "link", link)
		return
	}

	if err := h.cacheConvertedSubtitle(r, link, fileName, cachePath); err != nil {
		jsonErr(w, http.StatusBadGateway, "subtitle conversion failed", "fetch+convert subtitle", "handler", "subtitlesFetch", "os_file_id", osFileID, "err", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": subtitleGetURL(getPrefix, osFileID, lang)})
}

// tvSubtitlesFetch and movieSubtitlesFetch are the routed entry points; they share
// subtitlesFetch and differ only in the get-endpoint the returned URL names.
func (h *Handler) tvSubtitlesFetch(w http.ResponseWriter, r *http.Request) {
	h.subtitlesFetch(w, r, "/tv")
}
func (h *Handler) movieSubtitlesFetch(w http.ResponseWriter, r *http.Request) {
	h.subtitlesFetch(w, r, "/movie")
}

// subtitlesGet serves a cached, converted WebVTT subtitle. Media-agnostic (the
// cache is keyed by the OpenSubtitles file id), registered under both
// /tv/subtitles/get and /movie/subtitles/get.
// GET .../subtitles/get?file_id=<id>&lang=<code>
func (h *Handler) subtitlesGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	osFileID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("file_id")), 10, 64)
	if err != nil || osFileID <= 0 {
		http.NotFound(w, r)
		return
	}
	lang := normalizeLang(r.URL.Query().Get("lang"))
	path := h.subtitleCachePath(osFileID, lang)
	f, err := os.Open(path)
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
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filepath.Base(path), fi.ModTime(), f)
}

// cacheConvertedSubtitle fetches the subtitle from link, converts it to WebVTT
// via ffmpeg, and writes it atomically to cachePath (temp + rename so a partial
// file is never served).
func (h *Handler) cacheConvertedSubtitle(r *http.Request, link, fileName, cachePath string) error {
	// Decide the demuxer before spending the fetch: an unknown format is refused
	// rather than handed to ffmpeg's auto-detection.
	if _, err := subtitleConvertArgs("", fileName, link); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		return err
	}

	// Download the raw subtitle to a temp file ffmpeg can read.
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, link, nil)
	if err != nil {
		return err
	}
	// The link host was validated before this call, but the default client would
	// follow a redirect to anywhere; re-validate every hop (an attacker-shaped 3xx
	// off opensubtitles.com could otherwise reach an internal address — SSRF), and
	// bound the transfer so a stalled CDN can't pin the request (and its ffmpeg slot).
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			if !isOpenSubtitlesHost(req.URL.String()) {
				return fmt.Errorf("refusing redirect to non-opensubtitles host %q", req.URL.Hostname())
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download link: status %d", resp.StatusCode)
	}
	rawFile, err := os.CreateTemp(filepath.Dir(cachePath), "sub-*.raw")
	if err != nil {
		return err
	}
	rawPath := rawFile.Name()
	defer os.Remove(rawPath)
	if _, err := io.Copy(rawFile, io.LimitReader(resp.Body, 10<<20)); err != nil {
		rawFile.Close()
		return err
	}
	rawFile.Close()

	// Convert to WebVTT (overlap-clamped via extractVTT), then write to a temp
	// file and atomically rename into place.
	// Note: non-UTF-8 source encodings (latin1/cp1251) may render garbled; a
	// future enhancement is charset detection via -sub_charenc (see pending.md).
	args, err := subtitleConvertArgs(rawPath, fileName, link)
	if err != nil {
		return err
	}
	vtt, err := extractVTT(r.Context(), args)
	if err != nil {
		return err
	}
	tmpVTT, err := os.CreateTemp(filepath.Dir(cachePath), "sub-*.vtt")
	if err != nil {
		return err
	}
	tmpPath := tmpVTT.Name()
	_, werr := tmpVTT.Write(vtt)
	tmpVTT.Close()
	if werr != nil {
		os.Remove(tmpPath)
		return werr
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

// subtitleDemuxers maps a downloaded subtitle's extension to the one ffmpeg
// demuxer allowed to read it. The bytes come from a third party, and ffmpeg's
// auto-detection would let them name any demuxer it has — including playlist
// formats (hls, concat) that open further files and URLs.
var subtitleDemuxers = map[string]string{
	".srt": "srt",
	".vtt": "webvtt",
	".ass": "ass",
	".ssa": "ass",
}

// subtitleConvertArgs is the ffmpeg argv converting a downloaded OpenSubtitles
// file to WebVTT, with the input format pinned. The format comes from the file
// name OpenSubtitles declared, else the link's path; with neither naming an
// extension it is SRT, the API's delivery format. Any other extension is
// refused.
func subtitleConvertArgs(rawPath, fileName, link string) ([]string, error) {
	ext := strings.ToLower(filepath.Ext(fileName))
	if ext == "" {
		if u, err := url.Parse(link); err == nil {
			ext = strings.ToLower(path.Ext(u.Path))
		}
	}
	demuxer := "srt"
	if ext != "" {
		d, ok := subtitleDemuxers[ext]
		if !ok {
			return nil, fmt.Errorf("unsupported subtitle format %q", ext)
		}
		demuxer = d
	}
	return []string{"-hide_banner", "-loglevel", "error", "-f", demuxer, "-i", rawPath, "-f", "webvtt", "pipe:1"}, nil
}

func (h *Handler) subtitleCachePath(osFileID int64, lang string) string {
	return filepath.Join(h.tvSubtitlesCacheRoot(), fmt.Sprintf("%d.%s.vtt", osFileID, lang))
}

func subtitleGetURL(prefix string, osFileID int64, lang string) string {
	return fmt.Sprintf("%s/subtitles/get?file_id=%d&lang=%s", prefix, osFileID, url.QueryEscape(lang))
}

// normalizeLang lowercases and validates a language code, defaulting to "en".
func normalizeLang(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if !langPattern.MatchString(s) {
		return "en"
	}
	return s
}

// isOpenSubtitlesHost reports whether a URL's host is opensubtitles.com (or a
// subdomain of it) over https — the SSRF allowlist for download links.
func isOpenSubtitlesHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "opensubtitles.com" || strings.HasSuffix(host, ".opensubtitles.com")
}
