package web

// Free Resources → Webcams, by state (Dan, 2026-12-10): /webcams is one pill per
// state or territory, a state is one pill per source with cameras there
// (?state=&src=), and a source opens on its folders (place, volcano, road) or,
// for the parks, its cameras. Roads open on towns instead (Dan, 2026-12-29:
// "find a city or town as a folder, then the road itself and then maybe by
// exit number"): town → road → cameras under their exits, a town with one
// road straight to its cameras, and ?by=road for the whole state by road. Six
// sources: "nps", the National Park Service's
// cameras, listed by its Data API (one request for every camera) and refreshed
// weekly, a camera's page read once for the picture it refreshes; "weather",
// the FAA's Alaska weather cameras from the Alaska Volcano Observatory's list,
// refreshed daily; "volcanoes" (USGS, daily) and "ca", "or", "wa" (each
// state's traffic cameras, weekly), whose lists name their pictures. Each list
// is kept in DataDir/cache and the browser loads the picture straight from its
// host every Refresh seconds (webcam.js). Nothing is downloaded or kept in a
// library. Rules: internal/webcams/CLAUDE.md.
//
// Nothing here contacts a source before the user opens Webcams; the first
// visit asks every source side by side (webcamLists).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hespera/internal/safego"
	"hespera/internal/webcams"
)

const (
	webcamsPath = "/webcams"
	// webcamLiveMaxAge is how long a camera page's answer is kept: the
	// picture's address is stable, only its bytes change.
	webcamLiveMaxAge = 6 * time.Hour
)

// webcamFetcher is the seam between the handlers and the Park Service, and
// weatherCamFetcher the one to AVO's list. Handler fields so no test makes a
// live request.
type webcamFetcher interface {
	Cams(ctx context.Context) ([]webcams.Cam, error)
	Live(ctx context.Context, id string) (webcams.Live, error)
}

type weatherCamFetcher interface {
	WeatherCams(ctx context.Context) ([]webcams.Cam, error)
}

func (h *Handler) webcamClient(ctx context.Context) webcamFetcher {
	if h.webcamSrc != nil {
		return h.webcamSrc
	}
	return webcams.NewClient(npsUserAgent(h.version), h.effectiveNPSKey(ctx))
}

// npsUserAgent is the User-Agent the Park Service is sent: the name and
// version only. Its servers answer 403 to any User-Agent holding
// "daniel-alexander4", the project URL's owner (measured 2026-12-10, a good
// key: "Hespera (hespera)" 200, "Hespera (daniel-alexander4)" 403), so the
// project URL the other clients carry would refuse every list request.
func npsUserAgent(version string) string {
	return "Hespera/" + version
}

// camLister is a source whose list names every picture: the volcanoes and
// the state roads.
type camLister interface {
	Cams(ctx context.Context) ([]webcams.Cam, error)
}

// camList is source key's lister: the test's, else real().
func (h *Handler) camList(key string, real func(ua string) camLister) camLister {
	if f, ok := h.camListSrc[key]; ok {
		return f
	}
	return real("Hespera/" + h.version + " (+" + projectURL + ")")
}

// listFrom is a source's list func for a camLister source.
func listFrom(key string, real func(ua string) camLister) func(h *Handler, ctx context.Context) ([]webcams.Cam, error) {
	return func(h *Handler, ctx context.Context) ([]webcams.Cam, error) {
		return h.camList(key, real).Cams(ctx)
	}
}

