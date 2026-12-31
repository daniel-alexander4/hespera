package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hespera/internal/audiobookscan"
	"hespera/internal/bookscan"
	"hespera/internal/config"
	"hespera/internal/integrity"
	"hespera/internal/jobs"
	"hespera/internal/match"
	"hespera/internal/moviescan"
	"hespera/internal/pathguard"
	"hespera/internal/photoscan"
	"hespera/internal/scan"
	"hespera/internal/tmdb"
	"hespera/internal/tvscan"
)

// settings renders the Settings page — an accordion of expandable subject
// cards (Libraries / Job Status / Integrations / Features / Subtitles / About)
// whose content lives inline. GET loads every subject's data; POST is the single dispatch
// for all the accordion forms — each branch redirects back with
// ?open=<subject> so the card just saved re-opens (deep links use the same
// param). Values still live in app_settings via saveAPIKey + the effective*
// getters; keys are never rendered back or logged.
func (h *Handler) settings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		libs, err := h.loadLibraryList(ctx)
		if err != nil {
			httpError(w, 500, "internal server error", "load libraries failed", "handler", "settings", "err", err)
			return
		}
		jobList, err := h.loadScanJobs(ctx, "", "", 0, 50)
		if err != nil {
			httpError(w, 500, "internal server error", "load jobs failed", "handler", "settings", "err", err)
			return
		}
		tmdbCfg, tmdbSrc, tmdbMask := h.keyStatus(ctx, "tmdb_api_key", h.cfg.TMDBAPIKey, h.effectiveTMDBKey(ctx))
		fanCfg, fanSrc, fanMask := h.keyStatus(ctx, "fanarttv_api_key", h.cfg.FanartTVAPIKey, h.effectiveFanartKey(ctx))
		adbCfg, adbSrc, adbMask := h.keyStatus(ctx, "audiodb_api_key", h.cfg.TheAudioDBAPIKey, h.effectiveAudioDBKey(ctx))
		lfmCfg, lfmSrc, lfmMask := h.keyStatus(ctx, "lastfm_api_key", h.cfg.LastfmAPIKey, h.effectiveLastfmKey(ctx))
		npsCfg, npsSrc, npsMask := h.keyStatus(ctx, "nps_api_key", h.cfg.NPSAPIKey, h.effectiveNPSKey(ctx))
		osCfg, osSrc, osMask := h.keyStatus(ctx, "opensubtitles_api_key", h.cfg.OpenSubtitlesAPIKey, h.effectiveOpenSubtitlesKey(ctx))
		// The mode picker follows the power button's render-gate rule: shown only
		// on the machine's own screen, so a LAN device is never offered a control
		// aimed at a display it isn't looking at. The availability probe is env +
		// LookPath only (no subprocess), and is skipped entirely when off.
		displayCtl := h.effectiveDisplayControlEnabled(ctx)
		showDisplay := displayCtl && isLoopbackRequest(r)
		displayReason := ""
		if showDisplay {
			if ok, reason := h.displayAvailable(); !ok {
				displayReason = reason
			}
		}
		h.render(w, "settings.html", map[string]any{
			"Breadcrumb":              []crumb{bcHome},
			"Title":                   "Settings",
			"TMDBConfigured":          tmdbCfg,
			"TMDBSource":              tmdbSrc,
			"TMDBMasked":              tmdbMask,
			"FanartConfigured":        fanCfg,
			"FanartSource":            fanSrc,
			"FanartMasked":            fanMask,
			"AudioDBConfigured":       adbCfg,
			"AudioDBSource":           adbSrc,
			"AudioDBMasked":           adbMask,
			"LastfmConfigured":        lfmCfg,
			"LastfmSource":            lfmSrc,
			"LastfmMasked":            lfmMask,
			"NPSConfigured":           npsCfg,
			"NPSSource":               npsSrc,
			"NPSMasked":               npsMask,
			"OpenSubtitlesConfigured": osCfg,
			"OpenSubtitlesSource":     osSrc,
			"OpenSubtitlesMasked":     osMask,
			"OpenSubtitlesUserAgent":  h.effectiveOpenSubtitlesUserAgent(ctx),
			"OSAccount":               h.effectiveOpenSubtitlesCreds(ctx).complete(),
			"OSUsername":              h.appSetting(ctx, "opensubtitles_username"),
			"OSEnvUsername":           h.cfg.OpenSubtitlesUsername,
			"OSSaved":                 r.URL.Query().Get("osaccount"),
			"OSDownloads":             queryCount(r, "downloads"),
			"IntegrityAutoRepair":     h.effectiveIntegrityAutoRepair(ctx),
			"WatchEnabled":            h.effectiveWatchEnabled(ctx),
			"JobResumeEnabled":        h.effectiveJobResumeEnabled(ctx),
			"LyricsEnabled":           h.effectiveLyricsEnabled(ctx),
			"OrganizeEnabled":         h.effectiveOrganizeEnabled(ctx),
			"UpdateCheckEnabled":      h.effectiveUpdateCheckEnabled(ctx),
			"PowerButtonEnabled":      h.effectivePowerButtonEnabled(ctx),
			"DisplayControlEnabled":   displayCtl,
			"ShowDisplayPicker":       showDisplay,
			"DisplayControlReason":    displayReason,
			"DisplayMode":             h.effectiveDisplayMode(ctx),
			"DefaultAudioLang":        h.effectiveDefaultAudioLang(ctx),
			"DefaultSubtitleLang":     h.effectiveDefaultSubtitleLang(ctx),
			"SubtitlesDefaultOn":      h.effectiveSubtitlesDefaultOn(ctx),
			"SubtitleSize":            h.effectiveSubtitleSize(ctx),
			"SubtitleBg":              h.effectiveSubtitleBg(ctx),
			"SubtitlePosition":        h.effectiveSubtitlePosition(ctx),
			"Libraries":               libs,
			"MediaRoot":               h.mediaRootStatus(ctx),
			"MediaRootInvalid":        r.URL.Query().Get("mediaroot") == "invalid",
			"Flagged":                 h.integrityStatusCounts(ctx, "flagged"),
			"Degraded":                h.integrityStatusCounts(ctx, "degraded"),
			"Jobs":                    jobList,
			"Open":                    r.URL.Query().Get("open"),
			"ScreenLocal":             isLoopbackRequest(r),
			"Saved":                   r.URL.Query().Get("saved"),
			"Valid":                   r.URL.Query().Get("valid"),
		})
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			httpError(w, 400, "bad request", "parse form failed", "handler", "settings", "err", err)
			return
		}
		// Each key has its own form, so exactly one field is present per submit;
		// a blank value for that field clears it. This avoids one form's empty
		// fields wiping the other keys.
		if _, ok := r.Form["tmdb_api_key"]; ok {
			key := strings.TrimSpace(r.FormValue("tmdb_api_key"))
			if err := h.saveAPIKey(ctx, "tmdb_api_key", key); err != nil {
				httpError(w, 500, "internal server error", "save api key failed", "handler", "settings", "err", err)
				return
			}
			if key == "" {
				http.Redirect(w, r, "/settings?open=integrations&saved=cleared", http.StatusSeeOther)
				return
			}
			valid := "unknown"
			if h.tmdbValidate != nil {
				if ok, verr := h.tmdbValidate(ctx, key); verr == nil {
					if ok {
						valid = "1"
					} else {
						valid = "0"
					}
				}
			}
			http.Redirect(w, r, "/settings?open=integrations&saved=1&valid="+valid, http.StatusSeeOther)
			return
		}
		for _, field := range []string{"fanarttv_api_key", "audiodb_api_key", "lastfm_api_key", "nps_api_key"} {
			if _, ok := r.Form[field]; ok {
				if err := h.saveAPIKey(ctx, field, strings.TrimSpace(r.FormValue(field))); err != nil {
					httpError(w, 500, "internal server error", "save api key failed", "handler", "settings", "err", err)
					return
				}
				http.Redirect(w, r, "/settings?open=integrations&saved=1", http.StatusSeeOther)
				return
			}
		}
		// OpenSubtitles key + User-Agent share one form, so save both together.
		// The UA (not a secret) always takes its submitted value (blank → default);
		// the key is saved only when non-blank, so editing the UA never wipes a
		// stored key (no way to distinguish "blank to clear" from "blank to keep"
		// in a combined form — keep wins as the safe choice).
		if _, ok := r.Form["opensubtitles_api_key"]; ok {
			if err := h.saveAPIKey(ctx, "opensubtitles_user_agent", strings.TrimSpace(r.FormValue("opensubtitles_user_agent"))); err != nil {
				httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
				return
			}
			if key := strings.TrimSpace(r.FormValue("opensubtitles_api_key")); key != "" {
				if err := h.saveAPIKey(ctx, "opensubtitles_api_key", key); err != nil {
					httpError(w, 500, "internal server error", "save api key failed", "handler", "settings", "err", err)
					return
				}
			}
			http.Redirect(w, r, "/settings?open=integrations&saved=1", http.StatusSeeOther)
			return
		}
		if _, ok := r.Form["opensubtitles_username"]; ok {
			outcome, downloads, err := h.saveOpenSubtitlesAccount(ctx,
				strings.TrimSpace(r.FormValue("opensubtitles_username")), strings.TrimSpace(r.FormValue("opensubtitles_password")))
			if err != nil {
				httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("/settings?open=integrations&osaccount=%s&downloads=%d", outcome, downloads), http.StatusSeeOther)
			return
		}
		for _, tg := range featureToggles {
			if _, ok := r.Form[tg.sentinel]; !ok {
				continue
			}
			spec, found := lookupSetting(tg.key)
			if !found {
				httpError(w, 500, "internal server error", "toggle missing from registry", "handler", "settings", "key", tg.key)
				return
			}
			val := spec.OffStored
			if r.FormValue(tg.key) == "1" {
				val = spec.OnStored
			}
			if err := h.saveAPIKey(ctx, tg.key, val); err != nil {
				httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
				return
			}
			http.Redirect(w, r, "/settings?open=features&saved=1", http.StatusSeeOther)
			return
		}
		if _, ok := r.Form["playback_present"]; ok {
			// One form saves everything together: two language preferences
			// (sanitized; blank or invalid clears → no preference), the
			// appearance enums (stored as submitted; effective* validates at
			// read time via enumOr, so garbage degrades to the default), and
			// the default-OFF subtitles-on opt-in.
			for _, f := range []string{"default_audio_lang", "default_subtitle_lang"} {
				if err := h.saveAPIKey(ctx, f, sanitizeLangSetting(r.FormValue(f))); err != nil {
					httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
					return
				}
			}
			for _, f := range []string{"subtitle_size", "subtitle_bg", "subtitle_position"} {
				if err := h.saveAPIKey(ctx, f, strings.TrimSpace(r.FormValue(f))); err != nil {
					httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
					return
				}
			}
			val := ""
			if r.FormValue("subtitles_default_on") == "1" {
				val = "1"
			}
			if err := h.saveAPIKey(ctx, "subtitles_default_on", val); err != nil {
				httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
				return
			}
			http.Redirect(w, r, "/settings?open=subtitles&saved=1", http.StatusSeeOther)
			return
		}
		if _, ok := r.Form["noise_remote_url"]; ok {
			// Stored as submitted; effectiveNoiseRemoteURL whitelists the scheme
			// at READ time, so a value written another way (hescli config set) is
			// held to exactly the same rule as one typed here.
			if err := h.saveAPIKey(ctx, "noise_remote_url", strings.TrimSpace(r.FormValue("noise_remote_url"))); err != nil {
				httpError(w, 500, "internal server error", "save setting failed", "handler", "settings", "err", err)
				return
			}
			http.Redirect(w, r, "/settings?open=features&saved=1", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// settingsAbout is the old standalone page URL — now the About card (the
// single home of all third-party attributions, incl. the TMDB API notice
// required by TMDB's terms, permitted on an About/Credits page).
func (h *Handler) settingsAbout(w http.ResponseWriter, r *http.Request) {
	redirectToSettingsCard(w, r, "about")
}

// effectiveTMDBKey returns the runtime-configured TMDB API key, resolving three
// tiers in order: the settings-UI value (app_settings) → the env-provided key
// (config) → the bundled release key (config.EmbeddedTMDBKey, link-injected;
// empty in from-source builds). This is the single source of truth for the key
// across handlers — reading the DB per call lets a UI change take effect without
// a restart, and avoids the previously-duplicated h.cfg.TMDBAPIKey reads
// drifting. The bundled tier makes a fresh release match TV/Movies out of the
// box; a user/env key still overrides it.
func (h *Handler) effectiveTMDBKey(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='tmdb_api_key'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	if h.cfg.TMDBAPIKey != "" {
		return h.cfg.TMDBAPIKey
	}
	return config.EmbeddedTMDBKey
}

// effectiveFanartKey resolves the fanart.tv key: app_settings (UI) → env →
// bundled project key (config.EmbeddedFanartKey). fanart's model is exactly
// this — the project key is embedded and shared by all installs, while the
// per-user fanarttv_api_key setting is the optional personal-key upgrade that
// wins when set. effectiveAudioDBKey stays two-tier (UI → env, empty disables):
// TheAudioDB is not bundled (see config/embedded.go).
func (h *Handler) effectiveFanartKey(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='fanarttv_api_key'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	if h.cfg.FanartTVAPIKey != "" {
		return h.cfg.FanartTVAPIKey
	}
	return config.EmbeddedFanartKey
}

// effectiveNPSKey resolves the optional api.data.gov key Free Resources →
// Webcams asks the National Park Service with: the UI value, else the env
// default. Empty means webcams.DemoKey, the shared key, which one busy address
// exhausts (measured 2026-12-09: HTTP 429, a limit of 10).
func (h *Handler) effectiveNPSKey(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='nps_api_key'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return h.cfg.NPSAPIKey
}

func (h *Handler) effectiveAudioDBKey(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='audiodb_api_key'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return h.cfg.TheAudioDBAPIKey
}

// effectiveLastfmKey resolves the optional Last.fm API key the same way: the
// app_settings (UI) value wins, else the env default. Empty disables the Last.fm
// popularity blend (ListenBrainz alone fills Most Popular).
func (h *Handler) effectiveLastfmKey(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='lastfm_api_key'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return h.cfg.LastfmAPIKey
}

// effectiveOpenSubtitlesKey resolves the OpenSubtitles consumer key: app_settings
// (UI) → env → bundled release key (config.EmbeddedOpenSubtitlesKey). Embedding
// one consumer key is the mandated model — their terms ban users who register
// their own key, and the key carries no download quota (that rides the end
// user's account), so the bundled tier is what lets subtitle search work out of
// the box without every user registering.
func (h *Handler) effectiveOpenSubtitlesKey(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='opensubtitles_api_key'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	if h.cfg.OpenSubtitlesAPIKey != "" {
		return h.cfg.OpenSubtitlesAPIKey
	}
	return config.EmbeddedOpenSubtitlesKey
}

// effectiveOpenSubtitlesUserAgent resolves the OpenSubtitles consumer User-Agent:
// the app_settings (UI) value wins, then the env default, else a built-in
// fallback. The UA must be formatted "AppName vX.Y" — a malformed UA is 403'd.
// Registering the name with OpenSubtitles is a courtesy (so they can attribute
// traffic), not a gate, and the bundled consumer key is registered under the
// default "Hespera v1.0"; it's user-configurable for custom deployments.
func (h *Handler) effectiveOpenSubtitlesUserAgent(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='opensubtitles_user_agent'").Scan(&v)
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	if ua := strings.TrimSpace(h.cfg.OpenSubtitlesUserAgent); ua != "" {
		return ua
	}
	return "Hespera v1.0"
}

// effectiveIntegrityAutoRepair reports whether Hespera may auto-repair
// container-corrupt media in place (remux → verify → atomic replace). Default
// ON — corruption detection always runs, but this is the kill-switch for the one
// operation that writes back into MEDIA_ROOT. Stored explicitly as '0' to persist
// an off; absent (or anything else) reads as on.
func (h *Handler) effectiveIntegrityAutoRepair(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='integrity_autorepair'").Scan(&v)
	return strings.TrimSpace(v) != "0"
}

// effectiveWatchEnabled reports whether the library filesystem watcher may
// auto-trigger scans on file changes. Default ON — the watcher is the
// zero-click ingest path; '0' turns it off without a restart (internal/watch
// re-reads it at each debounce fire). The integrity_autorepair pattern.
func (h *Handler) effectiveWatchEnabled(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='watch_enabled'").Scan(&v)
	return strings.TrimSpace(v) != "0"
}

// effectiveJobResumeEnabled reports whether interrupted jobs auto-resume at
// startup (resumeInterruptedJobs re-kicks the affected libraries' scan
// chains). Default ON — a restart mid-chain should finish its work without a
// manual re-kick; '0' turns it off. The watch_enabled pattern; read once at
// boot since it gates a one-shot action.
func (h *Handler) effectiveJobResumeEnabled(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='job_resume_enabled'").Scan(&v)
	return strings.TrimSpace(v) != "0"
}

// effectiveLyricsEnabled reports whether synced-lyrics fetching + the
// now-playing lyrics card are on. Default OFF (opt-in) — stored as '1' when
// enabled, absent = off. The single source of truth for both the client (skips
// the LRCLIB fetch when off) and the /music/lyrics/fetch endpoint.
// effectiveNoiseRemoteURL returns the address of a hesplay noise remote, or ""
// when none is configured (the home card then doesn't render).
//
// This value becomes an href, so it is whitelisted to http/https at READ time —
// the sanitizeLangSetting idiom. Without that a `javascript:` URL stored by any
// unauthenticated LAN device (hescli config set, or the settings form) would be
// stored XSS on the home page of everyone in the household.
//
// Hespera only ever LINKS here; it never fetches this URL server-side. That is
// deliberate and is why a user-supplied address is acceptable at all: a server
// that POSTs to an operator-typed LAN address is the SSRF shape this codebase
// refuses everywhere else (album art is upload-only, the artist image picker
// requires membership of a server-fetched candidate set, OpenSubtitles is
// host-pinned). The browser navigates; the server stays out of it.
func (h *Handler) effectiveNoiseRemoteURL(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='noise_remote_url'").Scan(&v)
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

func (h *Handler) effectiveLyricsEnabled(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='lyrics_enabled'").Scan(&v)
	return strings.TrimSpace(v) == "1"
}

// effectiveDefaultAudioLang returns the user's preferred audio language for
// playback (a lowercase ISO-ish code, "" = no preference). Normalized at read
// time so a value stored unvalidated (hescli config set) degrades to "no
// preference" instead of breaking track resolution.
func (h *Handler) effectiveDefaultAudioLang(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='default_audio_lang'").Scan(&v)
	return sanitizeLangSetting(v)
}

// effectiveDefaultSubtitleLang returns the preferred subtitle language for the
// subtitles-on default ("" = any text track). Read-time normalized, like
// effectiveDefaultAudioLang.
func (h *Handler) effectiveDefaultSubtitleLang(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='default_subtitle_lang'").Scan(&v)
	return sanitizeLangSetting(v)
}

// effectiveSubtitlesDefaultOn reports whether subtitles auto-enable on playback
// when the user hasn't picked a track. Default OFF (opt-in) — stored as '1'
// when enabled, absent = off. The lyrics_enabled pattern.
func (h *Handler) effectiveSubtitlesDefaultOn(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='subtitles_default_on'").Scan(&v)
	return strings.TrimSpace(v) == "1"
}

// effectivePowerButtonEnabled reports whether the home screen offers a power
// button that halts the machine. Default OFF (opt-in) — stored as '1' when
// enabled, absent = off. The lyrics_enabled pattern, and default-off is
// load-bearing rather than merely cautious: the same binary runs a household
// server and a desktop app window, where halting the host on a stray click
// would be destructive. It is meant for an appliance install (a TV box), and
// even then only answers on loopback.
func (h *Handler) effectivePowerButtonEnabled(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='power_button_enabled'").Scan(&v)
	return strings.TrimSpace(v) == "1"
}

// effectiveUpdateCheckEnabled reports whether the once-per-session automatic
// update check (the topbar version pill's startup fetch) is on. Default OFF
// (opt-in — no phone-home until the user asks for it): stored as '1' when
// enabled, absent = off. The pill's click always checks regardless; this gates
// only the automatic path.
func (h *Handler) effectiveUpdateCheckEnabled(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='update_check_enabled'").Scan(&v)
	return strings.TrimSpace(v) == "1"
}

// effectiveDisplayControlEnabled reports whether the settings page offers the
// runtime display-mode picker. Default OFF (opt-in) — the power_button_enabled
// pattern, and off for the same reason: on a desktop install the window sits on
// a screen the desktop already manages, and only an appliance box wants an app
// changing its video mode.
func (h *Handler) effectiveDisplayControlEnabled(ctx context.Context) bool {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='display_control_enabled'").Scan(&v)
	return strings.TrimSpace(v) == "1"
}

// effectiveDisplayMode is the confirmed display mode to re-apply at boot, in
// display.FormatSetting's form ("HDMI-1 1920x1080 60.00"). Empty means none.
// Written only by displayModeKeep — a stored value is always one someone
// confirmed they could see. hescli can set it unvalidated, so every reader
// parses defensively.
func (h *Handler) effectiveDisplayMode(ctx context.Context) string {
	var v string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key='display_mode'").Scan(&v)
	return strings.TrimSpace(v)
}

// maskKey renders an API key for display without exposing it: the last 4
// characters behind a dot mask, or just the mask for very short values.
func maskKey(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) <= 4 {
		return "••••"
	}
	return "••••" + k[len(k)-4:]
}

// queryCount reads a non-negative count from the query, 0 when there is none.
func queryCount(r *http.Request, name string) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// keyStatus reports an API key's display state: whether an effective value
// exists, its source (custom DB value / env / bundled release key / none), and
// a masked rendering. "bundled" is inferred — an effective value with no DB or
// env value in force can only be the link-injected release key.
func (h *Handler) keyStatus(ctx context.Context, dbKey, envVal, effective string) (configured bool, source, masked string) {
	var dbVal string
	_ = h.db.QueryRowContext(ctx, "SELECT value FROM app_settings WHERE key=?", dbKey).Scan(&dbVal)
	source = "none"
	switch {
	case strings.TrimSpace(dbVal) != "":
		source = "custom"
	case strings.TrimSpace(envVal) != "":
		source = "env"
	case effective != "":
		source = "bundled"
	}
	return effective != "", source, maskKey(effective)
}

// saveAPIKey upserts a non-empty value or clears the row (revert to env) on empty.
func (h *Handler) saveAPIKey(ctx context.Context, dbKey, value string) error {
	if dbKey == "nps_api_key" {
		// A different key has its own limit: ask the Park Service again.
		defer h.clearWebcamBusy("nps")
	}
	if dbKey == organizeEnabledKey && value == "1" && h.appSetting(ctx, dbKey) != "1" {
		// Switching tidy names on: only files added from now on are renamed.
		if err := h.organizeBaseline(ctx); err != nil {
			return err
		}
	}
	if value == "" {
		_, err := h.db.ExecContext(ctx, "DELETE FROM app_settings WHERE key=?", dbKey)
		return err
	}
	_, err := h.db.ExecContext(ctx,
		"INSERT INTO app_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		dbKey, value)
	return err
}

// featureToggles maps each Features-card form (its *_present sentinel) to its
// app_settings key. The stored on/off values come from the managedSettings
// registry (lookupSetting), so the web form and hescli can never disagree on
// what "on" is stored as (default-ON toggles clear the row for on and store
// '0' for off; default-OFF ones store '1' for on and clear for off).
var featureToggles = []struct{ sentinel, key string }{
	{"integrity_present", "integrity_autorepair"},
	{"watch_present", "watch_enabled"},
	{"job_resume_present", "job_resume_enabled"},
	{"lyrics_present", "lyrics_enabled"},
	{"organize_present", "organize_enabled"},
	{"update_present", "update_check_enabled"},
	{"power_button_present", "power_button_enabled"},
	{"display_control_present", "display_control_enabled"},
}

// settingsJobs is the old standalone page URL — now the Job Status card.
func (h *Handler) settingsJobs(w http.ResponseWriter, r *http.Request) {
	redirectToSettingsCard(w, r, "jobs")
}

func (h *Handler) settingsJobsJSON(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	status := strings.TrimSpace(r.URL.Query().Get("status"))
	jobType := strings.TrimSpace(r.URL.Query().Get("job_type"))
	jobIDStr := strings.TrimSpace(r.URL.Query().Get("job_id"))
	var jobID int64
	if jobIDStr != "" {
		v, err := strconv.ParseInt(jobIDStr, 10, 64)
		if err == nil && v > 0 {
			jobID = v
		}
	}
	limit := 50
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
		limit = v
	}

	jobList, err := h.loadScanJobs(r.Context(), status, jobType, jobID, limit)
	if err != nil {
		jsonErr(w, 500, "internal server error", "load jobs failed", "handler", "settingsJobsJSON", "err", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"data": jobList,
	})
}

// settingsJobsFragment renders just the jobs table (the `jobs-container`
// template block) as an HTML fragment. The jobs page polls it and swaps it into
// `#jobs-container` for a live view — so the row markup lives in exactly one
// place (the template), shared by the initial server render and the live update.
func (h *Handler) settingsJobsFragment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	jobList, err := h.loadScanJobs(r.Context(), "", "", 0, 50)
	if err != nil {
		httpError(w, 500, "internal server error", "load jobs failed", "handler", "settingsJobsFragment", "err", err)
		return
	}
	t, ok := h.tpls["settings.html"]
	if !ok {
		httpError(w, 500, "internal server error", "jobs template missing", "handler", "settingsJobsFragment")
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "jobs-container", map[string]any{"Jobs": jobList}); err != nil {
		httpError(w, 500, "internal server error", "render fragment failed", "handler", "settingsJobsFragment", "err", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) settingsJobsCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		jsonErr(w, 400, "bad request", "parse form failed", "handler", "settingsJobsCancel", "err", err)
		return
	}
	jobID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("job_id")), 10, 64)
	if err != nil || jobID <= 0 {
		jsonError(w, "invalid job_id", http.StatusBadRequest)
		return
	}
	if err := h.jobs.RequestCancel(jobID); err != nil {
		if errors.Is(err, jobs.ErrJobNotFound) {
			jsonError(w, "job not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, jobs.ErrJobNotCancel) {
			jsonError(w, "job is not cancelable", http.StatusBadRequest)
			return
		}
		jsonErr(w, 500, "internal server error", "cancel job failed", "handler", "settingsJobsCancel", "err", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": "cancel requested"})
}

type scanJobRow struct {
	ID              int64  `json:"id"`
	LibraryID       int64  `json:"library_id"`
	JobType         string `json:"job_type"`
	Status          string `json:"status"`
	ProgressCurrent int64  `json:"progress_current"`
	ProgressTotal   int64  `json:"progress_total"`
	DurationMS      int64  `json:"duration_ms"`
	CancelRequested bool   `json:"cancel_requested"`
	CreatedAt       string `json:"created_at"`
	StartedAt       string `json:"started_at"`
	EndedAt         string `json:"ended_at"`
	Error           string `json:"error"`
}

func (h *Handler) loadScanJobs(ctx context.Context, status, jobType string, jobID int64, limit int) ([]scanJobRow, error) {
	query := `SELECT id, library_id, job_type, status, progress_current, progress_total, duration_ms, cancel_requested, created_at, started_at, ended_at, error FROM scan_jobs`
	var conditions []string
	var args []any

	if status != "" {
		conditions = append(conditions, "status=?")
		args = append(args, status)
	}
	if jobType != "" {
		conditions = append(conditions, "job_type=?")
		args = append(args, jobType)
	}
	if jobID > 0 {
		conditions = append(conditions, "id=?")
		args = append(args, jobID)
	}
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := h.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]scanJobRow, 0, limit)
	for rows.Next() {
		var j scanJobRow
		var cancelReq int
		if err := rows.Scan(&j.ID, &j.LibraryID, &j.JobType, &j.Status, &j.ProgressCurrent, &j.ProgressTotal, &j.DurationMS, &cancelReq, &j.CreatedAt, &j.StartedAt, &j.EndedAt, &j.Error); err != nil {
			return nil, err
		}
		j.CancelRequested = cancelReq != 0
		out = append(out, j)
	}
	return out, rows.Err()
}

