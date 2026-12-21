package web

import (
	"context"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
)

// Library tabs: a media home with two or more of the user's own libraries of
// its type shows one tab per library, in name order, and ?library=<id> narrows
// the page to that library. Music has no All tab (its artists and albums are
// stored per library, so a merged list would show an artist once per library);
// every other home leads with All, today's merged view, so an item page's Back
// to the home always lands on a page that lists the item. Rules:
// internal/web/CLAUDE.md, "Library tabs".

// libRef is one of the user's own libraries.
type libRef struct {
	ID   int64
	Name string
}

// libraryTab is one tab of a media home's library row.
type libraryTab struct {
	Name   string
	Href   string
	Active bool
}

// ownLibrariesOf lists the user's own libraries of libType (Free Resources's are
// never tabs), in tab order.
func (h *Handler) ownLibrariesOf(ctx context.Context, libType string) []libRef {
	rows, err := h.db.QueryContext(ctx,
		"SELECT id, name FROM libraries WHERE type=? AND collection='' ORDER BY lower(name), id", libType)
	if err != nil {
		slog.Warn("library tabs: list failed", "type", libType, "err", err)
		return nil
	}
	defer rows.Close()
	var out []libRef
	for rows.Next() {
		var l libRef
		if rows.Scan(&l.ID, &l.Name) == nil {
			out = append(out, l)
		}
	}
	return out
}

// chosenLibrary is the ?library= the request names when it is one of libs,
// else 0: an id of another type or an Free Resources library is never taken.
func chosenLibrary(r *http.Request, libs []libRef) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("library")), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	for _, l := range libs {
		if l.ID == n {
			return n
		}
	}
	return 0
}

// libraryTabs builds the row: nil with fewer than two libraries, so a
// household with one library of the type sees the page it always has. href
// gives a tab's link; id 0 is All, offered only when withAll.
func libraryTabs(libs []libRef, chosen int64, withAll bool, href func(id int64) string) []libraryTab {
	if len(libs) < 2 {
		return nil
	}
	var out []libraryTab
	if withAll {
		out = append(out, libraryTab{Name: "All", Href: href(0), Active: chosen == 0})
	}
	for _, l := range libs {
		out = append(out, libraryTab{Name: l.Name, Href: href(l.ID), Active: l.ID == chosen})
	}
	return out
}

// libraryQuery is the pager's query for a chosen library ("" for All).
func libraryQuery(id int64) template.URL {
	if id == 0 {
		return ""
	}
	return template.URL("library=" + strconv.FormatInt(id, 10))
}

// libraryHref is base with the chosen library's parameter, for a home whose
// tabs carry nothing else.
func libraryHref(base string) func(int64) string {
	return func(id int64) string {
		if q := libraryQuery(id); q != "" {
			return base + "?" + string(q)
		}
		return base
	}
}

// mediaHomeLibraries is the library row of a home whose default is All: the
// tabs, and the scope its lists read.
func (h *Handler) mediaHomeLibraries(r *http.Request, libType, base string) ([]libraryTab, libScope, int64) {
	libs := h.ownLibrariesOf(r.Context(), libType)
	chosen := chosenLibrary(r, libs)
	return libraryTabs(libs, chosen, true, libraryHref(base)), ownLibraries.inLibrary(chosen), chosen
}
