package web

import (
	"cmp"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hespera/internal/gutenberg"
)

// The Free Resources list view: every free collection can show its offerings
// as cover cards (the default) or as a text list, one row per title with the
// details the catalog holds and the card's own action in the last column.
//
// The choice is per device. ?view=list or ?view=cards switches and is kept in
// a cookie, so the server renders the right view on first paint with no flash
// and a TV can stay on covers while a desk reads lists. Sorting is
// ?sort=<key>&dir=asc|desc, applied to the whole collection (in Go, in SQL or
// by the archive's search), never just the rows on screen.

const (
	freeViewCookie = "hespera_free_view"
	// freeListRows is a list page's length where Hespera pages the catalog
	// itself; text rows are smaller than cards, so a page holds more.
	freeListRows = 100
)

// listCol is one column of a free list: the heading and, when the column
// sorts, the key that ?sort= names. Num right-aligns it; Desc makes its
// first click sort high-to-low (years, sizes, downloads).
type listCol struct {
	Label string
	Key   string
	Num   bool
	Desc  bool
}

// listHead is a rendered heading: Href re-sorts by the column (empty when it
// doesn't sort), Sorted marks the active one.
type listHead struct {
	Label  string
	Href   string
	Num    bool
	Sorted bool
	Desc   bool
}

// freeList is what a free page's template needs for the view switch and the
// list's header. Sort/Desc are the validated order; the handler applies it.
type freeList struct {
	List      bool
	CardsHref string
	ListHref  string
	Sort      string
	Desc      bool
	Heads     []listHead
}

// freeViewIsList reports whether r wants the list view. An explicit ?view=
// wins and is remembered for a year; otherwise the cookie decides.
func freeViewIsList(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Query().Get("view") {
	case "list":
		setFreeView(w, "list")
		return true
	case "cards":
		setFreeView(w, "cards")
		return false
	}
	c, err := r.Cookie(freeViewCookie)
	return err == nil && c.Value == "list"
}

func setFreeView(w http.ResponseWriter, v string) {
	http.SetCookie(w, &http.Cookie{
		Name:     freeViewCookie,
		Value:    v,
		Path:     "/",
		MaxAge:   int((365 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// newFreeList reads the view and the order for one free page. cols are the
// list's columns left to right; def is the sort key when ?sort= names none of
// them ("" = the catalog's own order, no column marked).
func newFreeList(w http.ResponseWriter, r *http.Request, cols []listCol, def string) freeList {
	fl := freeList{List: freeViewIsList(w, r)}
	q := r.URL.Query()
	fl.Sort, fl.Desc = def, false
	for _, c := range cols {
		if c.Key != "" && c.Key == def {
			fl.Desc = c.Desc
		}
	}
	if s := q.Get("sort"); s != "" {
		for _, c := range cols {
			if c.Key != "" && c.Key == s {
				fl.Sort = s
				switch q.Get("dir") {
				case "desc":
					fl.Desc = true
				case "asc":
					fl.Desc = false
				default:
					fl.Desc = c.Desc
				}
			}
		}
	}
	fl.CardsHref = freeListHref(r, map[string]string{"view": "cards"})
	fl.ListHref = freeListHref(r, map[string]string{"view": "list"})
	for _, c := range cols {
		h := listHead{Label: c.Label, Num: c.Num}
		if c.Key != "" {
			h.Sorted = c.Key == fl.Sort
			h.Desc = h.Sorted && fl.Desc
			dir := "asc"
			if h.Sorted && !fl.Desc || !h.Sorted && c.Desc {
				dir = "desc"
			}
			h.Href = freeListHref(r, map[string]string{"sort": c.Key, "dir": dir})
		}
		fl.Heads = append(fl.Heads, h)
	}
	return fl
}

// carry adds the order the visitor chose to v for the page's own links (the
// pager, an Add's way back), so page 2 and a return continue the same sort.
// The page's default order adds nothing, which keeps those links clean.
func (fl freeList) carry(r *http.Request, v url.Values) url.Values {
	if s := r.URL.Query().Get("sort"); s != "" && s == fl.Sort {
		dir := "asc"
		if fl.Desc {
			dir = "desc"
		}
		v.Set("sort", fl.Sort)
		v.Set("dir", dir)
	}
	return v
}

// freeListHref is r's own path and query with set applied. The page, the
// grid-fragment flag and the add notices are dropped: a new order or view
// starts at its first page.
func freeListHref(r *http.Request, set map[string]string) string {
	q := r.URL.Query()
	for _, k := range []string{"page", "grid", "added", "error", "view"} {
		q.Del(k)
	}
	// view lives in the cookie after one visit; it rides the URL only to
	// switch, so it is dropped above and never carried into a sort link.
	for k, v := range set {
		q.Set(k, v)
	}
	u := url.URL{Path: r.URL.Path, RawQuery: q.Encode()}
	return u.String()
}

// cmpText orders two catalog strings the way the browse grids do (leading
// punctuation and case ignored, gutenberg.TitleSortKey). An empty value sorts
// after every real one in either direction, so the dashes collect at the end.
func cmpText(a, b string, desc bool) int {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	c := cmp.Compare(gutenberg.TitleSortKey(a), gutenberg.TitleSortKey(b))
	if desc {
		return -c
	}
	return c
}

// cmpNum orders two numbers; zero means "unknown" and sorts last either way.
func cmpNum[T int | int64 | float64](a, b T, desc bool) int {
	switch {
	case a == 0 && b == 0:
		return 0
	case a == 0:
		return 1
	case b == 0:
		return -1
	}
	c := cmp.Compare(a, b)
	if desc {
		return -c
	}
	return c
}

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

var fourDigits = regexp.MustCompile(`\d{4}`)

// firstYear is the first four-digit number in a free-text date ("c. 1720",
// "1890-1891", "1952-03-01"); 0 when there is none, which sorts last.
func firstYear(s string) int {
	n, _ := strconv.Atoi(fourDigits.FindString(s))
	return n
}
