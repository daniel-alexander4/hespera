package web

// Files the user downloads in their own browser, coming into the library.
//
// Several of the catalog tabs' sources — IMSLP and CPDL for Sheet music, the
// Digital Comic Museum, Comic Book Plus and the Internet Archive for Comics,
// the many sites the Open Textbook Library links to for Textbooks — are
// left to the user's browser: most only let a person download (a human
// check, a sign-in, or both), and the textbook sites are too many and too
// varied to vouch for. Hespera never fetches from them. The user follows the
// link, passes whatever the site asks, and their browser saves the file. It
// comes into the library one of two ways:
//
//   - picked up from the Downloads folder (internal/incoming). Following one
//     of those links arms the watcher for that tab; a finished file of a type
//     the tab takes is copied into the tab's folder, scanned, and listed in
//     the tab's "Just added" tray. Only for a browser on the machine Hespera
//     runs on — the only browser whose Downloads folder this machine has.
//   - uploaded ("Add a file you downloaded"), from any browser.
//
// Both paths go through one intake: the bytes decide the type (never the
// name), the file is placed without overwriting anything, then scanned.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"hespera/internal/bookscan"
	"hespera/internal/comics"
	"hespera/internal/gutenberg"
	"hespera/internal/incoming"
	"hespera/internal/pathguard"
	"hespera/internal/sheetmusic"
	"hespera/internal/textbooks"
)

// intakeKind is one tab's rules for files coming in.
type intakeKind struct {
	Key      string // "comics" | "sheet" — the watcher's kind
	Folder   string // under the library root
	Tab      string // the tab's page, where uploads return to
	MaxBytes int64
	// Fallback names a file whose own name sanitizes to nothing.
	Fallback string
	// Choose / NotIt are the upload's two refusals.
	Choose, NotIt string
	// Exts are the names the watcher considers (the bytes still decide).
	Exts []string
}

var (
	intakeSheet = intakeKind{
		Key: "sheet", Folder: sheetmusic.Folder, Tab: "/books/sheet", MaxBytes: maxUploadBytes,
		Fallback: "Sheet music", Choose: "Choose a PDF file to add.", NotIt: "that file isn't a PDF",
		Exts: []string{".pdf"},
	}
	intakeComics = intakeKind{
		Key: "comics", Folder: comics.Folder, Tab: "/books/comics", MaxBytes: maxComicBytes,
		Fallback: "Comic", Choose: "Choose a comic (CBZ, CBR or PDF) to add.",
		NotIt: "that file isn't a comic (CBZ or CBR) or a PDF",
		Exts:  []string{".cbz", ".cbr", ".zip", ".rar", ".pdf"},
	}
	intakeTextbooks = intakeKind{
		Key: "textbooks", Folder: textbooks.Folder, Tab: "/books/textbooks", MaxBytes: textbooks.MaxPDFBytes,
		Fallback: "Textbook", Choose: "Choose a textbook (PDF or EPUB) to add.",
		NotIt: "that file isn't a PDF or an EPUB",
		Exts:  []string{".pdf", ".epub"},
	}
	intakeKinds = map[string]intakeKind{
		intakeSheet.Key: intakeSheet, intakeComics.Key: intakeComics, intakeTextbooks.Key: intakeTextbooks,
	}
)

// maxComicBytes bounds one comic coming in (a scanned Golden Age issue runs
// 20–100 MB).
const maxComicBytes = 500 << 20

// extFor reads what the file at p really is and returns the extension it is
// filed under, or an error naming why the tab can't take it. A comic's zip
// or RAR must hold page images; a textbook's zip must read as an EPUB.
func (k intakeKind) extFor(p string) (string, error) {
	if fileIsPDF(p) {
		return ".pdf", nil
	}
	if k.Key == intakeTextbooks.Key && isZipFile(p) {
		if _, err := bookscan.ParseEPUB(p); err == nil {
			return ".epub", nil
		}
	}
	if k.Key != intakeComics.Key {
		return "", errors.New(k.NotIt)
	}
	ext := map[string]string{"zip": ".cbz", "rar": ".cbr"}[bookscan.ArchiveKind(p)]
	if ext == "" {
		return "", errors.New(k.NotIt)
	}
	if _, err := bookscan.ComicPages(p); err != nil {
		return "", errors.New("that archive has no comic pages in it")
	}
	return ext, nil
}

