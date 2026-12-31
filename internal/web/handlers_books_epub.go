package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"hespera/internal/bookscan"
	"hespera/internal/pathguard"
)

// Make EPUB: a PDF book is turned into an EPUB by nib (`nib export --format
// epub`, nib ≥ 2.65) when nib is installed. EPUB over PDF, always — an EPUB
// reflows to the screen and pages in the reader at every display scale. The
// EPUB is written beside the PDF as <name>.epub and scanned in; the PDF stays.
// Rules: internal/web/CLAUDE.md, "Make EPUB".

const (
	// bookEPUBTimeout bounds one conversion. Psychology 2e (57 MB, 750 pages)
	// took 10 s on danlap with nib 2.67.8; nib has its own budgets inside.
	bookEPUBTimeout = 30 * time.Minute
	// nibProbeTimeout bounds each `nib --version` / `nib version --json`.
	nibProbeTimeout = 5 * time.Second
)

// nibVersionJSONSince is the first nib with `version --json`
// (docs/cli-machine-readable.md in nib). An older nib is never asked it: an
// unknown verb starts nib's window instead of failing.
const nibVersionJSONSince = "2.19.0"

// nibProbe remembers the last answer to "does this nib export?", keyed by the
// binary's path, size and mtime, so a page render costs a stat, and a new nib
// installed under the same name is asked again.
type nibProbe struct {
	mu  sync.Mutex
	key string
	ok  bool
}

// installedNib is the default h.nibExport: the path of an installed nib whose
// commands include `export`, or "".
func (h *Handler) installedNib() string {
	p, err := exec.LookPath("nib")
	if err != nil {
		return ""
	}
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	key := fmt.Sprintf("%s|%d|%d", p, fi.Size(), fi.ModTime().UnixNano())
	h.nibProbe.mu.Lock()
	defer h.nibProbe.mu.Unlock()
	if h.nibProbe.key != key {
		ok, version, err := probeNib(p)
		h.nibProbe.key, h.nibProbe.ok = key, ok
		slog.Info("book epub: nib", "path", p, "version", version, "export", ok, "err", err)
	}
	if h.nibProbe.ok {
		return p
	}
	return ""
}

var nibVersionLine = regexp.MustCompile(`^nib (\d+\.\d+\.\d+)`)

// probeNib asks nib what it can do: `--version` first (every nib answers
// it), and `version --json` only from a nib new enough to have it. ok means
// the commands list has `export`.
func probeNib(path string) (ok bool, version string, err error) {
	out, err := runNibProbe(path, "--version")
	if err != nil {
		return false, "", err
	}
	m := nibVersionLine.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return false, "", fmt.Errorf("unrecognised --version answer %q", firstLine(out))
	}
	version = m[1]
	if versionLess(version, nibVersionJSONSince) {
		return false, version, nil
	}
	out, err = runNibProbe(path, "version", "--json")
	if err != nil {
		return false, version, err
	}
	var caps struct {
		Commands []string `json:"commands"`
	}
	if err := json.Unmarshal(out, &caps); err != nil {
		return false, version, fmt.Errorf("version --json: %w", err)
	}
	for _, c := range caps.Commands {
		if c == "export" {
			return true, version, nil
		}
	}
	return false, version, nil
}

func runNibProbe(path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nibProbeTimeout)
	defer cancel()
	return exec.CommandContext(ctx, path, args...).Output()
}

func firstLine(b []byte) string {
	s, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return s
}

// bookEPUBState is what the PDF reader's bar shows about an EPUB of the book.
type bookEPUBState struct {
	Can    bool   // Make EPUB is offered
	Making bool   // a conversion is queued or running
	OpenID int64  // the EPUB beside the PDF, already on the shelf
	Error  string // why the last conversion didn't make one
}

// bookEPUBKey is the claim key of one PDF's conversion. The claim is never
// released (claimMetaFetch replaces a holder whose job is no longer live), so
// it also points the status at the last job.
func bookEPUBKey(id int64) string { return fmt.Sprintf("book:%d:epub", id) }

// epubBeside is where a PDF's EPUB goes: the same folder, the same name.
func epubBeside(pdfPath string) string {
	return strings.TrimSuffix(pdfPath, filepath.Ext(pdfPath)) + ".epub"
}

// noEPUBCollections hold PDFs that are not text to reflow: scores and comics.
var noEPUBCollections = map[string]bool{"sheet": true, "comics": true}