// Library management handlers

type libraryRow struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	RootPath string `json:"root_path"`
}

// badRequestError marks a client-side (400) validation failure so callers can
// map it to the right status/response shape (HTML 400 for the web form, JSON 400
// for the CLI) without string-matching.
type badRequestError string

func (e badRequestError) Error() string { return string(e) }

// errOutsideMediaRoot: the folder isn't inside the media folder. hescli prints
// it as it is; the web form explains it in place.
const errOutsideMediaRoot = badRequestError("root_path must be under the media folder (change it with `hescli config set media_root <folder>`, then restart Hespera)")

// createLibrary validates and inserts a library row, returning the new id. It is
// the single source of truth for library-creation rules (required fields, valid
// type, and the pathguard containment check that root_path sits under MediaRoot),
// shared by the web form (librariesNew) and the CLI (mgmtLibraryAdd). A
// validation failure is returned as badRequestError; a DB failure as a plain
// wrapped error.
func (h *Handler) createLibrary(ctx context.Context, name, libType, root string) (int64, error) {
	name = strings.TrimSpace(name)
	libType = strings.TrimSpace(libType)
	root = strings.TrimSpace(root)
	if name == "" || libType == "" || root == "" {
		return 0, badRequestError("name, type, root_path are required")
	}
	if !validLibraryType(libType) {
		return 0, badRequestError("invalid type")
	}
	// pathguard.WithinRoot Cleans both sides, so an absolute path that only
	// lexically starts with the media root ("<root>/../etc") can't escape.
	if !pathguard.WithinRoot(root, h.cfg.MediaRoot) {
		return 0, errOutsideMediaRoot
	}
	res, err := h.db.ExecContext(ctx,
		"INSERT INTO libraries (name, type, root_path) VALUES (?, ?, ?)", name, libType, root)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// redirectToSettingsCard 303s an old standalone-page URL to its accordion card
// on /settings, preserving query params (?saved=mediaroot etc. must survive the
// hop — the settings page renders them). The old URLs stay live because many
// templates and post-action redirects point at them.
func redirectToSettingsCard(w http.ResponseWriter, r *http.Request, card string) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	q.Set("open", card)
	http.Redirect(w, r, "/settings?"+q.Encode(), http.StatusSeeOther)
}

