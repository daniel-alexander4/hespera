package web

// Open Media → Webcams: the National Park Service's cameras. The list comes
// from the Park Service's Data API (one request for every camera), kept in
// DataDir/cache and refreshed weekly; a camera's page reads its nps.gov page
// once for the picture it refreshes, and the browser then loads that picture
// straight from its host every minute (webcam.js). Nothing is downloaded or
// kept in a library. Rules: internal/webcams/CLAUDE.md.
//
// Nothing here contacts the Park Service before the user opens the page.

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"hespera/internal/safego"
	"hespera/internal/webcams"
)

const (
	webcamsPath = "/webcams"
	// webcamListMaxAge is how old the kept list may grow before a visit
	// refreshes it in the background; the Park Service changes it rarely.
	webcamListMaxAge = 7 * 24 * time.Hour
	// webcamLiveMaxAge is how long a camera page's answer is kept: the
	// picture's address is stable, only its bytes change.
	webcamLiveMaxAge = 6 * time.Hour
	// webcamRefreshSeconds is how often the browser reloads a live picture,
	// the Park Service's own page's rate.
	webcamRefreshSeconds = 60
)

// webcamFetcher is the seam between the handlers and the Park Service. A
// Handler field so no test makes a live request.
type webcamFetcher interface {
	Cams(ctx context.Context) ([]webcams.Cam, error)
	Live(ctx context.Context, id string) (webcams.Live, error)
}

func (h *Handler) webcamClient(ctx context.Context) webcamFetcher {
	if h.webcamSrc != nil {
		return h.webcamSrc
	}
	return webcams.NewClient("Hespera/"+h.version+" (+"+projectURL+")", h.effectiveNPSKey(ctx))
}

// webcamListError is what the page says when the list can't be had.
func webcamListError(err error) string {
	if errors.Is(err, webcams.ErrBusy) {
		return "The National Park Service is turning away requests from this address for now. Try again in an hour, or add a free key in Settings → Integrations."
	}
	return "The National Park Service didn't answer. Try again in a moment."
}

// webcamState is the kept list and each camera's live answer.
type webcamState struct {
	mu         sync.Mutex
	cams       []webcams.Cam
	fetched    time.Time
	loaded     bool // the file has been read (or found missing)
	refreshing bool
	live       map[string]webcamLive
}

type webcamLive struct {
	webcams.Live
	at time.Time
}

// webcamFile is the kept list: the cameras and when they were fetched.
type webcamFile struct {
	Fetched time.Time     `json:"fetched"`
	Cams    []webcams.Cam `json:"cams"`
}

func (h *Handler) webcamListPath() string {
	return filepath.Join(h.cfg.DataDir, "cache", "webcams-nps.json")
}

// webcamCams is the camera list: the kept one, fetched now when there is
// none, refreshed in the background when it is old.
func (h *Handler) webcamCams(ctx context.Context) ([]webcams.Cam, error) {
	s := &h.webcams
	s.mu.Lock()
	if !s.loaded {
		s.loaded = true
		if b, err := os.ReadFile(h.webcamListPath()); err == nil {
			var f webcamFile
			if json.Unmarshal(b, &f) == nil && len(f.Cams) > 0 {
				s.cams, s.fetched = f.Cams, f.Fetched
			}
		}
	}
	cams, fetched := s.cams, s.fetched
	stale := len(cams) > 0 && time.Since(fetched) > webcamListMaxAge && !s.refreshing
	if stale {
		s.refreshing = true
	}
	s.mu.Unlock()
	if stale {
		safego.Go("webcams refresh", func() {
			rctx, cancel := context.WithTimeout(h.bgCtx, 2*time.Minute)
			defer cancel()
			if _, err := h.fetchWebcams(rctx); err != nil {
				slog.Warn("webcams: refresh failed, keeping the old list", "err", err)
			}
			s.mu.Lock()
			s.refreshing = false
			s.mu.Unlock()
		})
	}
	if len(cams) > 0 {
		return cams, nil
	}
	return h.fetchWebcams(ctx)
}

