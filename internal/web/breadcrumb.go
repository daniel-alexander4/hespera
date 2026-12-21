package web

import (
	"context"
	"fmt"
)

// crumb is one hop in a page's breadcrumb trail. Every crumb is a link to an
// ancestor; the trail ends at the immediate parent (the current page is shown
// by the page's own <h1> right below). The layout renders `.Breadcrumb` above
// the content on every page that supplies one — in the content area (not the
// topbar), so it is visible and remote-focusable in couch mode too.
type crumb struct {
	Label string
	Href  string
	// Climb marks an item page's trail (set on the crumb of the page the item
	// is listed on): its Back climbs to the trail's last link at every scale,
	// where a list page's Back is a Home shortcut off the TV. The breadcrumb
	// partial renders it as data-couch-climb on the nav (couch.js).
	Climb bool
}

// Shared roots so every trail spells the top-level sections identically.
var (
	bcHome       = crumb{Label: "Home", Href: "/"}
	bcMusic      = crumb{Label: "Music", Href: "/music"}
	bcTV         = crumb{Label: "TV Shows", Href: "/tv"}
	bcMovies     = crumb{Label: "Movies", Href: "/movies"}
	bcBooks      = crumb{Label: "Books", Href: "/books"}
	bcAudiobooks = crumb{Label: "Audiobooks", Href: "/audiobooks"}
	bcPhotos     = crumb{Label: "Home Media", Href: "/photos"}
	bcPodcasts   = crumb{Label: "Podcasts", Href: "/podcasts"}
	bcSettings   = crumb{Label: "Settings", Href: "/settings"}
	// Every free collection's page sits under the Free Resources hub, however
	// it was reached (a media card's tab links to it too): one parent per page.
	bcFree = crumb{Label: "Free Resources", Href: "/free"}
)

// bcArtist builds the crumb linking to a local artist page.
func bcArtist(id int64, name string) crumb {
	return crumb{Label: name, Href: fmt.Sprintf("/music/artist/%d", id)}
}

// bcAlbum builds the crumb linking to a local album page.
func bcAlbum(id int64, title string) crumb {
	return crumb{Label: title, Href: fmt.Sprintf("/music/album/%d", id)}
}

// bcSeries builds the crumb linking to a local TV series page. The series id is
// the string TMDB id carried on tv_series_identities.series_id.
func bcSeries(id, name string) crumb {
	return crumb{Label: name, Href: "/tv/series/" + id}
}

// shelfCrumbs is the trail up to the page an item is listed on: its media
// type's page (own) for the household's own media, or — for anything added
// from Free Resources, whose items are listed only on their collection's page —
// Home › Free Resources › <collection>. coll is the item's libraries.collection.
// On the TV the last crumb is where the remote's Back goes, so a classic film
// climbs to Classic films, never to Movies.
func shelfCrumbs(coll string, own crumb) []crumb {
	own.Climb = true
	if col, ok := freeCollectionByKey(coll); ok {
		return []crumb{bcHome, bcFree, {Label: col.Name, Href: col.Home(), Climb: true}}
	}
	return []crumb{bcHome, own}
}

// itemTrail marks a trail built by hand as an item page's (a camera, a
// course, a work's page): Back climbs it at every scale, as shelfCrumbs' do.
func itemTrail(c []crumb) []crumb {
	if len(c) > 0 {
		c[len(c)-1].Climb = true
	}
	return c
}

// climbs reports whether a trail is an item page's (template func for the
// breadcrumb partial).
func climbs(c []crumb) bool {
	for _, x := range c {
		if x.Climb {
			return true
		}
	}
	return false
}

// shelf is the last crumb of shelfCrumbs: the page an item is listed on.
func shelf(coll string, own crumb) crumb {
	c := shelfCrumbs(coll, own)
	return c[len(c)-1]
}

// collectionOf runs a query that answers one libraries.collection value; any
// failure (no row) reads as the household's own ("").
func (h *Handler) collectionOf(ctx context.Context, query string, args ...any) string {
	var coll string
	if h.db.QueryRowContext(ctx, query, args...).Scan(&coll) != nil {
		return ""
	}
	return coll
}

// The collection lookups, one per kind of item page. A film or show with
// files in more than one library takes the household's own first (” sorts
// first), so it climbs to where it is listed for the household.
const (
	movieCollectionQuery = `SELECT l.collection FROM movie_files f JOIN libraries l ON l.id = f.library_id
WHERE f.tmdb_id = ? AND f.match_status = 'matched' ORDER BY l.collection LIMIT 1`
	movieFileCollectionQuery = `SELECT l.collection FROM movie_files f JOIN libraries l ON l.id = f.library_id WHERE f.id = ?`
	seriesCollectionQuery    = `SELECT l.collection FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id JOIN libraries l ON l.id = f.library_id
WHERE i.series_id = ? AND i.status = 'matched' ORDER BY l.collection LIMIT 1`
	bookCollectionQuery      = `SELECT l.collection FROM books b JOIN libraries l ON l.id = b.library_id WHERE b.id = ?`
	audiobookCollectionQuery = `SELECT l.collection FROM audiobooks a JOIN libraries l ON l.id = a.library_id WHERE a.id = ?`
)

// podcastCollection is the Free Resources collection a followed show belongs to,
// by its podcasts.source: old-time radio and concerts are followed on their
// own pages; a feed ("rss") is the household's own Podcasts.
func podcastCollection(source string) string {
	switch source {
	case podcastSourceArchive:
		return "radio"
	case podcastSourceConcert:
		return "concerts"
	}
	return ""
}