// libraries is the old standalone page URL — now the Libraries accordion card.
func (h *Handler) libraries(w http.ResponseWriter, r *http.Request) {
	redirectToSettingsCard(w, r, "libraries")
}

// librariesMediaRoot persists the media folder (the pathguard containment root)
// from the libraries page, so it's configurable without an env var. It's an
// app_settings override applied at the next launch (see resolveEffectiveConfig);
// a blank submission reverts to the env/default. Validated absolute + existing.
func (h *Handler) librariesMediaRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, 400, "bad request", "parse form failed", "handler", "librariesMediaRoot", "err", err)
		return
	}
	root := strings.TrimSpace(r.FormValue("media_root"))
	if root != "" {
		if err := validateMediaFolder(root); err != nil {
			http.Redirect(w, r, "/libraries?mediaroot=invalid", http.StatusSeeOther)
			return
		}
	}
	if err := h.saveAPIKey(r.Context(), "media_root", root); err != nil {
		httpError(w, 500, "internal server error", "save media root failed", "handler", "librariesMediaRoot", "err", err)
		return
	}
	http.Redirect(w, r, "/libraries?saved=mediaroot", http.StatusSeeOther)
}

func (h *Handler) librariesNew(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.renderLibraryForm(w, r, http.StatusOK, nil)
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			httpError(w, 400, "bad request", "parse form failed", "handler", "librariesNew", "err", err)
			return
		}
		_, err := h.createLibrary(r.Context(), r.FormValue("name"), r.FormValue("type"), r.FormValue("root_path"))
		if err != nil {
			var bre badRequestError
			if errors.As(err, &bre) {
				// The form again, with what was typed and what is wrong.
				h.renderLibraryForm(w, r, http.StatusBadRequest, err)
				return
			}
			httpError(w, 500, "internal server error", "db insert failed", "handler", "librariesNew", "err", err)
			return
		}
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// renderLibraryForm is the Add Library page; refused is why createLibrary
// turned the posted form down.
func (h *Handler) renderLibraryForm(w http.ResponseWriter, r *http.Request, status int, refused error) {
	root := h.mediaRootStatus(r.Context())
	typed := strings.TrimSpace(r.FormValue("root_path"))
	h.renderStatus(w, status, "libraries_new.html", map[string]any{
		"Breadcrumb": []crumb{bcHome, bcSettings, {Label: "Libraries", Href: "/settings?open=libraries"}},
		"Title":      "New Library",
		"MediaRoot":  root,
		"Name":       strings.TrimSpace(r.FormValue("name")),
		"Type":       strings.TrimSpace(r.FormValue("type")),
		"RootPath":   typed,
		"Outside":    errors.Is(refused, errOutsideMediaRoot),
		// The folder is inside the one saved for the next start.
		"NeedsRestart": root.Next != "" && pathguard.WithinRoot(typed, root.Next),
		"Refused":      refused != nil,
	})
}

