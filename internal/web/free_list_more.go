package web

import (
	"net/http"
	"regexp"
	"strconv"
)

// Pieces the Textbooks, Sheet music and Comics list views share beyond
// free_list.go: a page's second table, a catalog paged at a list's row count,
// and the year inside a free-text date.

// headerSink is a ResponseWriter that keeps nothing: newFreeList's cookie
// write lands here for a page's second table, whose view the first
// newFreeList already read and remembered.
type headerSink struct{ h http.Header }

func (s *headerSink) Header() http.Header {
	if s.h == nil {
		s.h = http.Header{}
	}
	return s.h
}
func (*headerSink) Write(b []byte) (int, error) { return len(b), nil }
func (*headerSink) WriteHeader(int)             {}

// subFreeList is the headings and order of a second table on a free page
// (search results from another site under the page's own collection). Its
// sort keys must differ from the first table's, so one ?sort= orders one
// table and leaves the other in its own order.
func subFreeList(r *http.Request, cols []listCol, def string) freeList {
	return newFreeList(&headerSink{}, r, cols, def)
}

// pageRows is paginate with a page length of per rows: a list view pages the
// same catalog at freeListRows where the cards page at listPageSize.
func pageRows(page, total, per int, basePath string) (pageNav, int) {
	pages := (total + per - 1) / per
	if pages < 1 {
		pages = 1
	}
	page = min(max(page, 1), pages)
	return pageNav{
		Page:       page,
		TotalPages: pages,
		PrevPage:   page - 1,
		NextPage:   page + 1,
		HasPrev:    page > 1,
		HasNext:    page < pages,
		BasePath:   basePath,
	}, (page - 1) * per
}

var fourDigits = regexp.MustCompile(`\d{4}`)

// firstYear is the first four-digit number in a free-text date ("c. 1720",
// "1890-1891", "1952-03-01"); 0 when there is none, which sorts last.
func firstYear(s string) int {
	n, _ := strconv.Atoi(fourDigits.FindString(s))
	return n
}
