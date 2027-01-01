package web

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hespera"
	"hespera/internal/comics"
	"hespera/internal/config"
	"hespera/internal/display"
	"hespera/internal/gutenberg"
	"hespera/internal/incoming"
	"hespera/internal/jobs"
	"hespera/internal/match"
	"hespera/internal/museums"
	"hespera/internal/safego"
	"hespera/internal/sheetmusic"
	"hespera/internal/textbooks"
	"hespera/internal/tmdb"
)

type Deps struct {
	Cfg config.Config
	DB  *sql.DB
	// Version stamps the static-asset cache-buster (?v=). Empty → "dev".
	Version string
	// AssetsFS overrides the web asset tree (rooted at web/, with templates/ and
	// static/ subtrees). Nil → the embedded assets (the production path); tests
	// inject a stub FS so handler-logic tests stay decoupled from the real
	// template HTML.
	AssetsFS fs.FS
	// Quit initiates a graceful shutdown of the whole app (the topbar power
	// button → POST /shutdown). main wires it to the same path as a SIGTERM; nil
	// (e.g. in tests) disables the endpoint.
	Quit func()
	// AppMode is true when the server runs on the same machine as the app
	// window (the default launch shape). Gates display-scale auto-detection:
	// in server mode the client is a remote browser, and matching it against
	// the *server's* displays would be wrong.
	AppMode bool
}