// errUnsupportedLibraryType marks a scan request against a library type with
// no scanner (a guard against an unexpected type; every valid type scans today).
var errUnsupportedLibraryType = errors.New("scanning not supported for this library type")

// resumeInterruptedJobs re-kicks the scan chain of every library whose jobs the
// startup reconcile marked "interrupted by restart" (a shutdown/crash mid-chain
// — e.g. a box that powers off nightly with a trickplay sweep half done). Every
// chain phase is incremental/missing-only, so the re-kick fast-forwards to the
// interrupted work losslessly — this is the automated form of the manual
// morning `hescli scan` re-kick. Gated by the job_resume_enabled Features
// toggle (default ON). One-off non-chain jobs (integrity_deep, tv_intro_detect)
// can't be resumed this way — their executors don't survive a restart — so they
// stay canceled and re-run on the next manual trigger. Called once from web.New.
func (h *Handler) resumeInterruptedJobs(ctx context.Context) {
	libs := h.jobs.InterruptedLibraries()
	if len(libs) == 0 || !h.effectiveJobResumeEnabled(ctx) {
		return
	}
	for _, id := range libs {
		var root string
		if err := h.db.QueryRowContext(ctx, "SELECT root_path FROM libraries WHERE id=?", id).Scan(&root); err != nil {
			slog.Warn("job resume: library gone, skipping", "library_id", id, "err", err)
			continue
		}
		// Root sanity: a library root that is missing or EMPTY this early in
		// boot is far more likely a not-yet-mounted mount point than a truly
		// emptied library — and a scan over an empty root would prune every
		// row (losing playback state). Skip with a warning; the Scan button /
		// watcher covers it once the mount is up.
		if entries, err := os.ReadDir(filepath.Clean(root)); err != nil || len(entries) == 0 {
			slog.Warn("job resume: library root missing or empty, skipping",
				"library_id", id, "root", root, "err", err)
			continue
		}
		if _, err := h.EnqueueLibraryScan(ctx, id, "resume"); err != nil {
			slog.Warn("job resume: enqueue failed", "library_id", id, "err", err)
			continue
		}
		slog.Info("job resume: re-kicked scan chain for interrupted library", "library_id", id)
	}
}