func (h *Handler) weatherCamClient() weatherCamFetcher {
	if h.weatherCamSrc != nil {
		return h.weatherCamSrc
	}
	return webcams.NewAVOClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// webcamSource is one source of cameras: where its list comes from, how it
// is kept, and the words its pages use. Webcams opens on one folder per state
// or territory; inside a state, one per source that has cameras there.
type webcamSource struct {
	// Name is the source's folder inside a state ("National parks", "Roads").
	Key, Name string
	// file is the kept list's name under DataDir/cache; maxAge how old it
	// may grow before a visit refreshes it in the background.
	file   string
	maxAge time.Duration
	// Refresh is how often the browser reloads a live picture, in seconds;
	// Every says it in words.
	Refresh int
	Every   string
	// states is a camera's states or territories, as codes (none → Other);
	// home is the one state of a source that has one, where an old link to
	// the source's own page goes.
	states func(webcams.Cam) []string
	home   string
	// Inside a state, a source with groups opens on one folder per group: a
	// place for the weather cameras, a volcano, a road. groupParam names the
	// folder in the URL, GroupWord/GroupsWord say one folder or several in a
	// heading, groups is
	// a camera's folders, groupLess their order (nil → by name). A source
	// with no groups (the parks) lists the state's cameras at once.
	groupParam, GroupWord, GroupsWord string
	groups                            func(webcams.Cam) []string
	groupLess                         func(a, b string) bool
	// towns is a source filed by town first and by group inside one: its
	// cameras are placed from their positions when the list is fetched
	// (webcams.Locate), in the state home.
	towns bool
	// fileV is the kept list's shape. A list kept in an older one is
	// fetched again on the next visit rather than when it grows old.
	fileV          int
	Intro, Credit  string
	PageLink, Note string
	noAnswer       string
	list           func(h *Handler, ctx context.Context) ([]webcams.Cam, error)
	// live reads a camera's page for its picture; nil when the list names it.
	live func(h *Handler, ctx context.Context, id string) (webcams.Live, error)
}

var webcamSources = []*webcamSource{
	{
		Key: "nps", Name: "National parks", file: "webcams-nps.json",
		// The Park Service changes its list rarely; its own page reloads a
		// picture every minute.
		maxAge: 7 * 24 * time.Hour, Refresh: 60, Every: "minute",
		states:   webcams.Cam.StateList,
		Intro:    "Live cameras in the national parks, from the National Park Service. A camera's picture updates every minute while you watch it; nothing is downloaded.",
		Credit:   "Cameras and pictures: the U.S. National Park Service.",
		PageLink: "This camera on nps.gov",
		noAnswer: "The National Park Service didn't answer. Try again in a moment.",
		list:     func(h *Handler, ctx context.Context) ([]webcams.Cam, error) { return h.webcamClient(ctx).Cams(ctx) },
		live: func(h *Handler, ctx context.Context, id string) (webcams.Live, error) {
			return h.webcamClient(ctx).Live(ctx, id)
		},
	},
	{
		Key: "weather", Name: "FAA weather", file: "webcams-weather.json",
		// A camera listed is one with a picture in the last week, so the
		// list is re-read daily; the cameras send a picture about every ten
		// minutes (measured 2026-12-10), so a two-minute reload misses little.
		maxAge: 24 * time.Hour, Refresh: 120, Every: "two minutes",
		states: oneState("AK"), home: "AK",
		groupParam: "place", GroupWord: "place", GroupsWord: "places",
		groups:   func(c webcams.Cam) []string { return []string{c.Park} },
		Intro:    "The FAA's weather cameras at Alaska's airports and mountain passes, several looking different ways from each place. A camera's picture updates every two minutes while you watch it; nothing is downloaded.",
		Credit:   "Cameras: FAA WeatherCams. Pictures by way of the Alaska Volcano Observatory.",
		PageLink: "FAA WeatherCams",
		Note:     "Not for flight planning: use the FAA's own WeatherCams site.",
		noAnswer: "The Alaska Volcano Observatory, which lists the FAA's weather cameras, didn't answer. Try again in a moment.",
		list: func(h *Handler, ctx context.Context) ([]webcams.Cam, error) {
			return h.weatherCamClient().WeatherCams(ctx)
		},
	},
	{
		Key: "volcanoes", Name: "Volcanoes", file: "webcams-volcanoes.json",
		// Like the weather cameras: listed with a picture in the last week,
		// so re-read daily; most send one every five to ten minutes. A
		// camera's state is its observatory's (webcams.observatory).
		maxAge: 24 * time.Hour, Refresh: 120, Every: "two minutes",
		states:     webcams.Cam.StateList,
		groupParam: "volcano", GroupWord: "volcano", GroupsWord: "volcanoes",
		groups:   camGroup,
		Intro:    "Cameras watching the volcanoes, from the U.S. Geological Survey's volcano observatories. A camera's picture updates every two minutes while you watch it; nothing is downloaded.",
		Credit:   "Cameras and pictures: the U.S. Geological Survey's volcano observatories.",
		PageLink: "USGS volcano hazards",
		noAnswer: "The U.S. Geological Survey, which lists the volcano cameras, didn't answer. Try again in a moment.",
		list:     listFrom("volcanoes", func(ua string) camLister { return webcams.NewUSGSClient(ua) }),
	},
	roadSource("ca", "CA", "Caltrans's traffic cameras across California", "Cameras and pictures: Caltrans.",
		"Caltrans QuickMap", "Caltrans didn't answer. Try again in a moment.",
		func(ua string) camLister { return webcams.NewCaltransClient(ua) }),
	roadSource("or", "OR", "Oregon's traffic cameras on TripCheck, the state's own and those cities and counties share there", "Cameras and pictures: the Oregon Department of Transportation's TripCheck, with the cities and counties that share cameras there.",
		"TripCheck", "Oregon's TripCheck didn't answer. Try again in a moment.",
		func(ua string) camLister { return webcams.NewTripCheckClient(ua) }),
	// WSDOT's "Use of travel information" policy grants display on condition
	// of this attribution, in its own words (read 2026-12-10).
	roadSource("wa", "WA", "The Washington State Department of Transportation's traffic and pass cameras", "Camera image provided by WSDOT.",
		"WSDOT cameras", "WSDOT didn't answer. Try again in a moment.",
		func(ua string) camLister { return webcams.NewWSDOTClient(ua) }),
}

// oneState is the states func of a source whose cameras are all in one state.
func oneState(code string) func(webcams.Cam) []string {
	return func(webcams.Cam) []string { return []string{code} }
}

// camGroup is a camera's one group: its volcano or road ("" → the other folder).
func camGroup(c webcams.Cam) []string {
	if c.Group == "" {
		return nil
	}
	return []string{c.Group}
}

// roadSource is one state's traffic cameras: listed by road, the list kept a
// week (Caltrans's is twelve requests and 11 MB), each picture reloaded every
// two minutes (Caltrans's change every five; 2026-12-10).
func roadSource(key, state, what, credit, pageLink, noAnswer string, real func(ua string) camLister) *webcamSource {
	return &webcamSource{
		Key: key, Name: "Roads", file: "webcams-" + key + ".json",
		maxAge: 7 * 24 * time.Hour, Refresh: 120, Every: "two minutes",
		states: oneState(state), home: state,
		groupParam: "road", GroupWord: "road", GroupsWord: "roads",
		groups: camGroup, groupLess: webcams.RoadLess,
		towns: true, fileV: 1, // 1: the cameras carry their town and exit
		Intro:    what + ", by town and by road. A camera's picture updates every two minutes while you watch it; nothing is downloaded.",
		Credit:   credit,
		PageLink: pageLink,
		noAnswer: noAnswer,
		list:     listFrom(key, real),
	}
}

// webcamSourceFor is the source ?src= names: "" is the parks, anything
// unknown is nil.
func webcamSourceFor(key string) *webcamSource {
	if key == "" {
		key = "nps"
	}
	for _, s := range webcamSources {
		if s.Key == key {
			return s
		}
	}
	return nil
}

// webcamListError is what the page says when the list can't be had.
func webcamListError(src *webcamSource, err error) string {
	if errors.Is(err, webcams.ErrBusy) {
		if wait := webcams.RetryAfter(err); wait > 0 {
			return "The National Park Service is turning away requests from this address. It says to wait " + aboutWait(wait) + " before asking again. A free key of your own, added in Settings → Integrations, gets around this."
		}
		return "The National Park Service is turning away requests from this address for now. Try again later, or add a free key of your own in Settings → Integrations."
	}
	return src.noAnswer
}

// aboutWait says a wait the way a person would: "about 11 hours".
func aboutWait(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return "about a minute"
	case d < 55*time.Minute:
		return fmt.Sprintf("about %d minutes", int(d.Round(time.Minute)/time.Minute))
	case d < 90*time.Minute:
		return "about an hour"
	}
	return fmt.Sprintf("about %d hours", int(d.Round(time.Hour)/time.Hour))
}

