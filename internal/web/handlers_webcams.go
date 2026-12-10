package web

// Open Media → Webcams, six sources picked by ?src=. "nps" (the default): the
// National Park Service's cameras, listed by its Data API (one request for
// every camera) and refreshed weekly; a camera's page reads its nps.gov page
// once for the picture it refreshes. "weather": the FAA's Alaska weather
// cameras from the Alaska Volcano Observatory's list, refreshed daily, whose
// pictures the list names. "volcanoes" (USGS, daily) and "ca", "or", "wa"
// (each state's traffic cameras, weekly) are list-only too. Each list is kept in DataDir/cache and
// the browser loads the picture straight from its host every Refresh seconds
// (webcam.js). Nothing is downloaded or kept in a library. Rules:
// internal/webcams/CLAUDE.md.
//
// Nothing here contacts a source before the user opens its page.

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
	"slices"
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
// is kept, and the words its pages use.
type webcamSource struct {
	Key, Name string
	// file is the kept list's name under DataDir/cache; maxAge how old it
	// may grow before a visit refreshes it in the background.
	file   string
	maxAge time.Duration
	// Refresh is how often the browser reloads a live picture, in seconds;
	// Every says it in words.
	Refresh int
	Every   string
	// The list opens on one folder per group: a state or territory for
	// the parks, a place for the weather cameras (all in Alaska), a volcano,
	// a road for each state's traffic cameras. groupParam names the folder
	// in the URL, GroupsWord says the folders in a heading, groups is a
	// camera's folders (several for a park that spans states), groupName a
	// folder's name, and groupLess the folders' order (nil → by name).
	groupParam, GroupsWord     string
	groups                     func(webcams.Cam) []string
	groupName                  func(string) string
	groupLess                  func(a, b string) bool
	Placeholder, Intro, Credit string
	PageLink, Note             string
	noAnswer                   string
	list                       func(h *Handler, ctx context.Context) ([]webcams.Cam, error)
	// live reads a camera's page for its picture; nil when the list names it.
	live func(h *Handler, ctx context.Context, id string) (webcams.Live, error)
	// underKey and underGroup put a source inside another source's folder
	// instead of on a tab of its own: the FAA's weather cameras are a folder
	// in the parks' Alaska folder (Dan, 2026-12-10).
	underKey, underGroup string
}

// parent is the source whose folder holds s, nil for a source with its own tab.
func (s *webcamSource) parent() *webcamSource {
	if s.underKey == "" {
		return nil
	}
	return webcamSourceFor(s.underKey)
}

// rootCrumbs are the crumbs above s's own list: Open Media for a tab, and
// for a source in another's folder, that tab and that folder too.
func (s *webcamSource) rootCrumbs() []crumb {
	if p := s.parent(); p != nil {
		return []crumb{bcHome, bcFree, {"Webcams", p.href()}, {p.folderName(s.underGroup), p.folderHref(s.underGroup)}}
	}
	return []crumb{bcHome, bcFree}
}

// homeCrumb is s's own list.
func (s *webcamSource) homeCrumb() crumb {
	if s.parent() != nil {
		return crumb{s.Name, s.href()}
	}
	return crumb{"Webcams", s.href()}
}

// heading is the title over s's folders.
func (s *webcamSource) heading() string {
	if s.parent() != nil {
		return s.Name
	}
	return "Webcams"
}

// subFolders are the sources kept in src's folder group ("" → every folder),
// each a folder card: its count and first still from its own list, or a bare
// card when that list can't be had.
func (h *Handler) subFolders(ctx context.Context, src *webcamSource, group string) []webcamFolder {
	var out []webcamFolder
	for _, s := range webcamSources {
		if s.underKey != src.Key || (group != "" && !strings.EqualFold(s.underGroup, group)) {
			continue
		}
		f := webcamFolder{Code: s.Key, Name: s.Name, Href: s.href()}
		if cams, err := h.webcamCams(ctx, s); err == nil {
			f.Count = len(cams)
			for _, c := range cams {
				if c.Photo != "" {
					f.Photo = c.Photo
					break
				}
			}
		} else {
			slog.Warn("webcams: list failed", "src", s.Key, "err", err)
		}
		out = append(out, f)
	}
	return out
}