// EnqueueLibraryScan enqueues the full scan chain for a library — scan →
// match → integrity_check → probe/loudness, per type. The one owner of the
// chain: the Scan button (librariesScan), the management socket, and the
// filesystem watcher all route through it. Returns sql.ErrNoRows for an
// unknown library and errUnsupportedLibraryType for a type with no scanner.
func (h *Handler) EnqueueLibraryScan(ctx context.Context, id int64, createdBy string) (int64, error) {
	var libType string
	if err := h.db.QueryRowContext(ctx, "SELECT type FROM libraries WHERE id=?", id).Scan(&libType); err != nil {
		return 0, err
	}

	var jobID int64
	var err error
	switch libType {
	case "music":
		scanner := scan.New(h.cfg, h.db)
		scanner.ShouldYield = h.jobs.HasQueuedInteractive
		jobID, err = h.jobs.Enqueue("music_scan", id, createdBy, func(ctx context.Context, jID, libID int64) error {
			if err := scanner.ScanMusic(ctx, jID, libID); err != nil {
				return err
			}
			// Chain a music_match job after scan completes.
			matcher := match.New(h.db, h.cfg.DataDir, h.effectiveFanartKey(ctx), h.effectiveAudioDBKey(ctx), h.effectiveLastfmKey(ctx))
			_, _ = h.jobs.EnqueueUnique("music_match", libID, "system", func(ctx context.Context, mJID, mLibID int64) error {
				// Automatic chain run → NOT forced: the re-check TTLs keep a
				// no-change rerun near-free (new candidates still process).
				return matcher.RunMusicMatch(ctx, mJID, mLibID, false)
			})
			// Tidy the names of the files this scan added, once matched.
			h.enqueueOrganizeNew(ctx, libID)
			// Chain the cheap container/audio integrity check (auto-repairs new/changed files).
			repair := h.effectiveIntegrityAutoRepair(ctx)
			_, _ = h.jobs.EnqueueUnique("integrity_check", libID, "system", func(ctx context.Context, iJID, iLibID int64) error {
				return integrity.CheckLibrary(ctx, h.db, h.cfg.MediaRoot, "music_tracks", iJID, iLibID, repair)
			})
			// Chain the loudness analysis for volume leveling (new/changed tracks
			// only — loudness_lufs=0). Runs last: a container repair rewrites the
			// file, and its scanner-reset loudness re-measures here. Yielding: a
			// first-pass sweep over a whole library takes hours and must step
			// aside for queued interactive work, like the thumb/trickplay sweeps.
			_, _ = h.jobs.EnqueueUnique("music_loudness", libID, "system", func(ctx context.Context, lJID, lLibID int64) error {
				return scanner.AnalyzeLoudness(ctx, lJID, lLibID)
			})
			return nil
		})
	case "tv":
		tvScanner := tvscan.New(h.cfg, h.db)
		tvScanner.ShouldYield = h.jobs.HasQueuedInteractive
		jobID, err = h.jobs.Enqueue("tv_scan", id, createdBy, func(ctx context.Context, jID, libID int64) error {
			if err := tvScanner.ScanTV(ctx, jID, libID); err != nil {
				return err
			}
			// Chain a tv_match job after scan completes if TMDB key is configured.
			if tmdbKey := h.effectiveTMDBKey(ctx); tmdbKey != "" {
				tvMatcher := tmdb.NewMatcher(h.db, tmdbKey, h.cfg.DataDir)
				_, _ = h.jobs.EnqueueUnique("tv_match", libID, "system", func(ctx context.Context, mJID, mLibID int64) error {
					return tvMatcher.RunTVMatch(ctx, mJID, mLibID)
				})
			}
			h.enqueueOrganizeNew(ctx, libID)
			// Chain the cheap container integrity check (auto-repairs new/changed files).
			repair := h.effectiveIntegrityAutoRepair(ctx)
			_, _ = h.jobs.EnqueueUnique("integrity_check", libID, "system", func(ctx context.Context, iJID, iLibID int64) error {
				return integrity.CheckLibrary(ctx, h.db, h.cfg.MediaRoot, "tv_series_files", iJID, iLibID, repair)
			})
			// Chain a reprobe of files whose scan-time probe failed (empty
			// stream_info_json — often a transient ffmpeg-semaphore timeout), so
			// the seekable HLS path always has the duration it needs. Runs last:
			// an integrity repair can make a previously unprobeable file probe
			// clean. Near-free no-op when nothing is missing.
			_, _ = h.jobs.EnqueueUnique("tv_probe", libID, "system", func(ctx context.Context, pJID, pLibID int64) error {
				return tvScanner.ReprobeMissing(ctx, pJID, pLibID)
			})
			// Chain episode-thumbnail generation (one frame grab per new/changed
			// file; after tv_probe so the stored duration can place the grab,
			// before the much heavier trickplay pass).
			_, _ = h.jobs.EnqueueUnique("tv_thumb", libID, "system", func(ctx context.Context, tJID, tLibID int64) error {
				return tvScanner.GenerateThumbsMissing(ctx, tJID, tLibID)
			})
			// Chain trickplay sprite generation for new/changed files (measured
			// ~15s per full movie, content-keyed so unchanged files are free).
			_, _ = h.jobs.EnqueueUnique("tv_trickplay", libID, "system", func(ctx context.Context, tJID, tLibID int64) error {
				return h.generateTrickplayMissing(ctx, "tv_series_files", tJID, tLibID)
			})
			return nil
		})
	case "movies":
		movieScanner := moviescan.New(h.cfg, h.db)
		jobID, err = h.jobs.Enqueue("movie_scan", id, createdBy, func(ctx context.Context, jID, libID int64) error {
			if err := movieScanner.ScanMovies(ctx, jID, libID); err != nil {
				return err
			}
			// Chain a movie_match job after scan completes if a TMDB key is configured.
			if tmdbKey := h.effectiveTMDBKey(ctx); tmdbKey != "" {
				movieMatcher := tmdb.NewMovieMatcher(h.db, tmdbKey, h.cfg.DataDir)
				_, _ = h.jobs.EnqueueUnique("movie_match", libID, "system", func(ctx context.Context, mJID, mLibID int64) error {
					return movieMatcher.RunMovieMatch(ctx, mJID, mLibID)
				})
			}
			h.enqueueOrganizeNew(ctx, libID)
			// Chain the cheap container integrity check (auto-repairs new/changed files).
			repair := h.effectiveIntegrityAutoRepair(ctx)
			_, _ = h.jobs.EnqueueUnique("integrity_check", libID, "system", func(ctx context.Context, iJID, iLibID int64) error {
				return integrity.CheckLibrary(ctx, h.db, h.cfg.MediaRoot, "movie_files", iJID, iLibID, repair)
			})
			// Chain a reprobe of files whose scan-time probe failed — the movie
			// twin of the tv_probe chain above.
			_, _ = h.jobs.EnqueueUnique("movie_probe", libID, "system", func(ctx context.Context, pJID, pLibID int64) error {
				return movieScanner.ReprobeMissing(ctx, pJID, pLibID)
			})
			// Chain trickplay sprite generation — the movie twin.
			_, _ = h.jobs.EnqueueUnique("movie_trickplay", libID, "system", func(ctx context.Context, tJID, tLibID int64) error {
				return h.generateTrickplayMissing(ctx, "movie_files", tJID, tLibID)
			})
			return nil
		})
	case "home_media":
		photoScanner := photoscan.New(h.cfg, h.db)
		photoScanner.ShouldYield = h.jobs.HasQueuedInteractive
		jobID, err = h.jobs.Enqueue("photo_scan", id, createdBy, func(ctx context.Context, jID, libID int64) error {
			if err := photoScanner.ScanPhotos(ctx, jID, libID); err != nil {
				return err
			}
			// Chain a reprobe of clips whose scan-time probe failed — the
			// movie/TV twin (a late success also recovers the clip's real
			// capture time for the By Date view).
			_, _ = h.jobs.EnqueueUnique("photo_probe", libID, "system", func(ctx context.Context, pJID, pLibID int64) error {
				return photoScanner.ReprobeMissing(ctx, pJID, pLibID)
			})
			// Chain grid-thumbnail generation (missing-only: new/changed files).
			_, _ = h.jobs.EnqueueUnique("photo_thumb", libID, "system", func(ctx context.Context, tJID, tLibID int64) error {
				return photoScanner.GenerateThumbsMissing(ctx, tJID, tLibID)
			})
			return nil
		})
	case "books":
		bookScanner := bookscan.New(h.cfg, h.db)
		bookScanner.ShouldYield = h.jobs.HasQueuedInteractive
		jobID, err = h.jobs.Enqueue("book_scan", id, createdBy, func(ctx context.Context, jID, libID int64) error {
			if err := bookScanner.ScanBooks(ctx, jID, libID); err != nil {
				return err
			}
			// Chain cover-thumbnail generation (missing-only: new/changed files).
			_, _ = h.jobs.EnqueueUnique("book_thumb", libID, "system", func(ctx context.Context, tJID, tLibID int64) error {
				return bookScanner.GenerateThumbsMissing(ctx, tJID, tLibID)
			})
			return nil
		})
	case "audiobooks":
		abScanner := audiobookscan.New(h.cfg, h.db)
		abScanner.ShouldYield = h.jobs.HasQueuedInteractive
		jobID, err = h.jobs.Enqueue("audiobook_scan", id, createdBy, func(ctx context.Context, jID, libID int64) error {
			if err := abScanner.ScanAudiobooks(ctx, jID, libID); err != nil {
				return err
			}
			// Chain a reprobe of files whose scan-time probe failed (the
			// playback session needs the stored duration/codecs up front).
			_, _ = h.jobs.EnqueueUnique("audiobook_probe", libID, "system", func(ctx context.Context, pJID, pLibID int64) error {
				return abScanner.ReprobeMissing(ctx, pJID, pLibID)
			})
			// Chain cover-thumbnail generation (missing-only).
			_, _ = h.jobs.EnqueueUnique("audiobook_thumb", libID, "system", func(ctx context.Context, tJID, tLibID int64) error {
				return abScanner.GenerateThumbsMissing(ctx, tJID, tLibID)
			})
			return nil
		})
	default:
		return 0, errUnsupportedLibraryType
	}
	return jobID, err
}