// webcamBusyDefault is how long a source that refused with no Retry-After
// is left alone.
const webcamBusyDefault = time.Hour

// clearWebcamBusy forgets a source's refusal: a new key is a new limit.
func (h *Handler) clearWebcamBusy(key string) {
	s := h.webcamStateFor(key)
	s.mu.Lock()
	s.busyUntil, s.busyCause = time.Time{}, nil
	s.mu.Unlock()
}

// webcamStates is one webcamState per source.
type webcamStates struct {
	mu  sync.Mutex
	src map[string]*webcamState
}

func (h *Handler) webcamStateFor(key string) *webcamState {
	h.webcams.mu.Lock()
	defer h.webcams.mu.Unlock()
	if h.webcams.src == nil {
		h.webcams.src = map[string]*webcamState{}
	}
	s := h.webcams.src[key]
	if s == nil {
		s = &webcamState{}
		h.webcams.src[key] = s
	}
	return s
}

// webcamState is a source's kept list and each camera's live answer.
type webcamState struct {
	mu         sync.Mutex
	cams       []webcams.Cam
	fetched    time.Time
	loaded     bool // the file has been read (or found missing)
	refreshing bool
	live       map[string]webcamLive
	// busyUntil is when a source that answered 429 may be asked again;
	// busyCause the error it answered with. Until then a visit with no list
	// is told how long is left, and nothing is asked.
	busyUntil time.Time
	busyCause error
	// outdated is a kept list in an older shape: shown only when a new one
	// can't be had.
	outdated []webcams.Cam
}

type webcamLive struct {
	webcams.Live
	at time.Time
}

// webcamFile is the kept list: the cameras, when they were fetched and the
// list's shape (webcamSource.fileV).
type webcamFile struct {
	V       int           `json:"v,omitempty"`
	Fetched time.Time     `json:"fetched"`
	Cams    []webcams.Cam `json:"cams"`
}

func (h *Handler) webcamListPath(src *webcamSource) string {
	return filepath.Join(h.cfg.DataDir, "cache", src.file)
}

// webcamCams is src's camera list: the kept one, fetched now when there is
// none, refreshed in the background when it is old.
func (h *Handler) webcamCams(ctx context.Context, src *webcamSource) ([]webcams.Cam, error) {
	s := h.webcamStateFor(src.Key)
	s.mu.Lock()
	if !s.loaded {
		s.loaded = true
		if b, err := os.ReadFile(h.webcamListPath(src)); err == nil {
			var f webcamFile
			if json.Unmarshal(b, &f) == nil && len(f.Cams) > 0 {
				if f.V == src.fileV {
					s.cams, s.fetched = f.Cams, f.Fetched
				} else {
					s.outdated = f.Cams
				}
			}
		}
	}
	cams, fetched := s.cams, s.fetched
	wait := time.Until(s.busyUntil)
	if len(cams) == 0 && wait > 0 {
		cause := s.busyCause
		s.mu.Unlock()
		return nil, webcams.NewBusyError(cause, wait)
	}
	stale := len(cams) > 0 && time.Since(fetched) > src.maxAge && !s.refreshing && wait <= 0
	if stale {
		s.refreshing = true
	}
	s.mu.Unlock()
	if stale {
		safego.Go("webcams refresh", func() {
			rctx, cancel := context.WithTimeout(h.bgCtx, 2*time.Minute)
			defer cancel()
			if _, err := h.fetchWebcams(rctx, src); err != nil {
				slog.Warn("webcams: refresh failed, keeping the old list", "src", src.Key, "err", err)
			}
			s.mu.Lock()
			s.refreshing = false
			s.mu.Unlock()
		})
	}
	if len(cams) > 0 {
		return cams, nil
	}
	cams, err := h.fetchWebcams(ctx, src)
	if err == nil {
		return cams, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cams) == 0 && len(s.outdated) > 0 {
		// Fetched at no time, so every visit tries again behind the page.
		slog.Warn("webcams: showing a list from an earlier version", "src", src.Key, "err", err)
		s.cams, s.fetched = s.outdated, time.Time{}
	}
	if len(s.cams) > 0 {
		return s.cams, nil
	}
	return nil, err
}

