package gutenberg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the local catalog: its own SQLite file, not tables in hespera.sqlite.
//
// A refresh inserts ~78k books and ~480k facet rows. Done inside the main
// database that is one long write transaction — longer than the 5 s busy
// timeout on a slow box — and every reading-progress beacon and job update
// queued behind it would fail with SQLITE_BUSY. Built in a separate file it
// contends with nothing; the finished file is renamed over the old one, so a
// failed refresh leaves the previous catalog untouched. The catalog is
// disposable (deleting the file just means "set up again"), so keeping its
// ~44 MB out of the main database is a bonus, not the reason.
type Store struct {
	path string
	mu   sync.RWMutex
	db   *sql.DB // nil until a catalog exists
	// gen counts catalog swaps (changed only under mu's write lock). The
	// category counts are the browse page's landing view and a full-table
	// aggregate, fixed for a given catalog, so they are computed once per
	// generation and language rather than on every visit.
	gen   int
	catMu sync.Mutex
	cats  map[string]catEntry
}

type catEntry struct {
	gen    int
	facets []Facet
}

// OpenStore opens the catalog at path if one has been built.
func OpenStore(path string) *Store {
	s := &Store{path: path}
	if _, err := os.Stat(path); err == nil {
		s.db, _ = openRead(path)
	}
	return s
}

func openRead(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// Close releases the read handle.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Ready reports whether a catalog has been built.
func (s *Store) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db != nil
}

