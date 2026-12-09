package web

// Slideshow for Home Media and the picture collections in Open Media (Museum
// art): GET /photos/slideshow shows the pictures of one list — the Photos grid's
// own filter (tab, year, folder, order) or a collection's whole set — full
// screen, one after another. The page carries the list; photo_slideshow.js
// turns it, with the per-device options (interval, order, transition, fit,
// captions). Pictures only: a clip has no length to hold it on screen.

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"hespera/internal/museums"
)

// maxSlides bounds the list one slideshow carries. A household library rarely
// reaches it; a bigger one plays its first maxSlides in the list's order (or a
// shuffle of them).
const maxSlides = 5000

// slide is one picture of a slideshow, as the page's JSON carries it.
type slide struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	When   string `json:"when,omitempty"`
	Credit string `json:"credit,omitempty"`
}

func (h *Handler) photoSlideshow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	f := parsePhotoFilters(r)
	if f.Tab == "videos" || f.Tab == "folders" {
		f.Tab = "all"
	}
	start, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
	// Which set: the starting picture's own (so a slideshow begun in Museum
	// art never runs into the household's photos, the viewer's rule), else a
	// picture collection named by ?coll=, else the household's own.
	f.Coll = ""
	if start > 0 {
		if err := h.db.QueryRowContext(ctx, `
SELECT l.collection FROM photos p JOIN libraries l ON l.id = p.library_id WHERE p.id = ?`, start).Scan(&f.Coll); err != nil {
			start = 0
		}
	} else if c, ok := freeCollectionByKey(r.URL.Query().Get("coll")); ok && slices.Contains(freeKinds(c.Key), "photos") {
		f.Coll = c.Key
	}

	slides, err := h.loadSlides(ctx, f)
	if err != nil {
		httpError(w, 500, "internal server error", "db query failed", "handler", "photoSlideshow", "err", err)
		return
	}
	at, picked := 0, false
	for i, s := range slides {
		if s.ID == start {
			at, picked = i, true
			break
		}
	}
	ctxQ := f.query("")
	back, crumbs := "/photos", []crumb{bcHome, {Label: "Photos", Href: "/photos"}}
	if ctxQ != "" {
		back += "?" + ctxQ
		crumbs[1].Href = back
	}
	if col, ok := freeCollectionByKey(f.Coll); ok {
		back = col.Home() + "?tab=added"
		crumbs = []crumb{bcHome, bcFree, {Label: col.Name, Href: back}}
	}
	data, _ := json.Marshal(slides)
	h.render(w, "photo_slideshow.html", map[string]any{
		"Breadcrumb": crumbs,
		"Title":      "Slideshow",
		"Count":      len(slides),
		"Start":      at,
		// Begun from a picture ("Slideshow from here"): a shuffle starts there;
		// otherwise it starts anywhere.
		"Picked": picked,
		"Back":   back,
		// Server-built JSON inside a <script type="application/json">: the
		// template's JS-context escaping would quote it as a string, so it
		// goes in as template.JS — json.Marshal escapes <, > and & itself.
		"Slides": template.JS(data),
	})
}

// loadSlides is the pictures of the filter's list, in its order, with their
// names, dates and (for a museum's work) credit lines.
func (h *Handler) loadSlides(ctx context.Context, f photoFilters) ([]slide, error) {
	cond, args := f.where("photo")
	rows, err := h.db.QueryContext(ctx,
		"SELECT id, abs_path, taken_at FROM photos WHERE "+cond+" "+f.orderClause()+" LIMIT ?",
		append(args, maxSlides)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	art := f.Coll == "art"
	var credits map[string]string
	if art {
		credits = h.artCaptions(ctx)
	}
	out := []slide{}
	for rows.Next() {
		var s slide
		var absPath, takenAt string
		if err := rows.Scan(&s.ID, &absPath, &takenAt); err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))
		if art {
			// A museum's work: its title without the [aic-N] tag, and the
			// credit line the museum asks for. No date: a downloaded
			// picture's is only the day it was added.
			var key string
			key, s.Name = museums.KeyInName(name)
			s.Credit = credits[key]
		} else {
			s.Name = name
			if t, err := time.Parse("2006-01-02 15:04:05", takenAt); err == nil {
				s.When = t.Format("January 2, 2006")
			}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// artCaptions is every downloaded museum work's credit line by its key
// ("aic-28560"), read in one query for a whole slideshow.
func (h *Handler) artCaptions(ctx context.Context) map[string]string {
	out := map[string]string{}
	rows, err := h.db.QueryContext(ctx, "SELECT source, source_id, title, artist, date FROM art_works")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var source, id, title, artist, date string
		if rows.Scan(&source, &id, &title, &artist, &date) == nil {
			out[source+"-"+id] = museums.Caption(title, artist, date, museums.Work{Source: source}.Museum())
		}
	}
	return out
}