type Handler struct {
	cfg       config.Config
	db        *sql.DB
	version   string
	tpls      map[string]*template.Template
	staticFS  fs.FS
	jobs      *jobs.Service
	startedAt time.Time
	// quit gracefully stops the app (the topbar power button → POST /shutdown);
	// nil disables the endpoint.
	quit func()
	// tmdbValidate checks whether a TMDB key is accepted (best-effort, used by
	// the API-keys settings page). A field so tests can stub the network call.
	tmdbValidate func(ctx context.Context, key string) (bool, error)
	// osAPI is the OpenSubtitles client for logins and downloads; a field so
	// tests stub it. nil → the real one. osAuth holds the current login.
	osAPI  osDownloader
	osAuth osAuth
	// clock is "now" for air dates (tv_schedule.go); nil → time.Now. A field so
	// tests pin today.
	clock func() time.Time
	// metaFetch dedupes in-flight background metadata fetches (cast, actor bios)
	// keyed by e.g. "cast:123"/"person:456", so a cache-miss page view enqueues
	// at most one job per entity while it's queued/running.
	metaFetch sync.Map
	// nibExport is the path of an installed nib that can export a PDF as
	// EPUB, or "" (Make EPUB, handlers_books_epub.go). A field so a test can
	// hand it a fake nib; the default asks the real one once per binary.
	nibExport func() string
	nibProbe  nibProbe
	// appMode + displayClassAt drive display-scale auto-detection (see
	// Deps.AppMode). displayClassAt is a field so tests can stub the xrandr
	// lookup.
	appMode        bool
	displayClassAt func(ctx context.Context, x, y int) string
	// displayList is the This screen card's list of connected screens
	// (display.Displays), a field for the same reason.
	displayList func(ctx context.Context) ([]display.Display, error)
	// podcasts is the outbound fetcher for feeds and episode audio. A field so
	// tests can stub it: this is the only subsystem that contacts a host the
	// user supplied, so a test that reached the real one would make a live
	// request to whatever a fixture named. nil → the real guarded client.
	podcasts podcastFetcher
	// gutenberg fetches from www.gutenberg.org (Books → Free books); a field so
	// tests stub it. nil → the real client. catalog is the local copy of
	// Gutenberg's catalog that every search reads.
	gutenberg gutenbergFetcher
	catalog   *gutenberg.Store
	// sheet reaches the Mutopia Project and IMSLP's API (Books → Sheet
	// music); a field so tests stub it. nil → the real client. sheetCatalog
	// is the local copy of Mutopia's catalog.
	sheet        sheetFetcher
	sheetCatalog *sheetmusic.Store
	// comicsSrc reaches Pepper&Carrot and the Internet Archive's search API
	// (Books → Comics); a field so tests stub it. nil → the real client.
	// episodes is Pepper&Carrot's saved episode list.
	comicsSrc comicsFetcher
	episodes  *comics.Store
	// textbooksSrc reaches OpenStax and the Open Textbook Library's search
	// API (Books → Textbooks); a field so tests stub it. nil → the real
	// client. openstax is the saved OpenStax catalog; textbookDownloads
	// marks the PDFs being downloaded, so a second Add waits its turn.
	textbooksSrc      textbooksFetcher
	openstax          *textbooks.Store
	textbookMu        sync.Mutex
	textbookDownloads map[string]bool
	// librivoxSrc reaches archive.org for Audiobooks → Free audiobooks, and
	// openMovieSrc for Movies → Free movies; fields so tests stub them. nil →
	// the real client. freeAdds marks the
	// books being added, so a second Add waits its turn.
	librivoxSrc librivoxFetcher
	// radioSrc reaches archive.org for Podcasts → Old-time radio; nil → the
	// real client.
	radioSrc radioFetcher
	// tmdbAPIBase points the TV matchers newTVMatcher builds (Fix match, the
	// background metadata fetches) at a fake TMDB in tests; "" → TMDB itself.
	tmdbAPIBase string
	// concertSrc reaches archive.org for Free Resources → Concerts; nil → the
	// real client.
	concertSrc   concertFetcher
	openMovieSrc archiveDownloader
	// classicSrc reaches archive.org for Free movies → Classic films.
	classicSrc classicFetcher
	// artSrc reaches the two museums for Free Resources → Museum art; nil → one
	// real client (artDefault, made once so the Met's object cache lasts).
	artSrc     artFetcher
	artOnce    sync.Once
	artDefault *museums.Client
	// classicRefused is the classic films an add found can't be added (several
	// films in one item, nothing playable), by id with the reason, so the page
	// stops offering them; under freeAddMu, for the process's life.
	classicRefused map[string]string
	freeAddMu      sync.Mutex
	// showFacts: each TMDB show's status and season dates, parsed once per
	// saved copy (keyed on its fetched_at) for the TV grid's pills.
	showFactsMu sync.Mutex
	showFacts   map[string]showFactsEntry
	freeAdds    map[string]bool
	// openMu makes finding-or-making an Free Resources library one step, so two
	// adds never make the same collection's library twice.
	openMu sync.Mutex
	// ocwSrc and prelingerSrc reach archive.org for TV → Free shows (nil →
	// the real client). courseAdds is each course add's progress, kept after
	// it ends so the course page can say how it went; freeWG counts the
	// course adds running in the background, which Shutdown waits for.
	ocwSrc       ocwFetcher
	prelingerSrc prelingerFetcher
	soundiesSrc  prelingerFetcher
	// webcamSrc reaches the National Park Service for Free Resources → Webcams
	// (nil → the real client); webcams is its kept list and live answers.
	webcamSrc webcamFetcher
	// weatherCamSrc reaches the Alaska Volcano Observatory's list for the
	// FAA's weather cameras (nil → the real client); webcams holds each
	// source's kept list and live answers.
	weatherCamSrc weatherCamFetcher
	// camListSrc stands in for the list-only sources (volcanoes, the three
	// states' roads), keyed by source; nil or a missing key → the real client.
	camListSrc map[string]camLister
	webcams    webcamStates
	// yaleSrc and courseFileSrc download the fixed course lists' lectures
	// (nil → the real clients).
	yaleSrc       archiveDownloader
	courseFileSrc courseFileFetcher
	// freeArtSrc fetches a free show's archive.org picture for its local
	// show's poster (nil → the real client); localPosterMu makes the
	// has-a-poster check and the write it guards one step.
	freeArtSrc    archiveCoverFetcher
	localPosterMu sync.Mutex
	// diskFreeSrc reads a filesystem's free space for an add that checks it
	// first (nil → diskFree), so a test can stage a full disk.
	diskFreeSrc func(path string) (uint64, bool)
	courseMu    sync.Mutex
	courseAdds  map[string]*courseAdd
	freeWG      sync.WaitGroup
	// artCardsAsked: a small picture was missing and its job is about to be
	// queued (art_cards.go).
	artCardsAsked atomic.Bool
	// bookSaveMu serialises PDF markup saves (handlers_books_save.go), so
	// the file-changed check and the write it guards are one step.
	bookSaveMu sync.Mutex
	// incoming watches the Downloads folder after the user follows a
	// download link from a catalog tab (handlers_books_intake.go). nil when
	// there is no Downloads folder — always, in a test, unless the test sets
	// one. bgCtx is the server's lifetime, which its run is bound to.
	incoming *incoming.Watcher
	bgCtx    context.Context
	bgCancel context.CancelFunc
	// powerOff halts the machine (the home screen's power button → POST
	// /poweroff). A field so tests can stub it — a test that reached the real
	// systemctl would halt the machine running the suite.
	powerOff func() error
	// displayAvailable / displayOutputs / displaySetMode are the runtime
	// mode-control seams, fields for the same reason displayClassAt is one: a
	// test must never shell out to xrandr on the machine running the suite —
	// still less change its screen mode.
	displayAvailable func() (bool, string)
	displayOutputs   func(ctx context.Context) ([]display.Output, error)
	displaySetMode   func(ctx context.Context, output string, m display.Mode) error
	// introFingerprint extracts one episode's audio fingerprint for intro
	// detection; nil means video.Fingerprint. A field so a test can fail or
	// fake it without ffmpeg.
	introFingerprint func(ctx context.Context, path string, startSec, durSec float64) ([]uint32, float64, error)
	// artistImage looks up a picture for a Similar Artists card outside the
	// library; nil means Matcher.ResolveArtistImageURL. A field so a test can
	// fake it without reaching fanart.tv or MusicBrainz.
	artistImage func(ctx context.Context, m *match.Matcher, mbid string) (string, error)
	// displayBootDone closes when New's boot-time applySavedDisplayMode has
	// returned. Tests wait on it before installing display stubs, so the boot
	// goroutine can never read a stub or a seeded mode meant for the test.
	displayBootDone chan struct{}
	// displayMu guards displayPending: the armed undo for a runtime display-mode
	// change (Settings → Features). The timer lives here rather than in the page
	// because the page is on the screen that just changed — a browser that
	// crashed, or a mode the TV can't show, must still be undone.
	displayMu      sync.Mutex
	displayPending *displayPending

	// defaultMediaRoot is the media folder without the saved override: what a
	// cleared one goes back to at the next start.
	defaultMediaRoot string
}

