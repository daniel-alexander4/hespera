package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hespera/internal/tmdb"
)

// Fix match: a show matched to the wrong TMDB series (the BBC Ghosts matched to
// the American one) is moved, with every file matched to it, onto the series the
// user picks. It is keyed on the series id, never the guessed title, so another
// show with the same name is left alone, and the rows go straight from one match
// to the other, so the automatic matcher never sees them unmatched and cannot
// pick the wrong series again. A rescan keeps the choice (upsertIdentity never
// touches a matched row) and a moved file carries it (relinkMovedFiles).

// tvFixSearchTimeout bounds the TMDB search this interactive page waits on, as
// the artist fix page bounds MusicBrainz: a slow provider gives a readable page
// with a retry, never a hung one.
const tvFixSearchTimeout = 8 * time.Second

// tvFixPosterBase is the TMDB size for a candidate's poster: a hotlinked
// discovery thumbnail, like the filmography's (tmdbPosterBase), only smaller.
const tvFixPosterBase = "https://image.tmdb.org/t/p/w154"

type tvFixCandidate struct {
	ID        int
	Name      string
	Year      string
	Country   string
	Overview  string
	Poster    string
	IsCurrent bool
}

// tmdbShowID is a series id as a TMDB show id: a positive number. A local show
// ("local-3") has none, so it has nothing to fix against TMDB.
func tmdbShowID(seriesID string) (int, bool) {
	id, err := strconv.Atoi(seriesID)
	return id, err == nil && id > 0
}

// tmdbMatchedName is the name of a show whose files are matched to TMDB series
// id: the saved TMDB name, else the guessed title. ok is false when no file is
// matched to it on TMDB (an unknown id, or a local show).
func (h *Handler) tmdbMatchedName(ctx context.Context, id string) (string, bool) {
	var guessed string
	if h.db.QueryRowContext(ctx,
		"SELECT guessed_title FROM tv_series_identities WHERE provider='tmdb' AND series_id=? AND status='matched' LIMIT 1",
		id).Scan(&guessed) != nil {
		return "", false
	}
	if show, _ := h.loadShowBlob(ctx, id); show.Name != "" {
		return show.Name, true
	}
	return guessed, true
}

