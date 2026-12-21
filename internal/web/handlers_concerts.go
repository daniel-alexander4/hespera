package web

// Free Resources → Concerts: the Live Music Archive (archive.org's etree
// collection). Follow reads a recording's files and stores it as a podcast
// show (source 'concert') whose episodes are its tracks in set order; they
// stream from the archive through /stream/episode/{id} like any podcast
// episode. Nothing is downloaded and no library is involved — the shape of
// old-time radio (handlers_podcasts_radio.go), whose plumbing this shares.
// Rules: internal/concerts/CLAUDE.md.
//
// Nothing here contacts archive.org before the user opens the page.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"hespera/internal/concerts"
	"hespera/internal/iarchive"
	"hespera/internal/podcast"
)

const concertsPath = "/podcasts/concerts"

// concertFetcher is the seam between the handlers and archive.org. A Handler
// field so no test makes a live request.
type concertFetcher interface {
	Search(ctx context.Context, q, order string, n, page int) ([]concerts.Show, int, error)
	Lookup(ctx context.Context, id string) (concerts.Show, bool, error)
	Feed(ctx context.Context, id string) (*podcast.Feed, string, error)
}

func (h *Handler) concertsClient() concertFetcher {
	if h.concertSrc != nil {
		return h.concertSrc
	}
	return concerts.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// concertCard is one recording on the page; ShowID is its show once followed.
type concertCard struct {
	ID, Title, Band, Year, Cover, Back string
	Downloads                          int64
	ShowID                             int64
}

// DownloadsText is the download count with thousands marked.
func (c concertCard) DownloadsText() string { return freeShowCount(c.Downloads) }

// concertCols is the list view. The order is the archive's search over every
// recording; with no ?sort= it is most downloaded first.
var concertCols = []listCol{
	{Label: "Concert", Key: "title"},
	{Label: "Band", Key: "creator"},
	{Label: "Year", Key: "year", Num: true, Desc: true},
	{Label: "Downloads", Key: "downloads", Num: true, Desc: true},
	{},
}

func (h *Handler) concertsPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != concertsPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	searching := len([]rune(q)) >= freeMinQuery
	if !searching {
		q = ""
	}
	fl := newFreeList(w, r, concertCols, "downloads")
	order := fl.carry(r, url.Values{})
	if q != "" {
		order.Set("q", q)
	}
	page := pageParam(r)
	back := concertsPath
	if len(order) > 0 {
		back += "?" + order.Encode()
	}
	back = withPage(back, page)

	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Concerts",
		"Q":          q,
		"Searching":  searching,
		"Error":      r.URL.Query().Get("error"),
		"Back":       back,
		"FreeList":   fl,
	}
	sctx, cancel := context.WithTimeout(ctx, radioSearchTimeout)
	shows, total, err := h.concertsClient().Search(sctx, q, iarchive.SortParam(fl.Sort, fl.Desc), listPageSize, page)
	cancel()
	if err != nil {
		slog.Warn("concerts search failed", "err", err)
		data["SearchError"] = "The Internet Archive didn't answer. Try again in a moment."
	}
	followed := h.followedShows(ctx)
	cards := make([]concertCard, 0, len(shows))
	for _, s := range shows {
		cards = append(cards, concertCard{ID: s.ID, Title: s.Title, Band: s.Band, Year: s.Year, Cover: s.Cover(),
			Downloads: s.Downloads, Back: back, ShowID: followed[concerts.FeedURL(s.ID)]})
	}
	data["Cards"] = cards
	pq := fl.carry(r, url.Values{})
	pq.Set("q", q)
	data["Pager"] = archivePager(page, total, concertsPath, pq)
	data["ArchiveURL"] = "https://" + iarchive.Host + "/details/etree"
	h.render(w, "podcasts_concerts.html", data)
}

// concertsAdd follows one recording: it must be the Live Music Archive's
// (Lookup, so the browser can't point it at any other archive.org item), then
// its tracks are read and stored, and the show opens. Following it again
// re-reads it in place.
func (h *Handler) concertsAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.FormValue("id"))
	back := concertsBack(r.FormValue("back"))
	ctx, cancel := context.WithTimeout(r.Context(), radioAddTimeout)
	defer cancel()
	c := h.concertsClient()
	show, ok, err := c.Lookup(ctx, id)
	if err != nil {
		slog.Warn("concert lookup failed", "item", id, "err", err)
		http.Redirect(w, r, withError(back, "The Internet Archive didn't answer. Try again in a moment."), http.StatusSeeOther)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	feed, by, err := c.Feed(ctx, id)
	if errors.Is(err, concerts.ErrNoTracks) {
		http.Redirect(w, r, withError(back, show.Title+": "+err.Error()+"."), http.StatusSeeOther)
		return
	}
	if err != nil {
		slog.Warn("concert read failed", "item", id, "err", err)
		http.Redirect(w, r, withError(back, "The Internet Archive didn't answer. Try again in a moment."), http.StatusSeeOther)
		return
	}
	if feed.Title == id && show.Title != "" {
		feed.Title = show.Title
	}
	showID, err := h.saveShow(ctx, concerts.FeedURL(id), podcastSourceConcert, feed)
	if err != nil {
		httpError(w, 500, "internal server error", "store concert failed", "handler", "concertsAdd", "item", id, "err", err)
		return
	}
	slog.Info("concert added", "item", id, "show", showID, "tracks", len(feed.Episodes), "order", by)
	http.Redirect(w, r, fmt.Sprintf("/podcasts/show?id=%d", showID), http.StatusSeeOther)
}

// concertsBack is the page a follow's error returns to: only this page's own
// URL, never an arbitrary one from the form.
func concertsBack(back string) string {
	if back != concertsPath && !strings.HasPrefix(back, concertsPath+"?") || strings.ContainsAny(back, "\\\r\n") {
		return concertsPath
	}
	return back
}