func New(d Deps) (*Handler, error) {
	// Overlay the user-set media-folder override from app_settings onto the
	// env/default config, once here at construction. Every MediaRoot reader
	// (scanners + stream handlers) is built from this config, so this is the single
	// override point — no call site reads it from app_settings.
	defaultMediaRoot := d.Cfg.MediaRoot
	d.Cfg = resolveEffectiveConfig(d.Cfg, d.DB)

	// Assets are embedded (see ../../embed.go), so the binary is self-contained
	// and finds its templates/static regardless of the working directory. Tests
	// may inject a stub tree via Deps.AssetsFS.
	webRoot := d.AssetsFS
	if webRoot == nil {
		webRoot = hespera.WebFS()
	}
	staticFS, err := fs.Sub(webRoot, "static")
	if err != nil {
		return nil, fmt.Errorf("static sub-fs: %w", err)
	}

	pages := []string{
		"home.html",
		"integrity_report.html",
		"libraries_new.html",
		"settings.html",
		"music_home.html",
		"music_artist.html",
		"music_artist_external.html",
		"music_artist_disambiguate.html",
		"music_artist_art.html",
		"music_album.html",
		"music_albums.html",
		"music_compilations.html",
		"music_playlist.html",
		"player.html",
		"music_match_review.html",
		"music_album_edit.html",
		"music_track_edit.html",
		"music_duplicates.html",
		"settings_tags.html",
		"tv_home.html",
		"tv_series.html",
		"tv_series_fix.html",
		"tv_season.html",
		"tv_match_review.html",
		"tv_player.html",
		"person.html",
		"photos_home.html",
		"photo_view.html",
		"photo_slideshow.html",
		"photo_player.html",
		"books_home.html",
		"books_free.html",
		"books_sheet.html",
		"books_sheet_imslp.html",
		"books_comics.html",
		"books_textbooks.html",
		"book_view.html",
		"book_reader.html",
		"book_cover.html",
		"audiobooks_home.html",
		"audiobooks_free.html",
		"movies_free.html",
		"tv_free.html",
		"webcams.html",
		"webcam.html",
		"tv_free_course.html",
		"audiobook_player.html",
		"free_resources.html",
		"free_home.html",
		"photos_art.html",
		"podcasts_home.html",
		"podcast_show.html",
		"podcast_player.html",
		"podcasts_radio.html",
		"podcasts_concerts.html",
		"movies_home.html",
		"movie_detail.html",
		"movie_match_review.html",
		"movie_player.html",
	}

	tpls := make(map[string]*template.Template, len(pages))
	// Embedded files have no meaningful mtime, so the cache-buster is the build
	// version — a new release invalidates every cached asset at once.
	assetVersion := d.Version
	if assetVersion == "" {
		assetVersion = "dev"
	}
	staticURL := func(rawPath string) string {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return rawPath
		}
		sep := "?"
		if strings.Contains(p, "?") {
			sep = "&"
		}
		return p + sep + "v=" + assetVersion
	}

	var h *Handler // set below; the menu reads a setting through it at render
	layoutBase, err := template.New("layout.html").Funcs(template.FuncMap{
		"staticv":    staticURL,
		"initial":    initialRune,
		"humanBytes": humanBytes,
		"climbs":     climbs,
		// The menu's Noise link. Read per page (one keyed lookup), so a saved
		// address shows without a restart.
		"noiseRemoteURL":  func() string { return h.effectiveNoiseRemoteURL(context.Background()) },
		"appVersion":      func() string { return assetVersion },
		"freeCollections": freeCollections,
		// A catalog page's collection row, Browse on; nil for an unknown key.
		"freeBrowseTabs": func(key string) any {
			c, ok := freeCollectionByKey(key)
			if !ok {
				return nil
			}
			return freeTabsState{Col: c, Tab: "browse"}
		},
	}).ParseFS(webRoot, "templates/layout.html")
	if err != nil {
		return nil, fmt.Errorf("layout template: %w", err)
	}

	var errs []error
	for _, p := range pages {
		t, cloneErr := layoutBase.Clone()
		if cloneErr != nil {
			errs = append(errs, fmt.Errorf("template %s: clone failed: %w", p, cloneErr))
			continue
		}
		t, err = t.ParseFS(webRoot, "templates/partials_*.html", "templates/"+p)
		if err != nil {
			errs = append(errs, fmt.Errorf("template %s: %w", p, err))
			continue
		}
		// Not blank: Parse ignores an empty definition of a template that exists.
		var blank []string
		switch {
		case noMenuPages[p]:
			blank = []string{"menu", "page-menu"}
		case p == "home.html":
			blank = []string{"page-menu"}
		}
		for _, name := range blank {
			if _, err := t.New(name).Parse("<!-- none -->"); err != nil {
				errs = append(errs, fmt.Errorf("template %s: %s: %w", p, name, err))
			}
		}
		tpls[p] = t
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("template compilation failed:\n%w", errors.Join(errs...))
	}

	// Post-loop validation: every page must have a compiled template.
	var missing []string
	for _, p := range pages {
		if _, ok := tpls[p]; !ok {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("templates missing after compilation: %s", strings.Join(missing, ", "))
	}

	h = &Handler{
		cfg:       d.Cfg,
		db:        d.DB,
		version:   assetVersion,
		tpls:      tpls,
		staticFS:  staticFS,
		jobs:      jobs.New(d.DB),
		startedAt: time.Now().UTC(),
		quit:      d.Quit,
		appMode:   d.AppMode,

		defaultMediaRoot: defaultMediaRoot,

		tmdbValidate: func(ctx context.Context, key string) (bool, error) {
			return tmdb.NewClient(key).ValidateKey(ctx)
		},
		displayClassAt:   display.ClassAt,
		displayList:      display.Displays,
		powerOff:         systemctlPowerOff,
		displayAvailable: display.Available,
		displayOutputs:   display.Outputs,
		displaySetMode:   display.SetMode,
		catalog:          gutenberg.OpenStore(filepath.Join(d.Cfg.DataDir, "gutenberg-catalog.sqlite")),
		sheetCatalog:     sheetmusic.OpenStore(filepath.Join(d.Cfg.DataDir, "mutopia-catalog.dat")),
		episodes:         comics.OpenStore(filepath.Join(d.Cfg.DataDir, "peppercarrot-episodes.json")),
		openstax:         textbooks.OpenStore(filepath.Join(d.Cfg.DataDir, "openstax-catalog.json")),
	}
	h.bgCtx, h.bgCancel = context.WithCancel(context.Background())
	h.nibExport = h.installedNib
	h.incoming = h.newIncoming(d.Cfg.DownloadsDir)

	// Boot auto-resume: re-kick the scan chain of any library whose jobs the
	// startup reconcile (inside jobs.New above) marked "interrupted by restart".
	// Synchronous but cheap — it only inserts job rows; the worker runs them.
	// The one-time renames of the free collections' folders, before anything
	// can queue a scan of the libraries they touch: "Open Media" → "Free
	// Resources" first, so the older move below lands in the new folder.
	h.renameFreeFolder(context.Background())
	h.moveToOpenMedia(context.Background())
	h.resumeInterruptedJobs(context.Background())

	go h.pruneTVCacheLoop()

	// Small copies for pictures saved while nobody was looking at them.
	h.freeWG.Add(1)
	safego.Go("art cards at boot", func() { defer h.freeWG.Done(); h.startArtCards() })

	// Re-apply the confirmed display mode, if there is one, once the machine's X
	// session is up. In a goroutine because it waits: on a kiosk the autologin
	// shell starts X after this service. A no-op unless the owner opted in and
	// confirmed a mode.
	h.displayBootDone = make(chan struct{})
	safego.Go("display boot mode", func() { defer close(h.displayBootDone); h.applySavedDisplayMode() })

	return h, nil
}

