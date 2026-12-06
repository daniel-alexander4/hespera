package web

import "net/http"

// freeCollection is one tile on /free: a free collection Hespera can add
// from, and the existing page that does it. The hub only links — each
// collection's page stays under its media card, because that is the library
// an added item lands in.
type freeCollection struct {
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
		{Name: "Textbooks", Source: "OpenStax and the Open Textbook Library", Href: "/books/textbooks"},
		{Name: "College courses", Source: "MIT OpenCourseWare", Href: "/tv/free?src=ocw"},
		{Name: "Sheet music", Source: "Mutopia, IMSLP and CPDL", Href: "/books/sheet"},
		{Name: "Archive films", Source: "The Prelinger Archives", Href: "/tv/free?src=prelinger"},
	}},
	{Title: "Read and listen", Items: []freeCollection{
		{Name: "Free books", Source: "Project Gutenberg", Href: "/books/free"},
		{Name: "Free audiobooks", Source: "LibriVox", Href: "/audiobooks/free"},
		{Name: "Comics", Source: "Pepper&Carrot, the Internet Archive and more", Href: "/books/comics"},
	}},
	{Title: "Watch", Items: []freeCollection{
		{Name: "Open movies", Source: "The Blender Foundation", Href: "/movies/free"},
	}},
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
