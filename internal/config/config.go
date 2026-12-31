package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Listen    string
	DataDir   string
	DBPath    string
	MediaRoot string

	TMDBAPIKey             string
	FanartTVAPIKey         string
	TheAudioDBAPIKey       string
	OpenSubtitlesAPIKey    string
	OpenSubtitlesUserAgent string
	OpenSubtitlesUsername  string
	OpenSubtitlesPassword  string
	LastfmAPIKey           string
	NPSAPIKey              string

	FFmpegConcurrentLimit int
	FFmpegAcquireTimeout  time.Duration
	HLSSegmentConcurrency int
	// HLSEncoder selects the segment video encoder: "software" (libx264,
	// default) or "vaapi" (opt-in hardware encode; capability-probed at
	// startup with a software fallback).
	HLSEncoder         string
	TVHLSCacheMaxBytes int64
	TVCacheMaxAge      time.Duration
	// TrickplayCacheMaxBytes bounds the seek-preview sprite cache. Unlike the
	// HLS cache, sprites are durable (content-keyed, regenerated only when the
	// file changes), so they get a size cap but no age TTL — eviction is LRU
	// via serve-time touches.
	TrickplayCacheMaxBytes int64
	// DownloadsDir is the user's browser Downloads folder, watched (only after
	// the user follows a download link from a Books tab) for files to add to
	// the library — internal/incoming. "" turns that off: the zero value, so a
	// Config built in a test never points at a real home directory.
	DownloadsDir string
	// AllowedHosts are extra Host names the web server answers to, on top of
	// the ones that can never be an attacker's DNS name (IP literals,
	// localhost, single-label and local-only names — see web.hostGuard).
	// From HESPERA_ALLOWED_HOSTS, comma-separated, lowercased, ports and a
	// trailing dot dropped; for a reverse proxy that passes a public name.
	AllowedHosts []string
}

func FromEnv() Config {
	// Loopback by default: Hespera has no authentication layer (a deliberate
	// single-machine posture), so exposing server mode to the LAN is an
	// explicit operator opt-in (HESPERA_LISTEN=:8080), never the default.
	// App mode overrides this with a random loopback port anyway; the Docker
	// image sets its own in-container bind (the published port is the opt-in
	// boundary there).
	listen := getenv("HESPERA_LISTEN", "127.0.0.1:8080")
	dataDir := getenv("HESPERA_DATA_DIR", defaultDataDir())
	dbPath := getenv("HESPERA_DB_PATH", filepath.Join(dataDir, "hespera.sqlite"))
	mediaRoot := getenv("HESPERA_MEDIA_ROOT", defaultMediaRoot())

	return Config{
		Listen:                 listen,
		DataDir:                dataDir,
		DBPath:                 dbPath,
		MediaRoot:              mediaRoot,
		TMDBAPIKey:             getenv("HESPERA_TMDB_API_KEY", ""),
		FanartTVAPIKey:         getenv("HESPERA_FANARTTV_API_KEY", ""),
		TheAudioDBAPIKey:       getenv("HESPERA_THEAUDIODB_API_KEY", ""),
		OpenSubtitlesAPIKey:    getenv("HESPERA_OPENSUBTITLES_API_KEY", ""),
		OpenSubtitlesUserAgent: getenv("HESPERA_OPENSUBTITLES_USER_AGENT", ""),
		OpenSubtitlesUsername:  getenv("HESPERA_OPENSUBTITLES_USERNAME", ""),
		OpenSubtitlesPassword:  getenv("HESPERA_OPENSUBTITLES_PASSWORD", ""),
		LastfmAPIKey:           getenv("HESPERA_LASTFM_API_KEY", ""),
		NPSAPIKey:              getenv("HESPERA_NPS_API_KEY", ""),
		FFmpegConcurrentLimit: parsePositiveIntDefault(
			os.Getenv("HESPERA_FFMPEG_CONCURRENCY"), 4,
		),
		FFmpegAcquireTimeout: parseDurationDefault(
			os.Getenv("HESPERA_FFMPEG_ACQUIRE_TIMEOUT"), 2*time.Second,
		),
		HLSSegmentConcurrency: parsePositiveIntDefault(
			os.Getenv("HESPERA_HLS_SEGMENT_CONCURRENCY"), 1,
		),
		HLSEncoder: getenv("HESPERA_HLS_ENCODER", "software"),
		TVHLSCacheMaxBytes: parsePositiveInt64Default(
			os.Getenv("HESPERA_TV_HLS_CACHE_MAX_BYTES"), 20<<30,
		),
		TVCacheMaxAge: parseDurationDefault(
			os.Getenv("HESPERA_TV_CACHE_MAX_AGE"), 72*time.Hour,
		),
		TrickplayCacheMaxBytes: parsePositiveInt64Default(
			os.Getenv("HESPERA_TRICKPLAY_CACHE_MAX_BYTES"), 10<<30,
		),
		DownloadsDir: downloadsDir(),
		AllowedHosts: ParseAllowedHosts(getenv("HESPERA_ALLOWED_HOSTS", "")),
	}
}