// bookEPUB reports the state for a PDF row. Only a PDF has one.
func (h *Handler) bookEPUB(ctx context.Context, b bookRow) bookEPUBState {
	var st bookEPUBState
	if b.format != "pdf" {
		return st
	}
	var libID int64
	var coll string
	if err := h.db.QueryRowContext(ctx,
		"SELECT b.library_id, l.collection FROM books b JOIN libraries l ON l.id = b.library_id WHERE b.id=?", b.id,
	).Scan(&libID, &coll); err != nil || noEPUBCollections[coll] {
		return st
	}
	if err := h.db.QueryRowContext(ctx,
		"SELECT id FROM books WHERE library_id=? AND abs_path=?", libID, epubBeside(b.absPath),
	).Scan(&st.OpenID); err == nil {
		return st
	}
	if v, ok := h.metaFetch.Load(bookEPUBKey(b.id)); ok {
		if c, ok := v.(*metaClaim); ok {
			if id := c.jobID.Load(); id != 0 {
				if h.jobs.Live(id) {
					st.Making = true
					return st
				}
				var status, errText string
				if h.db.QueryRowContext(ctx, "SELECT status, error FROM scan_jobs WHERE id=?", id).Scan(&status, &errText) == nil && status == "failed" {
					st.Error = errText
				}
			}
		}
	}
	st.Can = h.nibExport() != ""
	return st
}