// Shutdown releases background resources on a graceful exit: it cancels the
// background context, waits for the Downloads watcher and free-collection
// adds, then stops the job worker and waits for it (bounded — see
// jobs.Service.Shutdown), so the caller may close the DB as soon as this
// returns. Interrupted jobs are left for the next start's reconcile and
// auto-resume.
func (h *Handler) Shutdown() {
	if h.bgCancel != nil {
		h.bgCancel()
	}
	if h.incoming != nil {
		h.incoming.Wait()
	}
	h.freeWG.Wait()
	if h.jobs != nil {
		h.jobs.Shutdown()
	}
	if h.catalog != nil {
		_ = h.catalog.Close()
	}
}

// isLoopbackRequest reports whether the request came from the machine Hespera
// runs on. The home screen's power button uses it as a render gate too, so a
// LAN device is never shown a control its own request would be refused.
func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	return net.ParseIP(host).IsLoopback()
}

// allowLocalPost gates the machine-level destructive endpoints (/shutdown,
// /poweroff): POST-only, loopback-only, same-origin. The loopback rule is the
// load-bearing one — on a LAN-serving deployment every household device renders
// the same UI, and one tap must not stop the server (or halt the box) for
// everyone; that stays reserved for the machine Hespera runs on. A reverse proxy
// on that machine forwards from loopback, so its authenticated users keep these
// controls by design. Same-origin blocks a cross-site page's fetch (its Origin
// is foreign); same-origin navigations omit Origin and never reach a POST route.
func (h *Handler) allowLocalPost(w http.ResponseWriter, r *http.Request, action string) bool {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	if !isLoopbackRequest(r) {
		http.Error(w, action+" is only available on the machine Hespera runs on", http.StatusForbidden)
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || u.Host != r.Host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return false
		}
	}
	return true
}