func (h *Handler) librariesScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, 400, "bad request", "parse form failed", "handler", "librariesScan", "err", err)
		return
	}
	idStr := strings.TrimSpace(r.FormValue("id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid id", 400)
		return
	}

	jobID, err := h.EnqueueLibraryScan(r.Context(), id, "user")
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, errUnsupportedLibraryType):
			http.Error(w, "scanning not supported for this library type", 400)
		case errors.Is(err, jobs.ErrQueueFull):
			if requestWantsJSON(r) {
				jsonErr(w, http.StatusServiceUnavailable, "service unavailable", "job queue full", "handler", "librariesScan", "err", err)
				return
			}
			httpError(w, http.StatusServiceUnavailable, "service unavailable", "job queue full", "handler", "librariesScan", "err", err)
		default:
			if requestWantsJSON(r) {
				jsonErr(w, 500, "internal server error", "enqueue scan failed", "handler", "librariesScan", "err", err)
				return
			}
			httpError(w, 500, "internal server error", "enqueue scan failed", "handler", "librariesScan", "err", err)
		}
		return
	}

	if requestWantsJSON(r) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"message": "scan queued",
			"data":    map[string]any{"library_id": id, "job_id": jobID},
		})
		return
	}
	http.Redirect(w, r, "/libraries", http.StatusSeeOther)
}