// fetchWebcams asks the Park Service for the list and keeps it.
func (h *Handler) fetchWebcams(ctx context.Context) ([]webcams.Cam, error) {
	cams, err := h.webcamClient(ctx).Cams(ctx)
	if err != nil {
		return nil, err
	}
	if len(cams) == 0 {
		return nil, errors.New("the National Park Service listed no cameras")
	}
	now := time.Now()
	s := &h.webcams
	s.mu.Lock()
	s.cams, s.fetched, s.loaded = cams, now, true
	s.mu.Unlock()
	if b, err := json.Marshal(webcamFile{Fetched: now, Cams: cams}); err == nil {
		dir := filepath.Dir(h.webcamListPath())
		if err := os.MkdirAll(dir, 0o755); err == nil {
			err = writeFileAtomic(dir, h.webcamListPath(), b)
		}
		if err != nil {
			slog.Warn("webcams: couldn't keep the list", "err", err)
		}
	}
	return cams, nil
}

// webcamLiveFor is what camera id shows now, from its page, kept a while.
func (h *Handler) webcamLiveFor(ctx context.Context, id string) (webcams.Live, error) {
	s := &h.webcams
	s.mu.Lock()
	if l, ok := s.live[id]; ok && time.Since(l.at) < webcamLiveMaxAge {
		s.mu.Unlock()
		return l.Live, nil
	}
	s.mu.Unlock()
	l, err := h.webcamClient(ctx).Live(ctx, id)
	if err != nil {
		return webcams.Live{}, err
	}
	s.mu.Lock()
	if s.live == nil {
		s.live = map[string]webcamLive{}
	}
	s.live[id] = webcamLive{Live: l, at: time.Now()}
	s.mu.Unlock()
	return l, nil
}

// webcamCard is one camera on the list.
type webcamCard struct {
	webcams.Cam
	Href string
}

// webcamStateOpt is one entry of the state picker.
type webcamStateOpt struct {
	Code string
	On   bool
}

func (h *Handler) webcamsPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != webcamsPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) < freeMinQuery {
		q = ""
	}
	state := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("state")))
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Webcams",
		"Q":          q,
		"State":      state,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cams, err := h.webcamCams(ctx)
	if err != nil {
		slog.Warn("webcams: list failed", "err", err)
		data["ListError"] = webcamListError(err)
		h.render(w, "webcams.html", data)
		return
	}
	states := map[string]bool{}
	var picked []webcams.Cam
	words := strings.Fields(strings.ToLower(q))
	for _, c := range cams {
		for _, st := range c.StateList() {
			states[st] = true
		}
		if state != "" && !slices.Contains(c.StateList(), state) {
			continue
		}
		hay := strings.ToLower(c.Title + " " + c.Park + " " + c.Description)
		match := true
		for _, wd := range words {
			if !strings.Contains(hay, wd) {
				match = false
				break
			}
		}
		if match {
			picked = append(picked, c)
		}
	}
	var opts []webcamStateOpt
	for st := range states {
		opts = append(opts, webcamStateOpt{Code: st, On: st == state})
	}
	slices.SortFunc(opts, func(a, b webcamStateOpt) int { return strings.Compare(a.Code, b.Code) })
	nav, offset := paginate(pageParam(r), len(picked), webcamsPath)
	query := url.Values{"q": {q}, "state": {state}}
	for k, v := range query {
		if v[0] == "" {
			delete(query, k)
		}
	}
	nav.Query = template.URL(query.Encode())
	end := min(offset+listPageSize, len(picked))
	cards := make([]webcamCard, 0, end-offset)
	for _, c := range picked[offset:end] {
		cards = append(cards, webcamCard{Cam: c, Href: webcamsPath + "/view?id=" + url.QueryEscape(c.ID)})
	}
	data["States"] = opts
	data["Cards"] = cards
	data["Total"] = len(picked)
	data["Pager"] = nav
	h.render(w, "webcams.html", data)
}

func (h *Handler) webcamView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Query().Get("id")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cams, err := h.webcamCams(ctx)
	if err != nil {
		slog.Warn("webcams: list failed", "err", err)
		http.Error(w, webcamListError(err), http.StatusBadGateway)
		return
	}
	// Only a camera the list holds reaches a request to its page.
	i := slices.IndexFunc(cams, func(c webcams.Cam) bool { return c.ID == id })
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	cam := cams[i]
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree, {"Webcams", webcamsPath}},
		"Title":      cam.Title,
		"Cam":        cam,
		"Refresh":    webcamRefreshSeconds,
	}
	live, err := h.webcamLiveFor(ctx, cam.ID)
	if err != nil {
		slog.Warn("webcams: camera page failed", "id", cam.ID, "err", err)
		data["LiveError"] = "The National Park Service didn't answer. Try again in a moment."
	}
	data["Live"] = live
	h.render(w, "webcam.html", data)
}