// downloadsDir is HESPERA_DOWNLOADS_DIR ("off" turns watching off), else the
// user's Downloads folder: XDG_DOWNLOAD_DIR from ~/.config/user-dirs.dirs when
// it is set there (it is localized — "Téléchargements" — on a non-English
// desktop), else ~/Downloads.
func downloadsDir() string {
	switch v := os.Getenv("HESPERA_DOWNLOADS_DIR"); v {
	case "off":
		return ""
	case "":
	default:
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if d := xdgDownloadDir(home); d != "" {
		return d
	}
	return filepath.Join(home, "Downloads")
}

func xdgDownloadDir(home string) string {
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	data, err := os.ReadFile(filepath.Join(cfg, "user-dirs.dirs"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "XDG_DOWNLOAD_DIR=")
		if !ok {
			continue
		}
		v = strings.Replace(strings.Trim(v, `"`), "$HOME", home, 1)
		if !filepath.IsAbs(v) || filepath.Clean(v) == filepath.Clean(home) {
			// XDG sets a disabled folder to $HOME itself: never watch all of it.
			return ""
		}
		return filepath.Clean(v)
	}
	return ""
}

func (c Config) Validate() error {
	// Empty tolerated (zero-value Configs in tests / embedders) — it reads as
	// software everywhere (SetEncoder treats anything but "vaapi" as software).
	if c.HLSEncoder != "" && c.HLSEncoder != "software" && c.HLSEncoder != "vaapi" {
		return fmt.Errorf("HESPERA_HLS_ENCODER must be software or vaapi, got %q", c.HLSEncoder)
	}
	if strings.TrimSpace(c.Listen) == "" {
		return errors.New("HESPERA_LISTEN is required")
	}
	if !filepath.IsAbs(c.DataDir) {
		return fmt.Errorf("HESPERA_DATA_DIR must be absolute: %q", c.DataDir)
	}
	if !filepath.IsAbs(c.DBPath) {
		return fmt.Errorf("HESPERA_DB_PATH must be absolute: %q", c.DBPath)
	}
	if !filepath.IsAbs(c.MediaRoot) {
		return fmt.Errorf("HESPERA_MEDIA_ROOT must be absolute: %q", c.MediaRoot)
	}
	if c.FFmpegConcurrentLimit < 0 {
		return errors.New("HESPERA_FFMPEG_CONCURRENCY must be >= 0")
	}
	if c.HLSSegmentConcurrency < 0 {
		return errors.New("HESPERA_HLS_SEGMENT_CONCURRENCY must be >= 0")
	}
	if c.FFmpegAcquireTimeout < 0 {
		return errors.New("HESPERA_FFMPEG_ACQUIRE_TIMEOUT must be >= 0")
	}
	if c.TVHLSCacheMaxBytes < 0 {
		return errors.New("HESPERA_TV_HLS_CACHE_MAX_BYTES must be >= 0")
	}
	if c.TVCacheMaxAge < 0 {
		return errors.New("HESPERA_TV_CACHE_MAX_AGE must be >= 0")
	}
	if c.TrickplayCacheMaxBytes < 0 {
		return errors.New("HESPERA_TRICKPLAY_CACHE_MAX_BYTES must be >= 0")
	}
	if c.DownloadsDir != "" && !filepath.IsAbs(c.DownloadsDir) {
		return fmt.Errorf("HESPERA_DOWNLOADS_DIR must be absolute (or \"off\"): %q", c.DownloadsDir)
	}
	return nil
}

func getenv(k, def string) string {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	return v
}

// defaultDataDir is a per-user, OS-appropriate, writable location for the SQLite
// DB, caches, and downloaded art — used when HESPERA_DATA_DIR is unset. The
// binary runs as the invoking user (no container, no root), so the old
// root-owned /var/lib/hespera default would be unwritable. Resolves to an
// absolute path on every platform (os.UserConfigDir → ~/.config, %AppData%,
// ~/Library/Application Support); the Docker image is unaffected because its
// compose sets HESPERA_DATA_DIR explicitly.
func defaultDataDir() string {
	if d, err := os.UserConfigDir(); err == nil && d != "" {
		return filepath.Join(d, "hespera")
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".hespera")
	}
	return filepath.Join(os.TempDir(), "hespera")
}

// defaultMediaRoot is the fallback media library root. There is no universal
// media location, so this just needs to be an absolute, valid path the server
// can boot with; the user points HESPERA_MEDIA_ROOT at their actual media. The
// home directory is absolute on every platform and a sane starting point.
func defaultMediaRoot() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return os.TempDir()
}

func parsePositiveIntDefault(v string, def int) int {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func parsePositiveInt64Default(v string, def int64) int64 {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return def
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func parseDurationDefault(v string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return def
	}
	return d
}

// ParseAllowedHosts splits a comma-separated host list into normalized names:
// trimmed, lowercased, port and brackets stripped, trailing dot dropped,
// blanks skipped.
func ParseAllowedHosts(v string) []string {
	var out []string
	for _, h := range strings.Split(v, ",") {
		if n := NormalizeHost(h); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// NormalizeHost reduces a Host header or a listen address to a bare,
// comparable name: port, IPv6 brackets, trailing dot and case
// removed. "" for an empty input.
func NormalizeHost(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(v); err == nil {
		v = host
	}
	v = strings.TrimPrefix(strings.TrimSuffix(v, "]"), "[")
	return strings.ToLower(strings.TrimSuffix(v, "."))
}