// librariesIntegrityDeep enqueues an integrity_deep job that fully decodes a
// video library's files to detect bitstream corruption the cheap container check
// can't see. Flags only (that damage is unrecoverable); never modifies a file.
// Expensive, so it's an explicit button. TV + movie libraries.
func (h *Handler) librariesIntegrityDeep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, 400, "bad request", "parse form failed", "handler", "librariesIntegrityDeep", "err", err)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid id", 400)
		return
	}

	var libType string
	if err := h.db.QueryRowContext(r.Context(), "SELECT type FROM libraries WHERE id=?", id).Scan(&libType); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		httpError(w, 500, "internal server error", "db query failed", "handler", "librariesIntegrityDeep", "err", err)
		return
	}
	table := ""
	switch libType {
	case "tv":
		table = "tv_series_files"
	case "movies":
		table = "movie_files"
	case "music":
		table = "music_tracks"
	default:
		http.Error(w, "integrity check is only supported for tv, movie, and music libraries", 400)
		return
	}

	mediaRoot := h.cfg.MediaRoot
	jobID, err := h.jobs.EnqueueUnique("integrity_deep", id, "user", func(ctx context.Context, jID, libID int64) error {
		return integrity.DeepCheckLibrary(ctx, h.db, mediaRoot, table, jID, libID)
	})
	if err != nil {
		if errors.Is(err, jobs.ErrQueueFull) {
			httpError(w, http.StatusServiceUnavailable, "service unavailable", "job queue full", "handler", "librariesIntegrityDeep", "err", err)
			return
		}
		httpError(w, 500, "internal server error", "enqueue integrity check failed", "handler", "librariesIntegrityDeep", "err", err)
		return
	}

	if requestWantsJSON(r) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"message": "integrity check queued",
			"data":    map[string]any{"library_id": id, "job_id": jobID},
		})
		return
	}
	http.Redirect(w, r, "/libraries", http.StatusSeeOther)
}