// fetchWebcams asks src for its list and keeps it.
func (h *Handler) fetchWebcams(ctx context.Context, src *webcamSource) ([]webcams.Cam, error) {
	cams, err := src.list(h, ctx)
	if err != nil {
		var busy *webcams.BusyError
		if errors.As(err, &busy) {
			wait := busy.Wait
			if wait <= 0 {
				wait = webcamBusyDefault
			}
			s := h.webcamStateFor(src.Key)
			s.mu.Lock()
			s.busyUntil, s.busyCause = time.Now().Add(wait), busy.Unwrap()
			s.mu.Unlock()
		}
		return nil, err
	}
	if len(cams) == 0 {
		return nil, errors.New("the source listed no cameras")
	}
	now := time.Now()
	if src.towns {
		placed, n, err := webcams.Locate(cams, src.home)
		if err != nil {
			slog.Error("webcams: couldn't read the town and exit tables", "src", src.Key, "err", err)
		}
		slog.Info("webcams: cameras placed", "src", src.Key, "cams", len(placed), "in_town", n.InTown,
			"nearest", n.Nearest, "none", n.None, "exits", n.Exits, "ms", time.Since(now).Milliseconds())
		cams = placed
	}
	s := h.webcamStateFor(src.Key)
	s.mu.Lock()
	s.cams, s.fetched, s.loaded, s.outdated = cams, now, true, nil
	s.mu.Unlock()
	if b, err := json.Marshal(webcamFile{V: src.fileV, Fetched: now, Cams: cams}); err == nil {
		path := h.webcamListPath(src)
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o755); err == nil {
			err = writeFileAtomic(dir, path, b)
		}
		if err != nil {
			slog.Warn("webcams: couldn't keep the list", "src", src.Key, "err", err)
		}
	}
	return cams, nil
}

// webcamLiveFor is what cam shows now: the picture its list names, else the
// one its page names, kept a while.
func (h *Handler) webcamLiveFor(ctx context.Context, src *webcamSource, cam webcams.Cam) (webcams.Live, error) {
	if src.live == nil {
		return webcams.Live{Image: cam.Image}, nil
	}
	id := cam.ID
	s := h.webcamStateFor(src.Key)
	s.mu.Lock()
	if l, ok := s.live[id]; ok && time.Since(l.at) < webcamLiveMaxAge {
		s.mu.Unlock()
		return l.Live, nil
	}
	s.mu.Unlock()
	l, err := src.live(h, ctx, id)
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
	// Place is the line under its name: where it is, and its exit unless the
	// card is under that exit's heading.
	Place string
	// Head is the heading above this card, on the first camera of an exit.
	Head string
}

// camPlace is where a camera is: the town it was placed in, else the park or
// place its list says.
func camPlace(c webcams.Cam) string {
	if c.Town != "" {
		return c.Town
	}
	return c.Park
}

// exitWords says a camera's exit: "Exit 122", "" for none.
func exitWords(c webcams.Cam) string {
	if c.Exit == 0 {
		return ""
	}
	return "Exit " + strconv.Itoa(c.Exit)
}

// webcamOther is the state, or the folder, of cameras the source gives none
// (the Park Service lists 13 of 241 with no park or state, 2026-12-10).
const webcamOther = "other"

// camStates is cam's states: its own, else Other.
func (s *webcamSource) camStates(c webcams.Cam) []string {
	if st := s.states(c); len(st) > 0 {
		return st
	}
	return []string{webcamOther}
}

// camGroups is cam's folders inside a state: its groups, else the other folder.
func (s *webcamSource) camGroups(c webcams.Cam) []string {
	if gs := s.groups(c); len(gs) > 0 {
		return gs
	}
	return []string{webcamOther}
}

// camTown is cam's town folder: its town, else the other folder.
func (s *webcamSource) camTown(c webcams.Cam) string {
	if c.Town == "" {
		return webcamOther
	}
	return c.Town
}

// folderName is a folder's name on the page.
func (s *webcamSource) folderName(g string) string {
	if g == webcamOther {
		return "Other"
	}
	return g
}

// stateName is a state folder's name.
func stateName(code string) string {
	if code == webcamOther {
		return "Other"
	}
	return webcams.StateName(code)
}