var webcamSources = []*webcamSource{
	{
		Key: "nps", Name: "National parks", file: "webcams-nps.json",
		// The Park Service changes its list rarely; its own page reloads a
		// picture every minute.
		maxAge: 7 * 24 * time.Hour, Refresh: 60, Every: "minute",
		groupParam: "state", GroupsWord: "states and territories",
		groups: webcams.Cam.StateList, groupName: webcams.StateName,
		Placeholder: "Search by camera or park",
		Intro:       "Live cameras in the national parks, from the National Park Service. A camera's picture updates every minute while you watch it; nothing is downloaded.",
		Credit:      "Cameras and pictures: the U.S. National Park Service.",
		PageLink:    "This camera on nps.gov",
		noAnswer:    "The National Park Service didn't answer. Try again in a moment.",
		list:        func(h *Handler, ctx context.Context) ([]webcams.Cam, error) { return h.webcamClient(ctx).Cams(ctx) },
		live: func(h *Handler, ctx context.Context, id string) (webcams.Live, error) {
			return h.webcamClient(ctx).Live(ctx, id)
		},
	},
	{
		Key: "weather", Name: "FAA weather", file: "webcams-weather.json",
		underKey: "nps", underGroup: "AK",
		// A camera listed is one with a picture in the last week, so the
		// list is re-read daily; the cameras send a picture about every ten
		// minutes (measured 2026-12-10), so a two-minute reload misses little.
		maxAge: 24 * time.Hour, Refresh: 120, Every: "two minutes",
		groupParam: "place", GroupsWord: "places",
		groups:      func(c webcams.Cam) []string { return []string{c.Park} },
		groupName:   func(g string) string { return g },
		Placeholder: "Search by place or volcano",
		Intro:       "The FAA's weather cameras at Alaska's airports and mountain passes, several looking different ways from each place. A camera's picture updates every two minutes while you watch it; nothing is downloaded.",
		Credit:      "Cameras: FAA WeatherCams. Pictures by way of the Alaska Volcano Observatory.",
		PageLink:    "FAA WeatherCams",
		Note:        "Not for flight planning: use the FAA's own WeatherCams site.",
		noAnswer:    "The Alaska Volcano Observatory, which lists these cameras, didn't answer. Try again in a moment.",
		list: func(h *Handler, ctx context.Context) ([]webcams.Cam, error) {
			return h.weatherCamClient().WeatherCams(ctx)
		},
	},
	{
		Key: "volcanoes", Name: "Volcanoes", file: "webcams-volcanoes.json",
		// Like the weather cameras: listed with a picture in the last week,
		// so re-read daily; most send one every five to ten minutes.
		maxAge: 24 * time.Hour, Refresh: 120, Every: "two minutes",
		groupParam: "volcano", GroupsWord: "volcanoes",
		groups: camGroup, groupName: sameName,
		Placeholder: "Search by volcano or camera",
		Intro:       "Cameras watching the volcanoes of Alaska, the Cascades and Hawaii, from the U.S. Geological Survey's volcano observatories. A camera's picture updates every two minutes while you watch it; nothing is downloaded.",
		Credit:      "Cameras and pictures: the U.S. Geological Survey's Alaska, Cascades and Hawaiian volcano observatories.",
		PageLink:    "USGS volcano hazards",
		noAnswer:    "The U.S. Geological Survey, which lists these cameras, didn't answer. Try again in a moment.",
		list:        listFrom("volcanoes", func(ua string) camLister { return webcams.NewUSGSClient(ua) }),
	},
	roadSource("ca", "California roads", "Caltrans's traffic cameras across California", "Cameras and pictures: Caltrans.",
		"Caltrans QuickMap", "Caltrans didn't answer. Try again in a moment.",
		func(ua string) camLister { return webcams.NewCaltransClient(ua) }),
	roadSource("or", "Oregon roads", "Oregon's traffic cameras on TripCheck, the state's own and those cities and counties share there", "Cameras and pictures: the Oregon Department of Transportation's TripCheck, with the cities and counties that share cameras there.",
		"TripCheck", "Oregon's TripCheck didn't answer. Try again in a moment.",
		func(ua string) camLister { return webcams.NewTripCheckClient(ua) }),
	roadSource("wa", "Washington roads", "The Washington State Department of Transportation's traffic and pass cameras", "Camera image provided by WSDOT.",
		"WSDOT cameras", "WSDOT didn't answer. Try again in a moment.",
		func(ua string) camLister { return webcams.NewWSDOTClient(ua) }),
}

// camGroup is a camera's one group: its volcano or road ("" → the other folder).
func camGroup(c webcams.Cam) []string {
	if c.Group == "" {
		return nil
	}
	return []string{c.Group}
}