// shutdown quits the whole app (the topbar power button). It responds first, then
// triggers the graceful shutdown so the client gets a reply before the server
// stops. POST-only, same-origin (a destructive action): a cross-site page's
// fetch carries a foreign Origin and is rejected; same-origin navigations that
// omit Origin never reach this POST endpoint. And loopback-only: on a
// LAN-serving deployment every household device's topbar has this button, and
// one tap must not power off the server for everyone — quitting is reserved
// for the machine Hespera runs on (a reverse proxy on that machine forwards
// from loopback, so its authenticated users keep the button by design).
func (h *Handler) shutdown(w http.ResponseWriter, r *http.Request) {
	if !h.allowLocalPost(w, r, "shutdown") {
		return
	}
	if h.quit == nil {
		http.Error(w, "shutdown not available", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("shutting down"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	// Trigger after this handler returns and the response drains (srv.Shutdown
	// waits for the active request), so the client reliably gets the reply.
	safego.Go("shutdown", h.quit)
}

// noMenuPages are the players and readers: the pages without the menu drawer
// (Dan, 2026-12-31). There the left edge and Left belong to the film, the book
// or the picture.
var noMenuPages = map[string]bool{
	"player.html": true, "tv_player.html": true, "movie_player.html": true,
	"photo_player.html": true, "photo_slideshow.html": true,
	"podcast_player.html": true, "audiobook_player.html": true, "book_reader.html": true,
}

func (h *Handler) render(w http.ResponseWriter, page string, data any) {
	h.renderStatus(w, http.StatusOK, page, data)
}

// renderStatus is render with its status code: a refused form shown again.
func (h *Handler) renderStatus(w http.ResponseWriter, status int, page string, data any) {
	t, ok := h.tpls[page]
	if !ok {
		slog.Error("template not found", "page", page)
		http.Error(w, "internal server error", 500)
		return
	}

	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout.html", data); err != nil {
		slog.Error("template execute failed", "page", page, "err", err)
		http.Error(w, "internal server error", 500)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// renderFragment writes a single named template block (no layout) from the given
// page's template set — the fragment path that the grid_pager.js in-place paging
// fetches (the artist/movie/TV card blocks). Mirrors settingsJobsFragment.
func (h *Handler) renderFragment(w http.ResponseWriter, page, block string, data any) {
	t, ok := h.tpls[page]
	if !ok {
		httpError(w, 500, "internal server error", "template not found", "handler", "renderFragment", "page", page)
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, block, data); err != nil {
		httpError(w, 500, "internal server error", "render fragment failed", "handler", "renderFragment", "block", block, "err", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

// initialRune returns the first rune of s — the letter-avatar monogram the
// templates render when there is no art. The old {{slice s 0 1}} took the
// first *byte*, splitting a multibyte initial (Björk, 日本) into an invalid
// glyph. Empty input yields "".
func initialRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}

// humanBytes renders a byte count in binary units for the templates.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