// webcamScope is where a Webcams page stands: every state, one state, one
// source in that state, or one folder of that source. A source with towns has
// two ways down: town → road, and (ByGroup) road alone across the state.
type webcamScope struct {
	State   string        // a state code or webcamOther; "" above the states
	Src     *webcamSource // nil above the sources
	Town    string        // "" above a source's towns, or going by group
	ByGroup bool          // a source with towns, listed by its groups instead
	Group   string        // "" above the source's folders
}

func (sc webcamScope) query() url.Values {
	q := url.Values{}
	if sc.State != "" {
		q.Set("state", sc.State)
	}
	if sc.Src != nil {
		q.Set("src", sc.Src.Key)
	}
	if sc.Town != "" {
		q.Set("town", sc.Town)
	}
	// ?road= with no town is by road already: links from before towns are.
	if sc.ByGroup && sc.Group == "" {
		q.Set("by", sc.Src.groupParam)
	}
	if sc.Group != "" {
		q.Set(sc.Src.groupParam, sc.Group)
	}
	return q
}

func (sc webcamScope) href() string {
	if q := sc.query().Encode(); q != "" {
		return webcamsPath + "?" + q
	}
	return webcamsPath
}

// levels is the scope's path from Webcams down to itself.
func (sc webcamScope) levels() []crumb {
	out := []crumb{{Label: "Webcams", Href: webcamsPath}}
	if sc.State != "" {
		out = append(out, crumb{Label: stateName(sc.State), Href: webcamScope{State: sc.State}.href()})
	}
	if sc.Src != nil {
		out = append(out, crumb{Label: sc.Src.Name, Href: webcamScope{State: sc.State, Src: sc.Src, ByGroup: sc.ByGroup}.href()})
	}
	if sc.Town != "" {
		out = append(out, crumb{Label: sc.Src.folderName(sc.Town), Href: webcamScope{State: sc.State, Src: sc.Src, Town: sc.Town}.href()})
	}
	if sc.Group != "" {
		out = append(out, crumb{Label: sc.Src.folderName(sc.Group), Href: sc.href()})
	}
	return out
}

// crumbs climb to the scope's parent, or to the scope itself when the page
// is below it (a search inside it, a camera in it).
func (sc webcamScope) crumbs(self bool) []crumb {
	lv := sc.levels()
	if !self {
		lv = lv[:len(lv)-1]
	}
	return append([]crumb{bcHome, bcFree}, lv...)
}

// heading is the scope's name over its page: a source is named with its
// state ("Roads in Oregon").
func (sc webcamScope) heading() string {
	switch {
	case sc.Group != "" && sc.Town != "":
		return sc.Src.folderName(sc.Group) + " in " + sc.Src.folderName(sc.Town)
	case sc.Group != "":
		return sc.Src.folderName(sc.Group)
	case sc.Town != "":
		return sc.Src.folderName(sc.Town)
	case sc.Src != nil && sc.State != webcamOther:
		return sc.Src.Name + " in " + stateName(sc.State)
	case sc.Src != nil:
		return sc.Src.Name
	case sc.State != "":
		return stateName(sc.State)
	}
	return "Webcams"
}

// holds is whether src's camera c is inside the scope.
func (sc webcamScope) holds(src *webcamSource, c webcams.Cam) bool {
	if sc.State != "" && !slices.Contains(src.camStates(c), sc.State) {
		return false
	}
	if sc.Src != nil && sc.Src != src {
		return false
	}
	if sc.Town != "" && src.camTown(c) != sc.Town {
		return false
	}
	return sc.Group == "" || slices.Contains(src.camGroups(c), sc.Group)
}

// srcCam is one camera and the source that lists it.
type srcCam struct {
	src *webcamSource
	cam webcams.Cam
}

// webcamList is one source's list as a page found it.
type webcamList struct {
	src  *webcamSource
	cams []webcams.Cam
	err  error
}

// webcamLists reads srcs' lists side by side: the first visit to Webcams
// asks every source at once rather than one after another.
func (h *Handler) webcamLists(ctx context.Context, srcs []*webcamSource) []webcamList {
	out := make([]webcamList, len(srcs))
	var wg sync.WaitGroup
	for i, s := range srcs {
		out[i].src = s
		wg.Add(1)
		safego.Go("webcams list", func() {
			defer wg.Done()
			out[i].cams, out[i].err = h.webcamCams(ctx, s)
		})
	}
	wg.Wait()
	return out
}

// webcamPill is one folder: a state, a source in a state, or a source's
// folder. Folders are pills; only a camera shows a picture.
type webcamPill struct {
	Name, Href, Count string
	// On marks the source a page is inside, in its state's row of sources;
	// its pill leads back up to the state.
	On bool
}

