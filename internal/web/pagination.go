package web

import (
	"html/template"
	"net/http"
	"strconv"
)

const (
	// listPageSize is how many cards a paginated browse list shows per page.
	listPageSize = 60
	// reviewListCap bounds the match-review backlog pages (worked top-down and
	// reloaded, so they cap-with-count rather than paginate).
	reviewListCap = 200
)

// pageNav is the per-list pagination state handed to the `pagination` partial.
// PrevPage/NextPage are precomputed so the template needs no arithmetic helpers.
type pageNav struct {
	Page       int
	TotalPages int
	PrevPage   int
	NextPage   int
	HasPrev    bool
	HasNext    bool
	BasePath   string // e.g. "/music/albums"
	// Query carries the list's non-page query params (tab/filter/order) into
	// the pager links. The grid-pager partial references it, so it must exist
	// even when empty — its removal in e01e8ac left every multi-page grid
	// failing template exec. template.URL because a plain string would be
	// percent-escaped as a single query VALUE by the autoescaper; it is always
	// server-built from url.Values, never user input verbatim.
	Query template.URL
}

// pageParam reads the 1-based ?page= query param, defaulting to 1.
func pageParam(r *http.Request) int {
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 1 {
		return p
	}
	return 1
}

// paginate clamps the requested page against the total row count and returns the
// nav state plus the SQL OFFSET.
func paginate(page, total int, basePath string) (nav pageNav, offset int) {
	return paginateBy(page, total, listPageSize, basePath)
}

// paginateBy is paginate for pages of size rows (a free list view pages at
// freeListRows where the cards page at listPageSize).
func paginateBy(page, total, size int, basePath string) (nav pageNav, offset int) {
	totalPages := (total + size - 1) / size
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	if page < 1 {
		page = 1
	}
	return pageNav{
		Page:       page,
		TotalPages: totalPages,
		PrevPage:   page - 1,
		NextPage:   page + 1,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		BasePath:   basePath,
	}, (page - 1) * size
}
