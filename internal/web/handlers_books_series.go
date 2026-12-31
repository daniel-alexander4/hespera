package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"hespera/internal/bookscan"
)

// A series is a folder of comics: two or more CBZ/CBR files in the same folder
// of one library (never a subfolder). Pepper&Carrot, added whole, is one. Its
// episodes are ordered the way a file manager lists them, so "Episode 2" comes
// before "Episode 10". The reader pages on from one episode into the next
// (comicNeighbors), My books shows the folder as one card (groupSeries), and
// that card opens where reading left off (bookSeries).

type seriesEp struct {
	id   int64
	path string
}

func isSeriesFormat(format string) bool { return isComic(format) }

func sortEpisodes(eps []seriesEp) {
	sort.Slice(eps, func(i, j int) bool {
		a, c := filepath.Base(eps[i].path), filepath.Base(eps[j].path)
		if a != c {
			return bookscan.NaturalLess(a, c)
		}
		return eps[i].id < eps[j].id
	})
}

// sqlSubstrLen is the length to pass SQLite's substr(x, 1, ?) when comparing a
// column against prefix. substr counts characters on TEXT, not bytes, so Go's
// len() over-counts any non-ASCII folder name and the comparison never matches.
func sqlSubstrLen(prefix string) int {
	return utf8.RuneCountInString(prefix)
}

// comicSeries returns the comics in b's own folder (b among them), in order.
func (h *Handler) comicSeries(ctx context.Context, b bookRow) ([]seriesEp, error) {
	dir := filepath.Dir(b.absPath)
	prefix := dir + string(filepath.Separator)
	rows, err := h.db.QueryContext(ctx, `SELECT id, abs_path FROM books
		WHERE format IN ('cbz','cbr') AND substr(abs_path, 1, ?) = ?
		AND library_id = (SELECT library_id FROM books WHERE id=?)`,
		sqlSubstrLen(prefix), prefix, b.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var eps []seriesEp
	for rows.Next() {
		var e seriesEp
		if rows.Scan(&e.id, &e.path) == nil && filepath.Dir(e.path) == dir {
			eps = append(eps, e)
		}
	}
	sortEpisodes(eps)
	return eps, rows.Err()
}

// comicPlace is where a comic stands in its series: the comics before and after
// it (0 where there is none), and its place among them. pos is a count of the
// files in the folder, not an episode number: a series can have gaps, so its
// fourth comic may be Episode 5. All zero for a comic on its own.
type comicPlace struct {
	prev, next int64
	pos, count int
}

// comicNeighbors returns b's place in its series.
func (h *Handler) comicNeighbors(ctx context.Context, b bookRow) (p comicPlace) {
	eps, err := h.comicSeries(ctx, b)
	if err != nil {
		slog.Warn("book reader: series lookup failed", "book_id", b.id, "err", err)
		return p
	}
	if len(eps) < 2 {
		return p
	}
	for i, e := range eps {
		if e.id != b.id {
			continue
		}
		if i > 0 {
			p.prev = eps[i-1].id
		}
		if i+1 < len(eps) {
			p.next = eps[i+1].id
		}
		p.pos, p.count = i+1, len(eps)
		break
	}
	return p
}

// bookListRow is one books row as the grids need it.
type bookListRow struct {
	id, libID                          int64
	title, author, thumb, path, format string
}

// loadBookList reads every books row of the libraries in scope, in the given
// order.
func (h *Handler) loadBookList(ctx context.Context, scope libScope, orderBy string) ([]bookListRow, error) {
	q, args := scope.scoped("SELECT id, library_id, title, author, thumb_path, abs_path, format FROM books f WHERE 1=1/*libscope*/ " + orderBy)
	rows, err := h.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bookListRow
	for rows.Next() {
		var r bookListRow
		if err := rows.Scan(&r.id, &r.libID, &r.title, &r.author, &r.thumb, &r.path, &r.format); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// groupSeries turns rows into cards, a series as ONE card standing where its
// first member appears in the input order (callers sort afterwards if they
// want another order). The card is titled with the folder's name, shows the
// first episode's cover, and opens /book/series.
func groupSeries(rows []bookListRow) []bookCard {
	type key struct {
		lib int64
		dir string
	}
	members := map[key][]seriesEp{}
	thumbs := map[int64]string{}
	for _, r := range rows {
		if isSeriesFormat(r.format) {
			k := key{r.libID, filepath.Dir(r.path)}
			members[k] = append(members[k], seriesEp{r.id, r.path})
			thumbs[r.id] = r.thumb
		}
	}
	hasThumb := func(t string) bool { return t != "" && t != "unavailable" }
	emitted := map[key]bool{}
	cards := make([]bookCard, 0, len(rows))
	for _, r := range rows {
		k := key{r.libID, filepath.Dir(r.path)}
		if eps := members[k]; isSeriesFormat(r.format) && len(eps) > 1 {
			if emitted[k] {
				continue
			}
			emitted[k] = true
			sortEpisodes(eps)
			first := eps[0].id
			cards = append(cards, bookCard{
				ID: first, Title: filepath.Base(k.dir), HasThumb: hasThumb(thumbs[first]),
				Href: fmt.Sprintf("/book/series?id=%d", first), Episodes: len(eps),
			})
			continue
		}
		cards = append(cards, bookCard{ID: r.id, Title: r.title, Author: r.author, HasThumb: hasThumb(r.thumb), Href: bookReaderHref(r.id)})
	}
	return cards
}

// bookSeries opens a series where reading left off: the episode read most
// recently, at its stored page — or, when that episode was finished, the next
// one from its first page. Nothing read yet opens the first episode. id may be
// any episode of the series.
func (h *Handler) bookSeries(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	b, err := h.loadBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !isSeriesFormat(b.format) {
		http.Redirect(w, r, bookReaderHref(id), http.StatusSeeOther)
		return
	}
	eps, err := h.comicSeries(r.Context(), b)
	if err != nil || len(eps) == 0 {
		http.Redirect(w, r, bookReaderHref(id), http.StatusSeeOther)
		return
	}
	pos := make(map[int64]int, len(eps))
	ids := make([]string, len(eps))
	for i, e := range eps {
		pos[e.id] = i
		ids[i] = strconv.FormatInt(e.id, 10)
	}
	// The latest touch wins; within one second (crossing from one episode into
	// the next writes both) the later episode does.
	rows, err := h.db.QueryContext(r.Context(),
		"SELECT book_id, completed, updated_at FROM book_reading_progress WHERE book_id IN ("+strings.Join(ids, ",")+")")
	if err != nil {
		httpError(w, 500, "internal server error", "series progress failed", "handler", "bookSeries", "err", err)
		return
	}
	defer rows.Close()
	last, lastDone, lastAt := -1, false, ""
	for rows.Next() {
		var bid int64
		var done int
		var at string
		if rows.Scan(&bid, &done, &at) != nil {
			continue
		}
		i := pos[bid]
		if at > lastAt || (at == lastAt && i > last) {
			last, lastDone, lastAt = i, done == 1, at
		}
	}
	switch {
	case last < 0:
		http.Redirect(w, r, bookReaderHref(eps[0].id)+"&begin=1", http.StatusSeeOther)
	case lastDone && last+1 < len(eps):
		http.Redirect(w, r, bookReaderHref(eps[last+1].id)+"&begin=1", http.StatusSeeOther)
	default:
		http.Redirect(w, r, bookReaderHref(eps[last].id), http.StatusSeeOther)
	}
}