// RefreshedAt is when the current catalog was built (zero if none).
func (s *Store) RefreshedAt() time.Time {
	st, err := os.Stat(s.path)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

const buildSchema = `
CREATE TABLE books (
  id INTEGER PRIMARY KEY,
  title TEXT NOT NULL,
  author TEXT NOT NULL,
  language TEXT NOT NULL
);
CREATE TABLE facets (
  kind TEXT NOT NULL,
  value TEXT NOT NULL,
  book_id INTEGER NOT NULL
);`

// Facet kinds.
const (
	KindAuthor   = "author"
	KindSubject  = "subject"
	KindCategory = "category"
)

// Replace builds a new catalog from a pg_catalog.csv.gz stream and swaps it in.
// It returns the number of books stored and the malformed rows skipped.
func (s *Store) Replace(ctx context.Context, gz io.Reader) (books, skipped int, err error) {
	tmp := s.path + ".building"
	_ = os.Remove(tmp)
	defer os.Remove(tmp) // a no-op once renamed

	db, err := sql.Open("sqlite", "file:"+tmp+"?_pragma=journal_mode(OFF)&_pragma=synchronous(OFF)")
	if err != nil {
		return 0, 0, err
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if _, err := db.ExecContext(ctx, buildSchema); err != nil {
		return 0, 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	insBook, err := tx.PrepareContext(ctx, "INSERT OR IGNORE INTO books (id, title, author, language) VALUES (?, ?, ?, ?)")
	if err != nil {
		return 0, 0, err
	}
	insFacet, err := tx.PrepareContext(ctx, "INSERT INTO facets (kind, value, book_id) VALUES (?, ?, ?)")
	if err != nil {
		return 0, 0, err
	}
	skipped, err = ParseCatalog(gz, func(b Book) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		author := ""
		if len(b.Authors) > 0 {
			author = b.Authors[0]
		}
		lang := strings.ReplaceAll(b.Language, " ", "")
		if _, err := insBook.ExecContext(ctx, b.ID, b.Title, author, lang); err != nil {
			return err
		}
		for kind, values := range map[string][]string{KindAuthor: b.Authors, KindSubject: b.Subjects, KindCategory: b.Categories} {
			for _, v := range values {
				if _, err := insFacet.ExecContext(ctx, kind, v, b.ID); err != nil {
					return err
				}
			}
		}
		books++
		return nil
	})
	if err != nil {
		return 0, skipped, err
	}
	if books == 0 {
		return 0, skipped, errors.New("the Project Gutenberg catalog had no books in it")
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX idx_facets ON facets(kind, value, book_id)"); err != nil {
		return 0, skipped, err
	}
	if err := tx.Commit(); err != nil {
		return 0, skipped, err
	}
	if err := db.Close(); err != nil {
		return 0, skipped, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
	if err := os.Rename(tmp, s.path); err != nil {
		// The old file is still in place; reopen it rather than going dark.
		s.db, _ = openRead(s.path)
		return 0, skipped, err
	}
	s.db, err = openRead(s.path)
	s.gen++
	return books, skipped, err
}

// Card is one book as a result card shows it.
type Card struct {
	ID       int
	Title    string
	Author   string
	Language string
}

// Facet is an author, subject or category with how many books it holds.
type Facet struct {
	Value string
	Count int
}

// ErrNoCatalog is returned by every query before a catalog exists.
var ErrNoCatalog = errors.New("no Project Gutenberg catalog yet")

func (s *Store) read(fn func(*sql.DB) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return ErrNoCatalog
	}
	return fn(s.db)
}

// langClause filters books b by a language code; "" means every language.
func langClause(lang string) (string, []any) {
	if lang == "" {
		return "1=1", nil
	}
	return "(';' || b.language || ';') LIKE ?", []any{"%;" + lang + ";%"}
}

// likeArg wraps q for a substring LIKE, escaping the wildcards a user typed.
func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// Categories lists every category with its book count, largest first.
// Computed once per catalog and language (see Store.gen).
func (s *Store) Categories(ctx context.Context, lang string) ([]Facet, error) {
	var out []Facet
	err := s.read(func(db *sql.DB) error {
		// The read lock is held throughout, so gen cannot move under us.
		s.catMu.Lock()
		defer s.catMu.Unlock()
		if e, ok := s.cats[lang]; ok && e.gen == s.gen {
			out = append([]Facet(nil), e.facets...)
			return nil
		}
		where, args := langClause(lang)
		found, err := queryFacets(ctx, db, `
SELECT f.value, COUNT(*) FROM facets f JOIN books b ON b.id = f.book_id
WHERE f.kind = 'category' AND `+where+`
GROUP BY f.value ORDER BY COUNT(*) DESC, f.value`, args)
		if err != nil {
			return err
		}
		if s.cats == nil {
			s.cats = map[string]catEntry{}
		}
		s.cats[lang] = catEntry{gen: s.gen, facets: found}
		out = append([]Facet(nil), found...)
		return nil
	})
	return out, err
}

// MatchFacets finds authors or subjects whose name contains q, most books first.
func (s *Store) MatchFacets(ctx context.Context, kind, q, lang string, limit int) ([]Facet, error) {
	where, args := langClause(lang)
	args = append([]any{kind, likeArg(q)}, append(args, limit)...)
	return s.facets(ctx, `
SELECT f.value, COUNT(*) FROM facets f JOIN books b ON b.id = f.book_id
WHERE f.kind = ? AND f.value LIKE ? ESCAPE '\' AND `+where+`
GROUP BY f.value ORDER BY COUNT(*) DESC, f.value LIMIT ?`, args)
}

func (s *Store) facets(ctx context.Context, query string, args []any) ([]Facet, error) {
	var out []Facet
	err := s.read(func(db *sql.DB) error {
		var err error
		out, err = queryFacets(ctx, db, query, args)
		return err
	})
	return out, err
}

func queryFacets(ctx context.Context, db *sql.DB, query string, args []any) ([]Facet, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Facet
	for rows.Next() {
		var f Facet
		if err := rows.Scan(&f.Value, &f.Count); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// sortPunct is what a title's sort key skips at the front: quote marks,
// brackets, ellipses and dashes. 1,215 of Gutenberg's 78,518 titles start with
// one (248 with '"'), and sorting on the raw title filed all of them ahead of A.
// Articles are deliberately kept — every other Hespera grid sorts "The Hobbit"
// under T, and the two Books tabs must agree.
const sortPunct = `"'“”‘’„«»()[]{}.…-–—_*¡¿ `

// TitleSort is the SQL ORDER BY key for a title column: the title without its
// leading punctuation, case-folded. Free books and My books both sort by it.
func TitleSort(col string) string {
	return "ltrim(" + col + ", '" + strings.ReplaceAll(sortPunct, "'", "''") + "') COLLATE NOCASE"
}

// TitleSortKey is TitleSort computed in Go, for lists sorted after they are
// read (My books groups a series into one card before it sorts): the same
// leading-punctuation trim, and ASCII-only case folding like NOCASE, so a
// list sorted here orders exactly as the SQL key would.
func TitleSortKey(title string) string {
	t := []byte(strings.TrimLeft(title, sortPunct))
	for i, c := range t {
		if 'A' <= c && c <= 'Z' {
			t[i] = c + ('a' - 'A')
		}
	}
	return string(t)
}

// SearchTitles pages through books whose title contains q, titles that start
// with q first.
func (s *Store) SearchTitles(ctx context.Context, q, lang string, limit, offset int) ([]Card, int, error) {
	where, args := langClause(lang)
	like := likeArg(q)
	prefix := strings.TrimSuffix(like, "%")[1:] + "%" // "q%", same escaping
	return s.cards(ctx,
		"FROM books b WHERE b.title LIKE ? ESCAPE '\\' AND "+where,
		append([]any{like}, args...),
		"ORDER BY (b.title LIKE ? ESCAPE '\\') DESC, "+TitleSort("b.title")+", b.id",
		[]any{prefix}, limit, offset)
}

// ListFacet pages through the books carrying one exact author, subject or
// category, by title.
func (s *Store) ListFacet(ctx context.Context, kind, value, lang string, limit, offset int) ([]Card, int, error) {
	where, args := langClause(lang)
	return s.cards(ctx,
		"FROM facets f JOIN books b ON b.id = f.book_id WHERE f.kind = ? AND f.value = ? AND "+where,
		append([]any{kind, value}, args...),
		"ORDER BY "+TitleSort("b.title")+", b.id", nil, limit, offset)
}

func (s *Store) cards(ctx context.Context, from string, args []any, order string, orderArgs []any, limit, offset int) ([]Card, int, error) {
	var out []Card
	var total int
	err := s.read(func(db *sql.DB) error {
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) "+from, args...).Scan(&total); err != nil {
			return err
		}
		q := "SELECT b.id, b.title, b.author, b.language " + from + " " + order + " LIMIT ? OFFSET ?"
		all := append(append(append([]any{}, args...), orderArgs...), limit, offset)
		rows, err := db.QueryContext(ctx, q, all...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Card
			if err := rows.Scan(&c.ID, &c.Title, &c.Author, &c.Language); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, total, err
}

// Book looks one book up by its ebook number — the check that an Add names a
// real catalog entry before anything is fetched.
func (s *Store) Book(ctx context.Context, id int) (Card, error) {
	var c Card
	err := s.read(func(db *sql.DB) error {
		return db.QueryRowContext(ctx, "SELECT id, title, author, language FROM books WHERE id = ?", id).
			Scan(&c.ID, &c.Title, &c.Author, &c.Language)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("ebook %d is not in the Project Gutenberg catalog", id)
	}
	return c, err
}