// pillsBy is one pill per key cams fall under, Other last, the rest by less
// (nil → by name).
func pillsBy(cams []srcCam, keys func(srcCam) []string, name func(string) string, href func(string) string, less func(a, b string) bool) []webcamPill {
	count := map[string]int{}
	for _, c := range cams {
		for _, k := range keys(c) {
			count[k]++
		}
	}
	codes := make([]string, 0, len(count))
	for k := range count {
		codes = append(codes, k)
	}
	slices.SortFunc(codes, func(a, b string) int {
		if (a == webcamOther) != (b == webcamOther) {
			if a == webcamOther {
				return 1
			}
			return -1
		}
		if less != nil {
			switch {
			case less(a, b):
				return -1
			case less(b, a):
				return 1
			}
		}
		return strings.Compare(name(a), name(b))
	})
	out := make([]webcamPill, len(codes))
	for i, k := range codes {
		out[i] = webcamPill{Name: name(k), Href: href(k), Count: thousands(count[k])}
	}
	return out
}

// webcamPillGroup is a run of town pills under their first letter ("" for
// Other, last).
type webcamPillGroup struct {
	Letter string
	Pills  []webcamPill
}

// byLetter splits pills in name order by first letter.
func byLetter(pills []webcamPill, other string) []webcamPillGroup {
	var out []webcamPillGroup
	for _, p := range pills {
		l := ""
		if p.Name != other {
			l = strings.ToUpper(string([]rune(p.Name)[:1]))
		}
		if len(out) == 0 || out[len(out)-1].Letter != l {
			out = append(out, webcamPillGroup{Letter: l})
		}
		g := &out[len(out)-1]
		g.Pills = append(g.Pills, p)
	}
	return out
}

// groupCount is how many of src's groups cams are in.
func groupCount(src *webcamSource, cams []srcCam) int {
	seen := map[string]bool{}
	for _, c := range cams {
		for _, g := range src.camGroups(c.cam) {
			seen[g] = true
		}
	}
	return len(seen)
}

// narrow is the cameras of cams inside sc.
func (sc webcamScope) narrow(cams []srcCam) []srcCam {
	kept := cams[:0]
	for _, c := range cams {
		if sc.holds(c.src, c.cam) {
			kept = append(kept, c)
		}
	}
	return kept
}

// searchExit is an exit asked for in a search: "exit 12", "Exit 41A".
var searchExit = regexp.MustCompile(`(?i)\bexit\s+(\d{1,3})[a-z]?\b`)

// folderOf is the one of cams' folders that the URL's value names (any case),
// "" when none does.
func folderOf(cams []srcCam, folders func(webcams.Cam) []string, v string) string {
	for _, c := range cams {
		for _, g := range folders(c.cam) {
			if strings.EqualFold(g, v) {
				return g
			}
		}
	}
	return ""
}

// stateParam is the state a URL names, as its code: any case.
func stateParam(v string) string {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, webcamOther) {
		return webcamOther
	}
	return strings.ToUpper(v)
}

// thousands is n with commas: "3,449".
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// countCams says a number of cameras: "1 camera", "3,449 cameras".
func countCams(n int) string {
	if n == 1 {
		return "1 camera"
	}
	return thousands(n) + " cameras"
}

// webcamHidden is one hidden input that keeps a search inside its scope.
type webcamHidden struct{ Name, Value string }