// intakeDir is the tab's folder in the target library, created and checked
// to resolve inside the media folder.
func (h *Handler) intakeDir(ctx context.Context, k intakeKind) (bookLibrary, string, error) {
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		return bookLibrary{}, "", fmt.Errorf("couldn't read your libraries: %w", err)
	}
	lib, ok := h.freeTarget(ctx, libs)
	if !ok {
		return bookLibrary{}, "", errors.New("set up a Books library first")
	}
	dir := filepath.Join(lib.Root, k.Folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return bookLibrary{}, "", fmt.Errorf("couldn't create the %s folder: %w", k.Folder, err)
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return bookLibrary{}, "", errors.New("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	return lib, dir, nil
}

// placeFile moves the temp file into dir as base+ext without ever replacing
// a file: a name already taken gets " (2)", " (3)"…
func placeFile(tmpName, dir, base, ext string) (string, error) {
	for i := 1; i < 1000; i++ {
		candidate := base + ext
		if i > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		dst := filepath.Join(dir, candidate)
		if !pathguard.WithinRoot(dst, dir) {
			return "", errors.New("couldn't work out where to save that file")
		}
		// Link rather than rename: a link fails when the name is taken, where
		// a rename would replace whatever another upload just put there.
		if err := os.Link(tmpName, dst); err == nil {
			return dst, nil
		} else if !errors.Is(err, os.ErrExist) {
			if _, serr := os.Stat(dst); serr == nil {
				continue
			}
			if rerr := os.Rename(tmpName, dst); rerr != nil {
				return "", rerr
			}
			return dst, nil
		}
	}
	return "", errors.New("too many files with that name")
}

// safeBase is a file name's stem made safe for one path component.
func safeBase(name, fallback string) string {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	return gutenberg.SafeName(strings.TrimSuffix(base, path.Ext(base)), fallback)
}

// receive copies r into a hidden temp in dir, capped at k.MaxBytes, checks
// what it is, and places it under name. The temp is gone afterwards either
// way.
func (k intakeKind) receive(r io.Reader, dir, name string) (string, error) {
	tmp, err := os.CreateTemp(dir, ".hespera-dl-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	n, err := io.Copy(tmp, io.LimitReader(r, k.MaxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || n > k.MaxBytes:
		return "", fmt.Errorf("that file is larger than %d MB", k.MaxBytes>>20)
	case err != nil:
		return "", errors.New("the file didn't arrive whole")
	}
	ext, err := k.extFor(tmpName)
	if err != nil {
		return "", err
	}
	return placeFile(tmpName, dir, safeBase(name, k.Fallback), ext)
}

// ingest scans one placed file into lib and leaves its cover to the
// background.
func (h *Handler) ingest(ctx context.Context, lib bookLibrary, p string) (int64, error) {
	scanner := bookscan.New(h.cfg, h.db)
	id, err := scanner.ScanFile(ctx, lib.ID, p)
	if err != nil {
		return 0, err
	}
	h.enqueueBookThumbs(lib.ID, scanner)
	return id, nil
}

// --- Downloads folder ---------------------------------------------------------

// newIncoming builds the Downloads watcher, or nil when there is no Downloads
// folder configured (a Config built in a test has none).
func (h *Handler) newIncoming(dir string) *incoming.Watcher {
	if dir == "" {
		return nil
	}
	accept := map[string][]string{}
	for _, k := range intakeKinds {
		accept[k.Key] = k.Exts
	}
	return incoming.New(dir, accept, h.importDownload)
}

// importDownload files one finished download: copied (never moved first, so
// a failure leaves it where the browser put it) into the tab's folder, then
// removed from Downloads once it is safely in the library.
func (h *Handler) importDownload(ctx context.Context, kind, src string) (int64, error) {
	k, ok := intakeKinds[kind]
	if !ok {
		return 0, errors.New("unknown kind")
	}
	st, err := os.Lstat(src)
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() {
		return 0, errors.New("not a regular file")
	}
	if st.Size() > k.MaxBytes {
		return 0, fmt.Errorf("larger than %d MB", k.MaxBytes>>20)
	}
	lib, dir, err := h.intakeDir(ctx, k)
	if err != nil {
		return 0, err
	}
	f, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	dst, err := k.receive(f, dir, filepath.Base(src))
	f.Close()
	if err != nil {
		return 0, err
	}
	id, err := h.ingest(ctx, lib, dst)
	if err != nil {
		return 0, fmt.Errorf("saved, but couldn't be added to the library: %w", err)
	}
	if err := os.Remove(src); err != nil {
		slog.Warn("incoming: imported but couldn't remove the download", "file", src, "err", err)
	}
	return id, nil
}

// incomingRow is one line of a tab's "Just added" tray.
type incomingRow struct {
	Name, Href, Err string
}

// incomingTray is the template data for the tray, or nil when picking up
// downloads doesn't apply: no Downloads folder, or a browser on another
// machine (its downloads land there, not here).
func (h *Handler) incomingTray(r *http.Request, kind string) map[string]any {
	if h.incoming == nil || !h.incoming.Available() || !isLoopbackRequest(r) {
		return nil
	}
	var rows []incomingRow
	for i, res := range h.incoming.Recent(kind) {
		if i == 5 || time.Since(res.At) > time.Hour {
			break
		}
		row := incomingRow{Name: res.Name, Err: res.Err}
		if res.BookID > 0 {
			row.Href = bookReaderHref(res.BookID)
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"Kind":  kind,
		"Dir":   h.incoming.Dir,
		"Armed": h.incoming.Armed(kind),
		"Rows":  rows,
	}
}

// booksIncomingArm starts watching the Downloads folder for a tab: called by
// the page as the user follows one of its download links.
func (h *Handler) booksIncomingArm(w http.ResponseWriter, r *http.Request) {
	// Loopback-only: only the browser on this machine downloads into this
	// machine's Downloads folder, and another device arming the watcher would
	// sweep up the owner's own downloads. Same-origin: a cross-site page open
	// in that browser must not be able to arm it either.
	if !h.allowLocalPost(w, r, "watching the Downloads folder") {
		return
	}
	if h.incoming == nil {
		writeJSON(w, http.StatusOK, map[string]any{"armed": false})
		return
	}
	armed := h.incoming.Arm(h.bgCtx, r.FormValue("kind"))
	writeJSON(w, http.StatusOK, map[string]any{"armed": armed})
}

// booksIncoming renders a tab's tray, for the page to refresh in place.
func (h *Handler) booksIncoming(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	kind := r.URL.Query().Get("kind")
	if _, ok := intakeKinds[kind]; !ok {
		http.NotFound(w, r)
		return
	}
	h.renderFragment(w, "books_comics.html", "incoming-tray", map[string]any{"Incoming": h.incomingTray(r, kind)})
}

// --- upload --------------------------------------------------------------------

func (h *Handler) booksSheetUpload(w http.ResponseWriter, r *http.Request) {
	h.booksUpload(w, r, intakeSheet)
}

func (h *Handler) booksComicsUpload(w http.ResponseWriter, r *http.Request) {
	h.booksUpload(w, r, intakeComics)
}

func (h *Handler) booksTextbooksUpload(w http.ResponseWriter, r *http.Request) {
	h.booksUpload(w, r, intakeTextbooks)
}

// booksUpload files a file the user downloaded in their browser under the
// tab's folder in the target library, and opens it. The body is streamed
// straight into a hidden temp in the destination folder, never held in memory.
func (h *Handler) booksUpload(w http.ResponseWriter, r *http.Request, k intakeKind) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	back := k.Tab
	fail := func(msg string) {
		http.Redirect(w, r, booksBack(back, k.Tab, msg), http.StatusSeeOther)
	}
	lib, dir, err := h.intakeDir(ctx, k)
	if err != nil {
		fail(upperFirst(err.Error()) + ".")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, k.MaxBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		fail(k.Choose)
		return
	}
	var saved string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail("The upload didn't arrive whole.")
			return
		}
		switch part.FormName() {
		case "back":
			b, _ := io.ReadAll(io.LimitReader(part, 2048))
			back = string(b)
		case "file":
			if saved != "" || part.FileName() == "" {
				continue
			}
			saved, err = k.receivePart(part, dir)
			if err != nil {
				fail(err.Error())
				return
			}
		}
		part.Close()
	}
	if saved == "" {
		fail(k.Choose)
		return
	}
	bookID, err := h.ingest(ctx, lib, saved)
	if err != nil {
		slog.Warn("books upload: ingest failed", "kind", k.Key, "path", saved, "err", err)
		fail("The file was saved but couldn't be added to the library: " + err.Error())
		return
	}
	slog.Info("books upload", "kind", k.Key, "library_id", lib.ID, "book_id", bookID)
	http.Redirect(w, r, bookReaderHref(bookID), http.StatusSeeOther)
}

func (k intakeKind) receivePart(part *multipart.Part, dir string) (string, error) {
	return k.receive(part, dir, part.FileName())
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