// bookEPUBRoute is /book/epub: GET answers the state as JSON (the reader polls
// it while a conversion runs), POST starts one.
func (h *Handler) bookEPUBRoute(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	b, err := h.loadBook(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		st := h.bookEPUB(ctx, b)
		state := "none"
		switch {
		case st.OpenID != 0:
			state = "done"
		case st.Making:
			state = "making"
		case st.Error != "":
			state = "failed"
		}
		writeJSON(w, http.StatusOK, map[string]any{"state": state, "epub": st.OpenID, "error": st.Error})
	case http.MethodPost:
		back := bookReaderHref(id)
		st := h.bookEPUB(ctx, b)
		if st.OpenID != 0 || st.Making {
			http.Redirect(w, r, back, http.StatusSeeOther)
			return
		}
		if !st.Can {
			http.Error(w, "This book can't be made into an EPUB here.", http.StatusConflict)
			return
		}
		if err := h.startBookEPUB(b); err != nil {
			slog.Warn("book epub: not started", "book_id", id, "err", err)
			http.Error(w, "Couldn't start making the EPUB.", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// startBookEPUB queues one conversion of PDF row b, at most one per book at a
// time.
func (h *Handler) startBookEPUB(b bookRow) error {
	claim := h.claimMetaFetch(bookEPUBKey(b.id))
	if claim == nil {
		return nil // already queued or running
	}
	var libID int64
	if err := h.db.QueryRow("SELECT library_id FROM books WHERE id=?", b.id).Scan(&libID); err != nil {
		h.releaseMetaFetch(bookEPUBKey(b.id), claim)
		return err
	}
	jobID, err := h.jobs.Enqueue("book_epub", libID, "user", func(ctx context.Context, jobID, libID int64) error {
		return h.makeBookEPUB(ctx, b.id)
	})
	if err != nil {
		h.releaseMetaFetch(bookEPUBKey(b.id), claim)
		return err
	}
	claim.bind(jobID)
	return nil
}

// errNibRefused carries nib's own reason for a refusal (exit 3), the words
// after its cause token, which the reader shows.
type errNibRefused struct{ cause, words string }

func (e errNibRefused) Error() string { return e.words }

var nibRefusal = regexp.MustCompile(`export refused: ([a-z-]+)(?:: (.+))?`)

// makeBookEPUB is the job: nib writes a hidden temp beside the PDF (the
// scanner and the watcher skip dot-names), which is then linked to its final
// name — never over an existing file — and scanned in. The new row takes the
// PDF's title, author, chosen cover and place.
func (h *Handler) makeBookEPUB(ctx context.Context, id int64) error {
	nib := h.nibExport()
	if nib == "" {
		return errors.New("nib is no longer installed")
	}
	var pdfPath, title, author, libRoot, thumb string
	var libID int64
	var manualCover, pages int
	err := h.db.QueryRowContext(ctx, `
SELECT b.abs_path, b.title, b.author, b.library_id, l.root_path, b.thumb_path, b.cover_manual, b.page_count
FROM books b JOIN libraries l ON l.id = b.library_id WHERE b.id=? AND b.format='pdf'`, id,
	).Scan(&pdfPath, &title, &author, &libID, &libRoot, &thumb, &manualCover, &pages)
	if err != nil {
		return fmt.Errorf("the book is gone: %w", err)
	}
	src, err := pathguard.ResolveExistingUnderRoot(libRoot, pdfPath)
	if err != nil {
		return errors.New("this book isn't inside its library's folder")
	}
	dst := epubBeside(pdfPath)
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("there's already a file named %s here", filepath.Base(dst))
	}
	tmp := filepath.Join(filepath.Dir(pdfPath), "."+filepath.Base(dst)+".part")
	_ = os.Remove(tmp) // a leftover from a conversion a shutdown abandoned
	defer os.Remove(tmp)

	start := time.Now()
	facts, err := runNibExport(ctx, nib, src, tmp)
	var refused errNibRefused
	switch {
	case errors.As(err, &refused):
		slog.Info("book epub: refused", "book_id", id, "cause", refused.cause)
		return refused
	case err != nil:
		slog.Warn("book epub: failed", "book_id", id, "err", err)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("nib couldn't make an EPUB of this book")
	}
	if err := os.Link(tmp, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("there's already a file named %s here", filepath.Base(dst))
		}
		return fmt.Errorf("couldn't save the EPUB: %w", err)
	}

	scanner := bookscan.New(h.cfg, h.db)
	epubID, err := scanner.ScanFile(ctx, libID, dst)
	if err != nil {
		return fmt.Errorf("the EPUB was saved but couldn't be added: %w", err)
	}
	h.carryBookToEPUB(ctx, id, epubID, title, author, thumb, manualCover == 1)
	if manualCover != 1 {
		h.enqueueBookThumbs(libID, scanner)
	}
	slog.Info("book epub: made", "book_id", id, "epub_id", epubID, "secs", time.Since(start).Seconds(),
		"formulasPicture", facts["formulasPicture"], "formulasDegraded", facts["formulasDegraded"],
		"flaggedPages", countOf(facts["flaggedPages"]), "unreadGlyphs", facts["unreadGlyphs"])
	return nil
}

// carryBookToEPUB gives the new EPUB row what the PDF row knew: nib titles
// every export "Document" and writes no author or cover. The title is set
// after the scan, as Textbooks does, and the scanner's fast path keeps it. The
// place carries over as a fraction of the way through when the EPUB is one
// spine document, which is how nib writes it.
func (h *Handler) carryBookToEPUB(ctx context.Context, pdfID, epubID int64, title, author, thumb string, manualCover bool) {
	if title != "" {
		_, _ = h.db.ExecContext(ctx, "UPDATE books SET title=?, author=? WHERE id=?", title, author, epubID)
	}
	if manualCover && thumb != "" {
		dir := filepath.Join(h.cfg.DataDir, "thumbs", "books")
		dstThumb := filepath.Join(dir, bookscan.ThumbFileNames(epubID)[0])
		if err := copyFile(thumb, dstThumb); err == nil {
			_, _ = h.db.ExecContext(ctx, "UPDATE books SET thumb_path=?, cover_manual=1 WHERE id=?", dstThumb, epubID)
		} else {
			slog.Warn("book epub: cover not carried", "book_id", pdfID, "err", err)
		}
	}
	var spineCount, pdfPages, page int
	_ = h.db.QueryRowContext(ctx, "SELECT page_count FROM books WHERE id=?", epubID).Scan(&spineCount)
	err := h.db.QueryRowContext(ctx,
		"SELECT b.page_count, p.spine_index FROM books b JOIN book_reading_progress p ON p.book_id=b.id WHERE b.id=?", pdfID,
	).Scan(&pdfPages, &page)
	if err == nil && spineCount == 1 && pdfPages > 1 && page > 0 {
		frac := float64(page) / float64(pdfPages-1)
		if frac > 1 {
			frac = 1
		}
		_, _ = h.db.ExecContext(ctx,
			"INSERT OR IGNORE INTO book_reading_progress(book_id, spine_index, scroll_fraction) VALUES(?, 0, ?)", epubID, frac)
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		notePlaceUnread(ctx, "book", pdfID, err)
	}
}

// countOf is the length of a facts list (nib's page lists run to hundreds),
// or 0.
func countOf(v any) int {
	l, _ := v.([]any)
	return len(l)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// runNibExport runs `nib export --format epub src -o out --json` and returns
// its facts. Exit 3 is a refusal, with nib's cause token and words on stderr
// (the one stderr text nib calls stable). A cancel interrupts nib so it can
// clean up its own temp files.
func runNibExport(ctx context.Context, nib, src, out string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, bookEPUBTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, nib, "export", "--format", "epub", src, "-o", out, "--json")
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	var stdout bytes.Buffer
	stderr := &tailBuffer{max: 4096}
	cmd.Stdout, cmd.Stderr = &stdout, stderr
	err := cmd.Run()
	facts := map[string]any{}
	_ = json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &facts)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		if m := nibRefusal.FindStringSubmatch(stderr.String()); m != nil {
			words := strings.TrimSpace(m[2])
			if words == "" {
				words = "nib won't make an EPUB of this book (" + m[1] + ")"
			}
			return facts, errNibRefused{cause: m[1], words: words}
		}
		return facts, errNibRefused{cause: "unknown", words: "nib won't make an EPUB of this book"}
	}
	if err != nil {
		return facts, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return facts, nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