// librariesJobsStatus returns the latest scan/match job per library as JSON, so
// the libraries page can show a live per-row status (verb + progress) without
// navigating to the jobs page. Library-scoped jobs only (library_id>0); the
// /settings/jobs page remains the full audit record. The JS decides what to
// display from this (it only surfaces a terminal badge for a library it watched
// go active, so old finished jobs never flash on load).
func (h *Handler) librariesJobsStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rows, err := h.db.QueryContext(r.Context(), `
SELECT s.library_id, s.job_type, s.status, s.progress_current, s.progress_total, s.error
FROM scan_jobs s
WHERE s.library_id > 0
  AND s.id = (SELECT MAX(id) FROM scan_jobs WHERE library_id = s.library_id)
`)
	if err != nil {
		jsonErr(w, 500, "internal server error", "db query failed", "handler", "librariesJobsStatus", "err", err)
		return
	}
	defer rows.Close()
	jobs := map[string]map[string]any{}
	for rows.Next() {
		var libID int64
		var jobType, status, errMsg string
		var cur, total int
		if err := rows.Scan(&libID, &jobType, &status, &cur, &total, &errMsg); err != nil {
			jsonErr(w, 500, "internal server error", "row scan failed", "handler", "librariesJobsStatus", "err", err)
			return
		}
		jobs[strconv.FormatInt(libID, 10)] = map[string]any{
			"type": jobType, "status": status, "current": cur, "total": total, "error": errMsg,
		}
	}
	if err := rows.Err(); err != nil {
		jsonErr(w, 500, "internal server error", "rows iteration failed", "handler", "librariesJobsStatus", "err", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "jobs": jobs})
}

func (h *Handler) librariesDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, 400, "bad request", "parse form failed", "handler", "librariesDelete", "err", err)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	var name, libType string
	if err := h.db.QueryRowContext(r.Context(), "SELECT name, type FROM libraries WHERE id=?", id).Scan(&name, &libType); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		httpError(w, 500, "internal server error", "db query failed", "handler", "librariesDelete", "err", err)
		return
	}
	// Photos thumbs/renditions and TV episode thumbs are id-keyed files only a
	// scan's prune pass deletes — and a deleted library can never be scanned
	// again, so collect the file paths now and reap them after the row delete
	// (best-effort; a leftover is unreferenced but would eat disk forever).
	// The other generated art is column-referenced and swept by thumbgc.
	var reapFiles []string
	collectReap := func(query, dir string, names func(int64) []string) {
		rows, err := h.db.QueryContext(r.Context(), query, id)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var rid int64
			if rows.Scan(&rid) == nil {
				for _, fn := range names(rid) {
					reapFiles = append(reapFiles, filepath.Join(h.cfg.DataDir, "thumbs", dir, fn))
				}
			}
		}
	}
	switch libType {
	case "home_media":
		collectReap("SELECT id FROM photos WHERE library_id=?", "photos", photoscan.ThumbFileNames)
	case "books":
		collectReap("SELECT id FROM books WHERE library_id=?", "books", bookscan.ThumbFileNames)
	case "audiobooks":
		collectReap("SELECT id FROM audiobooks WHERE library_id=?", "audiobooks", audiobookscan.ThumbFileNames)
	case "tv":
		collectReap("SELECT id FROM tv_series_files WHERE library_id=?", "episodes",
			tvscan.EpisodeThumbRelPaths)
	}
	if _, err := h.db.ExecContext(r.Context(), "DELETE FROM libraries WHERE id=?", id); err != nil {
		if requestWantsJSON(r) {
			jsonErr(w, 500, "internal server error", "db delete failed", "handler", "librariesDelete", "err", err)
			return
		}
		httpError(w, 500, "internal server error", "db delete failed", "handler", "librariesDelete", "err", err)
		return
	}
	if libType == "home_media" {
		_, _ = h.db.ExecContext(r.Context(), "DELETE FROM app_settings WHERE key=?", photoscan.ThumbStateKey(id))
	}
	for _, p := range reapFiles {
		_ = os.Remove(p)
	}
	if requestWantsJSON(r) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"message": "Library deleted.",
			"data":    map[string]any{"library_id": id, "name": name},
		})
		return
	}
	http.Redirect(w, r, "/libraries", http.StatusSeeOther)
}

func (h *Handler) loadLibraryList(ctx context.Context) ([]libraryRow, error) {
	rows, err := h.db.QueryContext(ctx,
		"SELECT id, name, type, root_path FROM libraries ORDER BY id DESC",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var libs []libraryRow
	for rows.Next() {
		var x libraryRow
		if err := rows.Scan(&x.ID, &x.Name, &x.Type, &x.RootPath); err != nil {
			return nil, err
		}
		libs = append(libs, x)
	}
	return libs, rows.Err()
}

func (h *Handler) settingsTagEditor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	q := strings.TrimSpace(r.URL.Query().Get("q"))

	type tagSearchResult struct {
		ID         int64
		Title      string
		Year       int
		ArtPath    string
		ArtistName string
		TrackCount int
	}

	var results []tagSearchResult
	if q != "" {
		rows, err := h.db.QueryContext(r.Context(), `
			SELECT al.id, al.title, `+albumYearSQL+`, al.art_path, ar.name,
			       (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id=al.id)
			FROM music_albums al
			JOIN music_artists ar ON ar.id = CASE
			  WHEN al.album_artist_id > 0 THEN al.album_artist_id
			  ELSE al.artist_id
			END
			WHERE al.title LIKE ?
			ORDER BY lower(ar.name), `+albumYearSQL+`, lower(al.title)
			LIMIT 50
		`, "%"+q+"%")
		if err != nil {
			httpError(w, 500, "internal server error", "db query failed", "handler", "settingsTagEditor", "err", err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var res tagSearchResult
			var art sql.NullString
			if err := rows.Scan(&res.ID, &res.Title, &res.Year, &art, &res.ArtistName, &res.TrackCount); err != nil {
				httpError(w, 500, "internal server error", "row scan failed", "handler", "settingsTagEditor", "err", err)
				return
			}
			res.ArtPath = scanNullString(art)
			results = append(results, res)
		}
		if err := rows.Err(); err != nil {
			httpError(w, 500, "internal server error", "rows iteration failed", "handler", "settingsTagEditor", "err", err)
			return
		}
	}

	h.render(w, "settings_tags.html", map[string]any{
		"Breadcrumb": []crumb{bcHome, bcSettings},
		"Title":      "Tag Editor",
		"Query":      q,
		"Results":    results,
	})
}

func validLibraryType(v string) bool {
	switch v {
	case "music", "movies", "tv", "home_media", "books", "audiobooks":
		return true
	default:
		return false
	}
}

func formatDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	m := int(d.Minutes())
	s := int(d.Seconds()) - m*60
	return fmt.Sprintf("%dm%ds", m, s)
}
