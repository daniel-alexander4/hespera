package web

// Podcasts → Old-time radio: the Old Time Radio Researchers Group's "Single
// Episodes" sets on the Internet Archive. Follow reads a set's file list and
// stores it as a podcast show (source 'archive') whose episodes are the set's
// MP3s, oldest first; they stream through /stream/episode/{id} like any
// podcast episode. Nothing is downloaded and no library is involved.
// Rules: internal/oldradio/CLAUDE.md.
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
	"time"

	"hespera/internal/iarchive"
	"hespera/internal/oldradio"
	"hespera/internal/podcast"
)

const (
	// radioSearchTimeout bounds the search made while the page renders.
	radioSearchTimeout = 10 * time.Second
	// radioAddTimeout bounds a follow: the check that the set is one of the
	// group's, its metadata (4 MB for The Lone Ranger, the largest) and
	// storing its episodes. The follow answers when it is done, so the show
	// page it opens is complete.
	radioAddTimeout = 60 * time.Second
)

// radioFetcher is the seam between the handlers and archive.org. A Handler
// field so no test makes a live request.
type radioFetcher interface {
	Search(ctx context.Context, q, order string, n, page int) ([]oldradio.Show, int, error)
	Lookup(ctx context.Context, id string) (oldradio.Show, bool, error)
	Feed(ctx context.Context, id string) (*podcast.Feed, string, error)
}

func (h *Handler) radioClient() radioFetcher {
	if h.radioSrc != nil {
		return h.radioSrc
	}
	return oldradio.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// radioCard is one set on the page; ShowID is its show once followed.
type radioCard struct {
	ID, Title, Cover, Back string
	Downloads              int64
	ShowID                 int64
}

// DownloadsText is the download count with thousands marked.
func (c radioCard) DownloadsText() string { return freeShowCount(c.Downloads) }

// radioCols is the list view. The order is the archive's search over every
// set; with no ?sort= it is most downloaded first.
var radioCols = []listCol{
	{Label: "Show", Key: "title"},
	{Label: "Downloads", Key: "downloads", Num: true, Desc: true},
	{},
}

const radioPath = "/podcasts/radio"

func (h *Handler) podcastsRadio(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != radioPath {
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
	fl := newFreeList(w, r, radioCols, "downloads")
	order := fl.carry(r, url.Values{})
	if q != "" {
		order.Set("q", q)
	}
	page := pageParam(r)
	back := radioPath
	if len(order) > 0 {
		back += "?" + order.Encode()
	}
	back = withPage(back, page)

	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Old-time radio",
		"Q":          q,
		"Searching":  searching,
		"Error":      r.URL.Query().Get("error"),
		"Back":       back,
		"FreeList":   fl,
	}
	sctx, cancel := context.WithTimeout(ctx, radioSearchTimeout)
	shows, total, err := h.radioClient().Search(sctx, q, iarchive.SortParam(fl.Sort, fl.Desc), listPageSize, page)
	cancel()
	if err != nil {
		slog.Warn("old-time radio search failed", "err", err)
		data["SearchError"] = "The Internet Archive didn't answer. Try again in a moment."
	}
	followed := h.followedShows(ctx)
	cards := make([]radioCard, 0, len(shows))
	for _, s := range shows {
		cards = append(cards, radioCard{ID: s.ID, Title: s.Title, Cover: s.Cover(), Downloads: s.Downloads,
			Back: back, ShowID: followed[oldradio.FeedURL(s.ID)]})
	}
	data["Cards"] = cards
	pq := fl.carry(r, url.Values{})
	pq.Set("q", q)
	data["Pager"] = archivePager(page, total, radioPath, pq)
	data["ArchiveURL"] = "https://" + iarchive.Host + "/details/lumedwards"
	h.render(w, "podcasts_radio.html", data)
}

// followedShows maps each followed show's feed_url to its id.
func (h *Handler) followedShows(ctx context.Context) map[string]int64 {
	out := map[string]int64{}
	rows, err := h.db.QueryContext(ctx, "SELECT feed_url, id FROM podcasts")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		var id int64
		if rows.Scan(&u, &id) == nil {
			out[u] = id
		}
	}
	return out
}

// podcastsRadioAdd follows one set: it must be one of the group's (Lookup,
// so the browser can't point it at any other archive.org item), then its
// episodes are read and stored, and the show opens. Following a set again
// re-reads it in place.
func (h *Handler) podcastsRadioAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.FormValue("id"))
	back := radioBack(r.FormValue("back"))
	ctx, cancel := context.WithTimeout(r.Context(), radioAddTimeout)
	defer cancel()
	c := h.radioClient()
	show, ok, err := c.Lookup(ctx, id)
	if err != nil {
		slog.Warn("old-time radio lookup failed", "set", id, "err", err)
		http.Redirect(w, r, withError(back, "The Internet Archive didn't answer. Try again in a moment."), http.StatusSeeOther)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	feed, by, err := c.Feed(ctx, id)
	if errors.Is(err, oldradio.ErrNoEpisodes) {
		http.Redirect(w, r, withError(back, show.Title+": "+err.Error()+"."), http.StatusSeeOther)
		return
	}
	if err != nil {
		slog.Warn("old-time radio set read failed", "set", id, "err", err)
		http.Redirect(w, r, withError(back, "The Internet Archive didn't answer. Try again in a moment."), http.StatusSeeOther)
		return
	}
	if feed.Title == id && show.Title != "" {
		feed.Title = show.Title
	}
	showID, err := h.saveShow(ctx, oldradio.FeedURL(id), podcastSourceArchive, feed)
	if err != nil {
		httpError(w, 500, "internal server error", "store radio show failed", "handler", "podcastsRadioAdd", "set", id, "err", err)
		return
	}
	slog.Info("radio show added", "set", id, "show", showID, "episodes", len(feed.Episodes), "order", by)
	http.Redirect(w, r, fmt.Sprintf("/podcasts/show?id=%d", showID), http.StatusSeeOther)
}

// radioBack is the page a follow's error returns to: only this page's own
// URL, never an arbitrary one from the form.
func radioBack(back string) string {
	if back != radioPath && !strings.HasPrefix(back, radioPath+"?") || strings.ContainsAny(back, "\\\r\n") {
		return radioPath
	}
	return back
}

// withError adds an error message to a same-origin page URL.
func withError(back, msg string) string {
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	return back + sep + "error=" + url.QueryEscape(msg)
}