func (h *Handler) webcamsPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	qv := r.URL.Query()
	q := strings.TrimSpace(qv.Get("q"))
	if len([]rune(q)) < freeMinQuery {
		q = ""
	}
	var sc webcamScope
	if k := qv.Get("src"); k != "" {
		if sc.Src = webcamSourceFor(k); sc.Src == nil {
			http.NotFound(w, r)
			return
		}
	}
	sc.State = stateParam(qv.Get("state"))
	if sc.Src != nil && sc.State == "" {
		// A link from when each source had its own tab: the source in its
		// state, else every state.
		to := webcamsPath
		if sc.Src.home != "" {
			to = webcamScope{State: sc.Src.home, Src: sc.Src}.href()
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	// Every list, even inside one source: its state's row of sources stays
	// at the top of the page (Dan, 2026-12-10). Only the page's own source's
	// failure is a note there; another's just leaves the row.
	var notes []string
	var inScope, inState []srcCam
	for _, l := range h.webcamLists(ctx, webcamSources) {
		if l.err != nil {
			slog.Warn("webcams: list failed", "src", l.src.Key, "err", l.err)
			if sc.Src == nil || sc.Src == l.src {
				notes = append(notes, webcamListError(l.src, l.err))
			}
			continue
		}
		state := webcamScope{State: sc.State}
		for _, c := range l.cams {
			if sc.holds(l.src, c) {
				inScope = append(inScope, srcCam{l.src, c})
			}
			if sc.Src != nil && state.holds(l.src, c) {
				inState = append(inState, srcCam{l.src, c})
			}
		}
	}
	if src := sc.Src; src != nil && src.groupParam != "" {
		// A folder no camera is in leaves nothing in scope: 404 below.
		if v := strings.TrimSpace(qv.Get("town")); v != "" && src.towns {
			sc.Town = folderOf(inScope, func(c webcams.Cam) []string { return []string{src.camTown(c)} }, v)
			if inScope = sc.narrow(inScope); sc.Town == "" {
				inScope = nil
			}
		}
		if v := strings.TrimSpace(qv.Get(src.groupParam)); v != "" {
			sc.Group = folderOf(inScope, src.camGroups, v)
			if inScope = sc.narrow(inScope); sc.Group == "" {
				inScope = nil
			}
		}
		sc.ByGroup = src.towns && sc.Town == "" && (sc.Group != "" || qv.Get("by") == src.groupParam)
	}
	// oneRoad: every camera here is on one road, so exits can head them: a
	// road's page, or the page of a town with a single road, which opens on
	// its cameras.
	oneRoad := sc.Src != nil && sc.Src.towns && (sc.Group != "" || sc.Town != "" && groupCount(sc.Src, inScope) == 1)
	// A state, source or folder no camera is in is no page — unless a list
	// that might have held it couldn't be read.
	if sc.State != "" && len(inScope) == 0 && len(notes) == 0 {
		http.NotFound(w, r)
		return
	}
	var hidden []webcamHidden
	for k, v := range sc.query() {
		hidden = append(hidden, webcamHidden{k, v[0]})
	}
	slices.SortFunc(hidden, func(a, b webcamHidden) int { return strings.Compare(a.Name, b.Name) })
	data := map[string]any{
		"Breadcrumb": sc.crumbs(q != ""),
		"Title":      "Webcams",
		"Heading":    sc.heading(),
		"Q":          q,
		"Hidden":     hidden,
		"Notes":      notes,
		"Intro":      "Live cameras by state: the national parks, volcanoes, the FAA's weather cameras in Alaska, and road cameras in California, Oregon and Washington. A camera's picture updates while you watch it; nothing is downloaded.",
	}
	if sc.Src != nil {
		data["Intro"], data["Credit"], data["Note"] = sc.Src.Intro, sc.Src.Credit, sc.Src.Note
		// The state's row of sources, where the state's page has it: the
		// page's own marked, leading back up to the state; the others a
		// click away.
		row := sourcePills(inState, sc.State)
		own := webcamScope{State: sc.State, Src: sc.Src}.href()
		for i := range row {
			if row[i].Href == own {
				row[i].On, row[i].Href = true, webcamScope{State: sc.State}.href()
			}
		}
		data["SourceRow"], data["StateName"], data["StateCount"] = row, stateName(sc.State), countCams(len(inState))
	}
	if sc.State == "" {
		data["Placeholder"] = "Search every camera"
	} else {
		data["Placeholder"] = "Search in " + sc.heading()
	}
	if q == "" {
		var pills []webcamPill
		var word, words string
		switch {
		case sc.State == "":
			pills = pillsBy(inScope, func(c srcCam) []string { return c.src.camStates(c.cam) }, stateName,
				func(k string) string { return webcamScope{State: k}.href() }, nil)
			word, words = "state or territory", "states and territories"
		case sc.Src == nil:
			pills = sourcePills(inScope, sc.State)
		case sc.Src.towns && sc.Town == "" && !sc.ByGroup:
			pills = pillsBy(inScope, func(c srcCam) []string { return []string{c.src.camTown(c.cam)} }, sc.Src.folderName,
				func(k string) string { return webcamScope{State: sc.State, Src: sc.Src, Town: k}.href() }, nil)
			word, words = "town", "towns"
			data["PillGroups"] = byLetter(pills, sc.Src.folderName(webcamOther))
		case sc.Src.groups != nil && sc.Group == "" && !oneRoad:
			pills = pillsBy(inScope, func(c srcCam) []string { return c.src.camGroups(c.cam) }, sc.Src.folderName,
				func(k string) string {
					return webcamScope{State: sc.State, Src: sc.Src, Town: sc.Town, Group: k}.href()
				}, sc.Src.groupLess)
			word, words = sc.Src.GroupWord, sc.Src.GroupsWord
		}
		if pills != nil || (sc.Src == nil && len(inScope) == 0) {
			count := countCams(len(inScope))
			if len(pills) == 1 {
				words = word
			}
			if words != "" {
				count += fmt.Sprintf(" in %d %s", len(pills), words)
			}
			data["Pills"], data["Count"] = pills, count
			if sc.Src != nil && sc.Src.towns && sc.Town == "" {
				// By town | By road, on the two pages that list all of a state's.
				data["ByRoad"] = sc.ByGroup
				data["TownHref"] = webcamScope{State: sc.State, Src: sc.Src}.href()
				data["RoadHref"] = webcamScope{State: sc.State, Src: sc.Src, ByGroup: true}.href()
			}
			h.render(w, "webcams.html", data)
			return
		}
	}
	// Cameras: a source's state or folder, or a search inside the scope.
	picked := inScope
	if q != "" {
		wantExit := ""
		if m := searchExit.FindStringSubmatch(q); m != nil {
			wantExit = "Exit " + m[1]
		}
		words := strings.Fields(strings.ToLower(searchExit.ReplaceAllString(q, " ")))
		picked = nil
		for _, c := range inScope {
			if wantExit != "" && exitWords(c.cam) != wantExit {
				continue
			}
			hay := strings.ToLower(c.cam.Title + " " + camPlace(c.cam) + " " + c.cam.Group + " " + c.cam.Description)
			if !slices.ContainsFunc(words, func(wd string) bool { return !strings.Contains(hay, wd) }) {
				picked = append(picked, c)
			}
		}
	}
	nav, offset := paginate(pageParam(r), len(picked), webcamsPath)
	query := sc.query()
	if q != "" {
		query.Set("q", q)
	}
	nav.Query = template.URL(query.Encode())
	end := min(offset+listPageSize, len(picked))
	cards := make([]webcamCard, 0, end-offset)
	var credits []string
	exits, last := false, ""
	headed := q == "" && oneRoad && slices.ContainsFunc(picked, func(c srcCam) bool { return c.cam.Exit > 0 })
	for _, c := range picked[offset:end] {
		card := webcamCard{Cam: c.cam, Href: webcamViewHref(c.src, c.cam.ID, sc), Place: camPlace(c.cam)}
		at := exitWords(c.cam)
		exits = exits || at != ""
		if !headed && at != "" {
			card.Place += " · " + at
		}
		if headed {
			if at == "" {
				at = "Not near an exit"
			}
			if at != last {
				card.Head, last = at, at
			}
		}
		cards = append(cards, card)
		if sc.Src == nil && !slices.Contains(credits, c.src.Credit) {
			credits = append(credits, c.src.Credit)
		}
	}
	count := countCams(len(picked))
	if q != "" {
		count += " for “" + q + "”"
	}
	data["Cards"], data["Count"], data["Pager"] = cards, count, nav
	if exits {
		data["ExitCredit"], data["ExitCreditURL"] = webcams.ExitCredit, webcams.ExitCreditURL
	}
	if sc.Src == nil {
		data["Credits"] = credits
	}
	h.render(w, "webcams.html", data)
}

// sourcePills is a state's row of sources, in webcamSources order.
func sourcePills(cams []srcCam, state string) []webcamPill {
	return pillsBy(cams, func(c srcCam) []string { return []string{c.src.Key} },
		func(k string) string { return webcamSourceFor(k).Name },
		func(k string) string { return webcamScope{State: state, Src: webcamSourceFor(k)}.href() },
		func(a, b string) bool { return sourceIndex(a) < sourceIndex(b) })
}

// sourceIndex is a source's place in webcamSources: a state's folders keep
// that order (parks, weather, volcanoes, roads).
func sourceIndex(key string) int {
	return slices.IndexFunc(webcamSources, func(s *webcamSource) bool { return s.Key == key })
}

// webcamViewHref is a camera's page, opened from the scope from, whose state
// and folder its Back returns to.
func webcamViewHref(src *webcamSource, id string, from webcamScope) string {
	q := from.query()
	q.Set("id", id)
	q.Set("src", src.Key)
	return webcamsPath + "/view?" + q.Encode()
}

// pickOf is the one of have that the URL's value names (any case), else
// have's first.
func pickOf(have []string, v string) string {
	if j := slices.IndexFunc(have, func(g string) bool { return strings.EqualFold(g, v) }); v != "" && j >= 0 {
		return have[j]
	}
	return have[0]
}

func (h *Handler) webcamView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	qv := r.URL.Query()
	src := webcamSourceFor(qv.Get("src"))
	if src == nil {
		http.NotFound(w, r)
		return
	}
	id := qv.Get("id")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cams, err := h.webcamCams(ctx, src)
	if err != nil {
		slog.Warn("webcams: list failed", "src", src.Key, "err", err)
		http.Error(w, webcamListError(src, err), http.StatusBadGateway)
		return
	}
	// Only a camera the list holds reaches a request to its page.
	i := slices.IndexFunc(cams, func(c webcams.Cam) bool { return c.ID == id })
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	cam := cams[i]
	// Back climbs to the state and folder it was opened from, else its first.
	sc := webcamScope{State: pickOf(src.camStates(cam), stateParam(qv.Get("state"))), Src: src}
	switch road := qv.Get(src.groupParam); {
	case src.groups == nil:
	case src.towns && qv.Get("town") == "" && (road != "" || qv.Get("by") == src.groupParam):
		sc.ByGroup, sc.Group = true, pickOf(src.camGroups(cam), road)
	case src.towns:
		// A town with one road lists its cameras itself.
		sc.Town = src.camTown(cam)
		var in []srcCam
		for _, c := range cams {
			if sc.holds(src, c) {
				in = append(in, srcCam{src, c})
			}
		}
		if groupCount(src, in) > 1 {
			sc.Group = pickOf(src.camGroups(cam), road)
		}
	default:
		sc.Group = pickOf(src.camGroups(cam), road)
	}
	place := camPlace(cam)
	if src.towns && cam.Town != "" && cam.Group != "" {
		place += " · " + cam.Group
	}
	data := map[string]any{
		"Breadcrumb": itemTrail(sc.crumbs(true)),
		"Title":      cam.Title,
		"Cam":        cam,
		"Place":      place,
		"Source":     src,
		"Refresh":    src.Refresh,
	}
	if cam.Exit > 0 {
		data["Exit"], data["ExitCredit"], data["ExitCreditURL"] = cam.Exit, webcams.ExitCredit, webcams.ExitCreditURL
	}
	live, err := h.webcamLiveFor(ctx, src, cam)
	if err != nil {
		slog.Warn("webcams: camera page failed", "src", src.Key, "id", cam.ID, "err", err)
		data["LiveError"] = src.noAnswer
	}
	data["Live"] = live
	h.render(w, "webcam.html", data)
}
