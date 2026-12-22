package web

import "net/http"

// freeCollection is one tile on /free: a free collection Hespera can add
// from. Its home is /free/<Key> (handlers_free_home.go: what has been added,
// in the collection's own Free Resources library); Href is the catalog page that
// adds from it, the home's Browse tab.
type freeCollection struct {
	Key    string // the free-tabs partial's dot on this collection's page
	Name   string
	Source string
	Href   string
}

// Home is the collection's own page. A live collection (webcams) adds
// nothing and follows nothing, so it has no page of its own: its home is
// its catalog.
func (c freeCollection) Home() string {
	if c.Live() {
		return c.Href
	}
	return "/free/" + c.Key
}

// Live is whether the collection is watched where it is, with nothing added
// or followed: Webcams.
func (c freeCollection) Live() bool { return c.Key == "webcams" }

// PodcastSource is the podcasts.source a streamed collection's shows carry
// (old-time radio, concerts): it keeps nothing on disk, so its home is the
// shows followed. "" for every collection that adds files to a library.
func (c freeCollection) PodcastSource() string {
	switch c.Key {
	case "radio":
		return podcastSourceArchive
	case "concerts":
		return podcastSourceConcert
	}
	return ""
}

// Streamed is whether the collection plays from its source and keeps nothing.
func (c freeCollection) Streamed() bool { return c.PodcastSource() != "" }

// freeCollectionByKey is the collection with that key.
func freeCollectionByKey(key string) (freeCollection, bool) {
	for _, c := range freeCollections() {
		if c.Key == key {
			return c, true
		}
	}
	return freeCollection{}, false
}

// freeTabsState is what the collection's tab row (Recent / Added / Browse,
// or Following / Browse for a streamed collection) is given: the collection and the tab on.
type freeTabsState struct {
	Col freeCollection
	Tab string
}

type freeSection struct {
	Title string
	Items []freeCollection
}

// freeSections is the whole hub, in display order, and the only way in: no
// media page links to a free collection. A new free collection is added here;
// TestFreeResourcesLinksEveryFreeTab fails when a free tab exists that this
// list does not reach.
var freeSections = []freeSection{
	{Title: "Education", Items: []freeCollection{
		{Key: "textbooks", Name: "Textbooks", Source: "OpenStax and the Open Textbook Library", Href: "/books/textbooks"},
		{Key: "ocw", Name: "College courses", Source: "MIT, Yale, Harvard CS50 and Stanford", Href: "/tv/free?src=ocw"},
		{Key: "sheet", Name: "Sheet music", Source: "Mutopia, IMSLP and CPDL", Href: "/books/sheet"},
		{Key: "prelinger", Name: "Archive films", Source: "The Prelinger Archives", Href: "/tv/free?src=prelinger"},
	}},
	{Title: "Read and listen", Items: []freeCollection{
		{Key: "books", Name: "Free books", Source: "Project Gutenberg", Href: "/books/free"},
		{Key: "audiobooks", Name: "Free audiobooks", Source: "LibriVox and Open Yale Courses", Href: "/audiobooks/free"},
		{Key: "comics", Name: "Comics", Source: "Pepper&Carrot, the Internet Archive and more", Href: "/books/comics"},
		{Key: "radio", Name: "Old-time radio", Source: "The Old Time Radio Researchers on the Internet Archive", Href: "/podcasts/radio"},
		{Key: "concerts", Name: "Concerts", Source: "The Live Music Archive on the Internet Archive", Href: concertsPath},
	}},
	{Title: "Watch", Items: []freeCollection{
		{Key: "movies", Name: "Open movies", Source: "The Blender Foundation", Href: "/movies/free"},
		{Key: "classic", Name: "Classic films", Source: "Public-domain features on the Internet Archive", Href: "/movies/free?src=classic"},
		{Key: "soundies", Name: "Soundies", Source: "1940s jukebox music films and Snader Telescriptions", Href: "/tv/free?src=soundies"},
		{Key: "webcams", Name: "Webcams", Source: "Live cameras in national parks, on volcanoes, at Alaska's airports and on West Coast roads", Href: webcamsPath},
		{Key: "art", Name: "Museum art", Source: "The Art Institute of Chicago and The Met", Href: "/photos/art"},
	}},
}

// freeCollections is every collection in hub order, for the free-tabs bar
// each collection's page carries (partials_free.html): a free page's
// neighbours are the other free collections, not its media type's tabs.
func freeCollections() []freeCollection {
	var all []freeCollection
	for _, s := range freeSections {
		all = append(all, s.Items...)
	}
	return all
}

// freeResources serves /free, the Free Resources hub behind the home card.
// The mux registers "/free" as an exact path, so /free/anything never gets here.
func (h *Handler) freeResources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	h.render(w, "free_resources.html", map[string]any{
		"Breadcrumb": []crumb{bcHome},
		"Title":      "Free Resources",
		"Sections":   freeSections,
	})
}
