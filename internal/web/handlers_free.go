package web

import "net/http"

// freeCollection is one tile on /free: a free collection Hespera can add
// from, and the existing page that does it. The hub only links — each
// collection's page stays under its media card, because that is the library
// an added item lands in.
type freeCollection struct {
	Key    string // the free-tabs partial's dot on this collection's page
	Name   string
	Source string
	Href   string
}

type freeSection struct {
	Title string
	Items []freeCollection
}

// freeSections is the whole hub, in display order. A new free collection is
// added here as well as under its media card; TestFreeResourcesLinksEveryFreeTab
// fails when a free tab exists that this list does not reach.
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
	}},
	{Title: "Watch", Items: []freeCollection{
		{Key: "movies", Name: "Open movies", Source: "The Blender Foundation", Href: "/movies/free"},
		{Key: "classic", Name: "Classic films", Source: "Public-domain features on the Internet Archive", Href: "/movies/free?src=classic"},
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