// sameName is a folder named by its own code (a place, a volcano, a road).
func sameName(g string) string { return g }

// roadSource is one state's traffic cameras: listed by road, the list kept a
// week (Caltrans's is twelve requests and 11 MB), each picture reloaded every
// two minutes (Caltrans's change every five; 2026-12-10).
func roadSource(key, name, what, credit, pageLink, noAnswer string, real func(ua string) camLister) *webcamSource {
	return &webcamSource{
		Key: key, Name: name, file: "webcams-" + key + ".json",
		maxAge: 7 * 24 * time.Hour, Refresh: 120, Every: "two minutes",
		groupParam: "road", GroupsWord: "roads",
		groups: camGroup, groupName: sameName, groupLess: webcams.RoadLess,
		Placeholder: "Search by road or place",
		Intro:       what + ", by road. A camera's picture updates every two minutes while you watch it; nothing is downloaded.",
		Credit:      credit,
		PageLink:    pageLink,
		noAnswer:    noAnswer,
		list:        listFrom(key, real),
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

// href is the source's list page.
func (s *webcamSource) href() string {
	if s.Key == "nps" {
		return webcamsPath
	}
	return webcamsPath + "?src=" + s.Key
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
				s.cams, s.fetched = f.Cams, f.Fetched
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
	return h.fetchWebcams(ctx, src)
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
	s := h.webcamStateFor(src.Key)
	s.mu.Lock()
	s.cams, s.fetched, s.loaded = cams, now, true
	s.mu.Unlock()
	if b, err := json.Marshal(webcamFile{Fetched: now, Cams: cams}); err == nil {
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
}

// webcamOther is the folder of cameras the source gives no group (the Park
// Service lists 13 of 241 with no park or state, 2026-12-10).
const webcamOther = "other"

// camGroups is cam's folders: its groups, else the other folder.
func (s *webcamSource) camGroups(c webcams.Cam) []string {
	if gs := s.groups(c); len(gs) > 0 {
		return gs
	}
	return []string{webcamOther}
}

// folderName is a folder's name on the page.
func (s *webcamSource) folderName(g string) string {
	if g == webcamOther {
		return "Other"
	}
	return s.groupName(g)
}

// folderHref is a folder's page.
func (s *webcamSource) folderHref(g string) string {
	q := url.Values{s.groupParam: {g}}
	if s.Key != "nps" {
		q.Set("src", s.Key)
	}
	return webcamsPath + "?" + q.Encode()
}

// webcamFolder is one folder on the list's first page.
type webcamFolder struct {
	Code, Name, Href, Photo string
	Count                   int
}

// webcamFolders is every folder cams fill, by name, Other last; each
// shows the first of its cameras that has a still.
func webcamFolders(src *webcamSource, cams []webcams.Cam) []webcamFolder {
	byCode := map[string]*webcamFolder{}
	for _, c := range cams {
		for _, g := range src.camGroups(c) {
			f := byCode[g]
			if f == nil {
				f = &webcamFolder{Code: g, Name: src.folderName(g), Href: src.folderHref(g)}
				byCode[g] = f
			}
			f.Count++
			if f.Photo == "" {
				f.Photo = c.Photo
			}
		}
	}
	out := make([]webcamFolder, 0, len(byCode))
	for _, f := range byCode {
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b webcamFolder) int {
		if (a.Code == webcamOther) != (b.Code == webcamOther) {
			if a.Code == webcamOther {
				return 1
			}
			return -1
		}
		if src.groupLess != nil {
			switch {
			case src.groupLess(a.Code, b.Code):
				return -1
			case src.groupLess(b.Code, a.Code):
				return 1
			}
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// folderOf is the folder among cams' groups that the URL's value names
// (any case), "" when none does.
func folderOf(src *webcamSource, cams []webcams.Cam, v string) string {
	if v == "" {
		return ""
	}
	for _, c := range cams {
		for _, g := range src.camGroups(c) {
			if strings.EqualFold(g, v) {
				return g
			}
		}
	}
	return ""
}

// webcamTab is one entry of the source row.
type webcamTab struct {
	Key, Name, Href string
	On              bool
}

func webcamTabs(cur *webcamSource) []webcamTab {
	out := make([]webcamTab, 0, len(webcamSources))
	for _, s := range webcamSources {
		if s.underKey != "" {
			continue // its folder is in another tab's list
		}
		out = append(out, webcamTab{Key: s.Key, Name: s.Name, Href: s.href(), On: s == cur || cur.parent() == s})
	}
	return out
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
	src := webcamSourceFor(r.URL.Query().Get("src"))
	if src == nil {
		http.NotFound(w, r)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) < freeMinQuery {
		q = ""
	}
	asked := strings.TrimSpace(r.URL.Query().Get(src.groupParam))
	data := map[string]any{
		"Breadcrumb": src.rootCrumbs(),
		"Title":      "Webcams",
		"Heading":    src.heading(),
		"Q":          q,
		"Source":     src,
		"Tabs":       webcamTabs(src),
		"GroupParam": src.groupParam,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cams, err := h.webcamCams(ctx, src)
	if err != nil {
		slog.Warn("webcams: list failed", "src", src.Key, "err", err)
		data["ListError"] = webcamListError(src, err)
		// A folder kept inside this list stays reachable when the list isn't.
		data["SubFolders"] = h.subFolders(ctx, src, "")
		h.render(w, "webcams.html", data)
		return
	}
	group := folderOf(src, cams, asked)
	if asked != "" && group == "" {
		http.NotFound(w, r)
		return
	}
	if group != "" || q != "" {
		// Inside a folder, or a search across them: Back climbs to the folders.
		data["Breadcrumb"] = append(src.rootCrumbs(), src.homeCrumb())
	}
	if group != "" && q == "" {
		data["SubFolders"] = h.subFolders(ctx, src, group)
	}
	if group == "" && q == "" {
		data["Folders"] = webcamFolders(src, cams)
		data["Total"] = len(cams)
		h.render(w, "webcams.html", data)
		return
	}
	data["Group"] = group
	data["GroupName"] = src.folderName(group)
	var picked []webcams.Cam
	words := strings.Fields(strings.ToLower(q))
	for _, c := range cams {
		if group != "" && !slices.Contains(src.camGroups(c), group) {
			continue
		}
		hay := strings.ToLower(c.Title + " " + c.Park + " " + c.Group + " " + c.Description)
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
	nav, offset := paginate(pageParam(r), len(picked), webcamsPath)
	query := url.Values{"q": {q}, src.groupParam: {group}}
	if src.Key != "nps" {
		query.Set("src", src.Key)
	}
	for k, v := range query {
		if v[0] == "" {
			delete(query, k)
		}
	}
	nav.Query = template.URL(query.Encode())
	end := min(offset+listPageSize, len(picked))
	cards := make([]webcamCard, 0, end-offset)
	for _, c := range picked[offset:end] {
		cards = append(cards, webcamCard{Cam: c, Href: webcamViewHref(src, c.ID, group)})
	}
	data["Cards"] = cards
	data["Total"] = len(picked)
	data["Pager"] = nav
	h.render(w, "webcams.html", data)
}

// webcamViewHref is a camera's page, opened from folder group ("" from a
// search), which its Back returns to.
func webcamViewHref(src *webcamSource, id, group string) string {
	q := url.Values{"id": {id}}
	if src.Key != "nps" {
		q.Set("src", src.Key)
	}
	if group != "" {
		q.Set(src.groupParam, group)
	}
	return webcamsPath + "/view?" + q.Encode()
}

func (h *Handler) webcamView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	src := webcamSourceFor(r.URL.Query().Get("src"))
	if src == nil {
		http.NotFound(w, r)
		return
	}
	id := r.URL.Query().Get("id")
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
	// Back climbs to the folder it was opened from, else its first one.
	gs := src.camGroups(cam)
	folder := gs[0]
	if v := r.URL.Query().Get(src.groupParam); v != "" {
		if j := slices.IndexFunc(gs, func(g string) bool { return strings.EqualFold(g, v) }); j >= 0 {
			folder = gs[j]
		}
	}
	data := map[string]any{
		"Breadcrumb": append(src.rootCrumbs(), src.homeCrumb(), crumb{src.folderName(folder), src.folderHref(folder)}),
		"Title":      cam.Title,
		"Cam":        cam,
		"Source":     src,
		"Refresh":    src.Refresh,
	}
	live, err := h.webcamLiveFor(ctx, src, cam)
	if err != nil {
		slog.Warn("webcams: camera page failed", "src", src.Key, "id", cam.ID, "err", err)
		data["LiveError"] = src.noAnswer
	}
	data["Live"] = live
	h.render(w, "webcam.html", data)
}