func (h *Handler) tvSeriesFix(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.tvSeriesFixGET(w, r)
	case http.MethodPost:
		h.tvSeriesFixPOST(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (h *Handler) tvSeriesFixGET(w http.ResponseWriter, r *http.Request) {
	seriesID := strings.TrimSpace(r.URL.Query().Get("series"))
	current, ok := tmdbShowID(seriesID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	name, ok := h.tmdbMatchedName(r.Context(), seriesID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		q = name
	}
	data := map[string]any{
		"Breadcrumb": itemTrail(append(shelfCrumbs(h.collectionOf(r.Context(), seriesCollectionQuery, seriesID), bcTV),
			bcSeries(seriesID, name))), // the trail ends at the parent: Back is the show
		"Title":    "Fix match — " + name,
		"SeriesID": seriesID,
		"ShowName": name,
		"Q":        q,
	}
	key := h.effectiveTMDBKey(r.Context())
	if key == "" {
		data["Error"] = "Fixing a match needs a TMDB key. Add one under Settings → Integrations."
		h.render(w, "tv_series_fix.html", data)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), tvFixSearchTimeout)
	defer cancel()
	results, err := h.newTVMatcher(key).SearchTV(ctx, q)
	if err != nil {
		slog.Warn("tmdb tv search failed", "handler", "tvSeriesFix", "series", seriesID, "err", err)
		data["Error"] = "Couldn't reach TMDB right now. Check the server's internet connection and try again."
		h.render(w, "tv_series_fix.html", data)
		return
	}
	cands := make([]tvFixCandidate, 0, len(results))
	for _, res := range results {
		c := tvFixCandidate{
			ID:        res.ID,
			Name:      res.Name,
			Country:   strings.Join(res.OriginCountry, ", "),
			Overview:  clipWords(res.Overview, 240),
			IsCurrent: res.ID == current,
		}
		if len(res.FirstAirDate) >= 4 {
			c.Year = res.FirstAirDate[:4]
		}
		if res.OriginalName != "" && res.OriginalName != res.Name {
			c.Name += " (" + res.OriginalName + ")"
		}
		if res.PosterPath != "" {
			c.Poster = tvFixPosterBase + res.PosterPath
		}
		cands = append(cands, c)
	}
	data["Candidates"] = cands
	h.render(w, "tv_series_fix.html", data)
}

// clipWords shortens s to at most n runes, on a word, with an ellipsis.
func clipWords(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)[:n]
	if i := strings.LastIndexByte(string(r), ' '); i > n/2 {
		return string(r)[:i] + "…"
	}
	return string(r) + "…"
}

func (h *Handler) tvSeriesFixPOST(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpError(w, 400, "bad request", "parse form failed", "handler", "tvSeriesFix", "err", err)
		return
	}
	from, okFrom := tmdbShowID(strings.TrimSpace(r.FormValue("series")))
	to, okTo := tmdbShowID(strings.TrimSpace(r.FormValue("tmdb_id")))
	if !okFrom || !okTo {
		http.Error(w, "invalid parameters", 400)
		return
	}
	target := fmt.Sprintf("/tv/series/%d", to)
	if from == to {
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if h.effectiveTMDBKey(r.Context()) == "" {
		http.Error(w, "TMDB API key not configured", 400)
		return
	}
	n, err := h.moveShowFiles(r.Context(), strconv.Itoa(from), strconv.Itoa(to))
	if err != nil {
		httpError(w, 500, "internal server error", "db update failed", "handler", "tvSeriesFix", "err", err)
		return
	}
	slog.Info("tv series rematched", "from", from, "to", to, "files", n)
	if n == 0 {
		// Nothing was matched to from: a second press of the same button, or a
		// show that is not on TMDB. Land on to's page if it has files.
		if _, ok := h.tmdbMatchedName(r.Context(), strconv.Itoa(to)); !ok {
			http.NotFound(w, r)
			return
		}
	} else {
		h.enqueueShowFetch(r.Context(), to)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// moveShowFiles re-points every file matched to from onto to, and the
// audio/subtitle choice made while watching them goes with them (a show that
// already has its own choice keeps it). One transaction: a choice is never left
// on a show that no longer has the files it was made on. Returns the files moved.
func (h *Handler) moveShowFiles(ctx context.Context, from, to string) (int64, error) {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
UPDATE tv_series_identities SET
  series_id=?, match_confidence=1.0, match_method='manual', matched_at=?
WHERE provider='tmdb' AND series_id=? AND status='matched'`,
		to, time.Now().UTC().Format(time.RFC3339), from)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return 0, nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE OR IGNORE tv_series_track_prefs SET series_id=? WHERE series_id=?", to, from); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM tv_series_track_prefs WHERE series_id=?", from); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// enqueueShowFetch fetches a just-matched show's details, seasons and artwork,
// then rebuilds its rows in the releases table, so the show's status pills are
// right at once rather than after the next daily release sweep. Approve and Fix
// match both call it.
func (h *Handler) enqueueShowFetch(ctx context.Context, id int) {
	h.enqueueMetaFetch(ctx, fmt.Sprintf("show:%d:metadata", id), "tv_metadata_fetch",
		func(ctx context.Context, m *tmdb.Matcher) error {
			if err := m.FetchShowMetadata(ctx, id); err != nil {
				return err
			}
			return h.rebuildShowReleases(ctx, strconv.Itoa(id))
		})
}

// newTVMatcher is a TV matcher for key, pointed at tmdbAPIBase when a test set
// one.
func (h *Handler) newTVMatcher(key string) *tmdb.Matcher {
	m := tmdb.NewMatcher(h.db, key, h.cfg.DataDir)
	if h.tmdbAPIBase != "" {
		m = m.WithAPIBase(h.tmdbAPIBase)
	}
	return m
}
