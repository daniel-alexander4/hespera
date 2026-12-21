package web

import (
	"context"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
)

// freeHomeCap is how many cards each Recent row shows.
const freeHomeCap = 18

// freeKinds is what a collection's Free Resources libraries hold, by its key: the
// first is its main kind (the Added tab's paged grid); Classic films' second,
// TV, is its shorts and reels, kept as shows.
func freeKinds(key string) []string {
	switch key {
	case "books", "textbooks", "sheet", "comics":
		return []string{"books"}
	case "audiobooks":
		return []string{"audiobooks"}
	case "ocw", "prelinger", "soundies":
		return []string{"tv"}
	case "movies":
		return []string{"movies"}
	case "classic":
		return []string{"movies", "tv"}
	case "art":
		return []string{"photos"}
	}
	return nil
}

// freeHome serves /free/<key>: what has been added from one free collection,
// read from its own Free Resources library — the only place those items are
// listed (My TV, Movies, Books and Audiobooks leave them out). Recent is what
// was played and added lately, Added everything, Browse the catalog page.
// A streamed collection (old-time radio, concerts) keeps nothing on disk: its
// page is the shows followed.
func (h *Handler) freeHome(w http.ResponseWriter, r *http.Request) {
	col, ok := freeCollectionByKey(strings.TrimPrefix(r.URL.Path, "/free/"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if col.Live() {
		http.Redirect(w, r, col.Href, http.StatusFound)
		return
	}
	ctx := r.Context()
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      col.Name,
		"Col":        col,
	}
	if src := col.PodcastSource(); src != "" {
		shows, err := h.loadPodcasts(ctx, src)
		if err != nil {
			httpError(w, 500, "internal server error", "load followed shows failed", "handler", "freeHome", "key", col.Key, "err", err)
			return
		}
		data["Tabs"] = freeTabsState{Col: col, Tab: "following"}
		data["Podcasts"] = shows
		data["Deleted"] = r.URL.Query().Get("deleted")
		h.render(w, "free_home.html", data)
		return
	}
	tab := "recent"
	if r.URL.Query().Get("tab") == "added" {
		tab = "added"
	}
	data["Tabs"] = freeTabsState{Col: col, Tab: tab}
	data["Tab"] = tab
	scope := collectionScope(col.Key)
	kinds := freeKinds(col.Key)
	var err error
	if tab == "recent" {
		err = h.freeHomeRecent(ctx, scope, kinds, data)
	} else {
		var frag string
		frag, err = h.freeHomeAdded(ctx, scope, kinds, pageParam(r), col.Home(), data)
		if err == nil && r.URL.Query().Get("grid") == "1" {
			h.renderFragment(w, "free_home.html", frag, data["Grid"])
			return
		}
	}
	if err != nil {
		httpError(w, 500, "internal server error", "load free collection failed", "handler", "freeHome", "collection", col.Key, "err", err)
		return
	}
	data["Deleted"] = r.URL.Query().Get("deleted")
	h.render(w, "free_home.html", data)
}

// freeHomeRecent fills the Recent tab: Continue watching and Recently added
// for video, Recently added for books and audiobooks.
func (h *Handler) freeHomeRecent(ctx context.Context, scope libScope, kinds []string, data map[string]any) error {
	empty := true
	note := func(n int) {
		if n > 0 {
			empty = false
		}
	}
	for _, k := range kinds {
		switch k {
		case "tv":
			watching, err := h.recentTVSeries(ctx, scope, tvRecentlyWatchedQuery, freeHomeCap)
			if err != nil {
				return err
			}
			added, err := h.recentTVSeries(ctx, scope, tvRecentlyAddedQuery, freeHomeCap)
			if err != nil {
				return err
			}
			data["TVWatching"], data["TVAdded"] = watching, added
			note(len(watching) + len(added))
		case "movies":
			watching, err := h.loadMovieContinueWatching(ctx, scope, freeHomeCap)
			if err != nil {
				return err
			}
			added, err := h.loadMovieRecentlyAdded(ctx, scope, freeHomeCap)
			if err != nil {
				return err
			}
			data["MovieWatching"], data["MovieAdded"] = watching, added
			note(len(watching) + len(added))
		case "books":
			added, err := h.loadBookRecentlyAdded(ctx, scope, freeHomeCap)
			if err != nil {
				return err
			}
			data["BooksAdded"] = map[string]any{"Cards": added}
			note(len(added))
		case "audiobooks":
			added, err := h.loadAudiobookRecentlyAdded(ctx, scope, freeHomeCap)
			if err != nil {
				return err
			}
			data["AudiobooksAdded"] = map[string]any{"Cards": added}
			note(len(added))
		case "photos":
			// Newest first: a museum's picture carries no capture date, so
			// its taken_at is when it was added.
			f := photoFilters{Tab: "all", Order: "desc", Coll: scope.key}
			added, _, err := h.loadPhotoCardsAt(ctx, f, "", 1, freeHomeCap, "/free/"+scope.key)
			if err != nil {
				return err
			}
			data["PhotosAdded"] = map[string]any{"Cards": added, "Filters": f}
			note(len(added))
		}
	}
	data["Empty"] = empty
	return nil
}

// freeHomeAdded fills the Added tab: the main kind's grid, paged in place
// like the media homes', and for Classic films its shows as well. It returns
// the card define a ?grid=1 fragment renders, with data["Grid"] its dot.
func (h *Handler) freeHomeAdded(ctx context.Context, scope libScope, kinds []string, page int, base string, data map[string]any) (string, error) {
	pagedQuery := template.URL("tab=added")
	empty := true
	frag := ""
	for i, k := range kinds {
		main := i == 0
		switch k {
		case "tv":
			p := page
			if !main {
				p = 1
			}
			series, nav, unmatched, err := h.loadTVSeriesList(ctx, scope, p, base)
			if err != nil {
				return "", err
			}
			nav.Query = pagedQuery
			data["Series"], data["TVUnmatched"] = series, unmatched
			if main {
				data["SeriesPage"], data["Grid"], frag = nav, series, "tv-cards"
			}
			if len(series) > 0 {
				empty = false
			}
		case "movies":
			movies, nav, unmatched, err := h.loadMovieList(ctx, scope, page, base)
			if err != nil {
				return "", err
			}
			nav.Query = pagedQuery
			data["Movies"], data["MoviesPage"], data["MovieUnmatched"] = movies, nav, unmatched
			data["Grid"], frag = movies, "movie-cards"
			if len(movies) > 0 || unmatched > 0 {
				empty = false
			}
		case "books":
			cards, nav, _, err := h.bookCardsPage(ctx, scope, page, base)
			if err != nil {
				return "", err
			}
			nav.Query = pagedQuery
			grid := map[string]any{"Cards": cards}
			data["Books"], data["BooksPage"], data["Grid"], frag = grid, nav, grid, "book-cards"
			if len(cards) > 0 {
				empty = false
			}
		case "photos":
			f := photoFilters{Tab: "all", Order: "desc", Coll: scope.key}
			cards, nav, err := h.loadPhotoCardsAt(ctx, f, "", page, listPageSize, base)
			if err != nil {
				return "", err
			}
			nav.Query = pagedQuery
			grid := map[string]any{"Cards": cards, "Filters": f}
			data["Photos"], data["PhotosPage"], data["Grid"], frag = grid, nav, grid, "photo-cards"
			if len(cards) > 0 {
				empty = false
			}
		case "audiobooks":
			cards, nav, _, err := h.audiobookCardsPage(ctx, scope, page, base)
			if err != nil {
				return "", err
			}
			nav.Query = pagedQuery
			grid := map[string]any{"Cards": cards}
			data["Audiobooks"], data["AudiobooksPage"], data["Grid"], frag = grid, nav, grid, "audiobook-cards"
			if len(cards) > 0 {
				empty = false
			}
		}
	}
	if empty {
		slog.Debug("free home: nothing added", "base", base)
	}
	data["Empty"] = empty
	return frag, nil
}
