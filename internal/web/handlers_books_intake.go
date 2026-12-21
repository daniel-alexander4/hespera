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
//   - uploaded ("Add a file you downloaded"), from any browser. One upload
//     may carry several files, and a zip that isn't itself a book is unpacked
//     (one level, flat) for the files the tab takes.
//
// Both paths go through one intake: the bytes decide the type (never the
// name), the file is placed without overwriting anything, then scanned.
//
// My books and Free books take the user's own PDFs and EPUBs too
// (intakeBooks, filed at the library's top level). That kind is upload-only:
// no link arms the Downloads watcher for it, so it is not in intakeKinds.

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hespera/internal/bookscan"
	"hespera/internal/gutenberg"
	"hespera/internal/incoming"
	"hespera/internal/pathguard"
	"hespera/internal/textbooks"
)

// intakeKind is one tab's rules for files coming in.
type intakeKind struct {
	Key string // "comics" | "sheet" — the watcher's kind
	// Collection is the Free Resources collection whose library the files go
	// into; "" = the user's own Books library, at its top level.
	Collection string
	Tab        string // the tab's page, where uploads return to
	MaxBytes   int64
	// Fallback names a file whose own name sanitizes to nothing.
	Fallback string
	// Choose / NotIt are the upload's two refusals.
	Choose, NotIt string
	// What is what the tab takes, plural, for a zip holding none of it.
	What string
	// Exts are the names the watcher considers, and the zip entries an upload
	// unpacks (the bytes still decide).
	Exts []string
}

var (
	intakeSheet = intakeKind{
		Key: "sheet", Collection: "sheet", Tab: "/books/sheet", MaxBytes: maxUploadBytes,
		Fallback: "Sheet music", Choose: "Choose a PDF file to add.", NotIt: "that file isn't a PDF",
		What: "PDFs", Exts: []string{".pdf"},
	}
	intakeComics = intakeKind{
		Key: "comics", Collection: "comics", Tab: "/books/comics", MaxBytes: maxComicBytes,
		Fallback: "Comic", Choose: "Choose a comic (CBZ, CBR or PDF) to add.",
		NotIt: "that file isn't a comic (CBZ or CBR) or a PDF",
		What:  "comics or PDFs", Exts: []string{".cbz", ".cbr", ".zip", ".rar", ".pdf"},
	}
	intakeTextbooks = intakeKind{
		Key: "textbooks", Collection: "textbooks", Tab: "/books/textbooks", MaxBytes: textbooks.MaxPDFBytes,
		Fallback: "Textbook", Choose: "Choose a textbook (PDF or EPUB) to add.",
		NotIt: "that file isn't a PDF or an EPUB",
		What:  "PDFs or EPUBs", Exts: []string{".pdf", ".epub"},
	}
	// intakeBooks is My books' and Free books' upload: the user's own books,
	// at the library's top level. Upload-only (see the file comment).
	intakeBooks = intakeKind{
		Key: "books", Tab: "/books", MaxBytes: textbooks.MaxPDFBytes,
		Fallback: "Book", Choose: "Choose a book (PDF or EPUB) to add.",
		NotIt: "that file isn't a PDF or an EPUB",
		What:  "PDFs or EPUBs", Exts: []string{".pdf", ".epub"},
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
	if (k.Key == intakeTextbooks.Key || k.Key == intakeBooks.Key) && isZipFile(p) {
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

// intakeDir is where kind k's files go, created and checked to resolve inside
// the media folder: a catalog tab's Free Resources library (Sheet music, Comics,
// Textbooks), or — for "Add your own books" — the user's own Books library, at
// its top level.
func (h *Handler) intakeDir(ctx context.Context, k intakeKind) (bookLibrary, string, error) {
	var lib bookLibrary
	if k.Collection != "" {
		l, err := h.ensureOpenLibrary(ctx, k.Collection, "books")
		if err != nil {
			return bookLibrary{}, "", fmt.Errorf("couldn't make the library: %w", err)
		}
		lib = l
	} else {
		libs, err := h.bookLibraries(ctx)
		if err != nil {
			return bookLibrary{}, "", fmt.Errorf("couldn't read your libraries: %w", err)
		}
		l, ok := h.freeTarget(ctx, libs)
		if !ok {
			return bookLibrary{}, "", errors.New("set up a Books library first")
		}
		lib = l
	}
	dir := lib.Root
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return bookLibrary{}, "", fmt.Errorf("couldn't create the folder: %w", err)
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

// errUploadTooBig is a whole upload past maxUploadBatchBytes.
var errUploadTooBig = fmt.Errorf("that upload is larger than %d GB altogether", maxUploadBatchBytes>>30)

// stage copies r into a hidden temp in dir, reading at most limit+1 bytes, and
// returns the temp's name and how many bytes it holds. The caller removes it.
func stage(r io.Reader, dir string, limit int64) (string, int64, error) {
	tmp, err := os.CreateTemp(dir, ".hespera-dl-*")
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(tmp, io.LimitReader(r, limit+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		os.Remove(tmp.Name())
		return "", 0, errUploadTooBig
	case err != nil:
		os.Remove(tmp.Name())
		return "", 0, errors.New("the file didn't arrive whole")
	}
	return tmp.Name(), n, nil
}

func (k intakeKind) tooBig() error {
	return fmt.Errorf("that file is larger than %d MB", k.MaxBytes>>20)
}

// place checks what the staged temp is and links it into dir under name.
func (k intakeKind) place(tmpName, dir, name string) (string, error) {
	ext, err := k.extFor(tmpName)
	if err != nil {
		return "", err
	}
	return placeFile(tmpName, dir, safeBase(name, k.Fallback), ext)
}

// receive copies r into a hidden temp in dir, capped at k.MaxBytes, checks
// what it is, and places it under name. The temp is gone afterwards either
// way.
func (k intakeKind) receive(r io.Reader, dir, name string) (string, error) {
	tmpName, n, err := stage(r, dir, k.MaxBytes)
	if err != nil {
		if errors.Is(err, errUploadTooBig) {
			return "", k.tooBig()
		}
		return "", err
	}
	defer os.Remove(tmpName)
	if n > k.MaxBytes {
		return "", k.tooBig()
	}
	return k.place(tmpName, dir, name)
}

// placedFile is one file an upload put in the library.
type placedFile struct{ name, path string }

// receiveUpload takes one uploaded file: a file the tab takes is placed; a zip
// that isn't one is unpacked for the files it holds that the tab takes. budget
// is what is left of the whole upload's bytes, staged and unpacked together.
// It returns what was placed and what was refused (one line each); err is
// set only when the upload as a whole can't go on.
func (k intakeKind) receiveUpload(r io.Reader, dir, name string, budget *int64) ([]placedFile, []string, error) {
	label := displayName(name)
	tmpName, n, err := stage(r, dir, *budget)
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(tmpName)
	if n > *budget {
		return nil, nil, errUploadTooBig
	}
	*budget -= n
	ext, extErr := k.extFor(tmpName)
	if extErr == nil {
		if n > k.MaxBytes {
			return nil, []string{label + ": " + k.tooBig().Error()}, nil
		}
		dst, err := placeFile(tmpName, dir, safeBase(name, k.Fallback), ext)
		if err != nil {
			return nil, []string{label + ": " + err.Error()}, nil
		}
		return []placedFile{{label, dst}}, nil, nil
	}
	if !isZipFile(tmpName) {
		return nil, []string{label + ": " + extErr.Error()}, nil
	}
	return k.unpackUpload(tmpName, dir, label, extErr, budget)
}

// unpackUpload places the files of an uploaded zip that the tab takes:
// entries named with one of k.Exts, at most maxZipParts of them, each staged
// through the same cap and check as an upload of its own and filed flat
// under its base name (so no entry can name a path outside dir). Sizes are
// counted as the entries decompress, never taken from the zip's headers.
func (k intakeKind) unpackUpload(zipPath, dir, label string, notIt error, budget *int64) ([]placedFile, []string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, []string{label + ": " + notIt.Error()}, nil
	}
	defer zr.Close()
	var placed []placedFile
	var failed []string
	considered := 0
	for _, f := range zr.File {
		entry := strings.ReplaceAll(f.Name, "\\", "/")
		base := path.Base(entry)
		if f.FileInfo().IsDir() || strings.HasPrefix(base, ".") || strings.Contains(entry, "__MACOSX/") || !k.takesName(base) {
			continue
		}
		if considered == maxZipParts {
			failed = append(failed, fmt.Sprintf("%s: only the first %d files in it were added", label, maxZipParts))
			break
		}
		considered++
		got, why, err := k.unpackEntry(f, dir, base, budget)
		if err != nil {
			return placed, failed, err
		}
		if why != "" {
			failed = append(failed, displayName(base)+": "+why)
			continue
		}
		placed = append(placed, placedFile{displayName(base), got})
	}
	if considered == 0 {
		// Nothing in it is named like a file the tab takes: the file itself
		// is the refusal (a comic sent to Textbooks is not a zip of books).
		failed = append(failed, fmt.Sprintf("%s: %s, and holds no %s", label, notIt.Error(), k.What))
	}
	return placed, failed, nil
}

// unpackEntry stages and places one zip entry. why is the entry's refusal;
// err stops the whole upload.
func (k intakeKind) unpackEntry(f *zip.File, dir, base string, budget *int64) (dst, why string, err error) {
	rc, err := f.Open()
	if err != nil {
		return "", "it couldn't be read from the zip", nil
	}
	defer rc.Close()
	tmpName, n, err := stage(rc, dir, k.MaxBytes)
	if err != nil {
		if errors.Is(err, errUploadTooBig) {
			return "", "", err
		}
		return "", "it couldn't be read from the zip", nil
	}
	defer os.Remove(tmpName)
	if n > *budget {
		return "", "", errUploadTooBig
	}
	*budget -= n
	if n > k.MaxBytes {
		return "", k.tooBig().Error(), nil
	}
	dst, err = k.place(tmpName, dir, base)
	if err != nil {
		return "", err.Error(), nil
	}
	return dst, "", nil
}

// takesName reports whether a zip entry's name is one the tab considers.
func (k intakeKind) takesName(base string) bool {
	ext := strings.ToLower(path.Ext(base))
	for _, e := range k.Exts {
		if ext == e {
			return true
		}
	}
	return false
}

// displayName is a file's base name for a message, shortened.
func displayName(name string) string {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if r := []rune(base); len(r) > 80 {
		base = string(r[:79]) + "…"
	}
	return base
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

// booksUploadMine is My books' and Free books' upload.
func (h *Handler) booksUploadMine(w http.ResponseWriter, r *http.Request) {
	h.booksUpload(w, r, intakeBooks)
}

// maxUploadBatchBytes bounds one upload: every file in it, and everything
// unpacked from its zips, together.
const maxUploadBatchBytes = 4 << 30

// booksUpload files the files the user chose under the tab's folder in the
// target library. Each body part is streamed straight into a hidden temp in
// the destination folder, never held in memory. Any PDF added goes to the
// cover page first (/books/cover), which returns to the tab. Otherwise one
// book added and nothing refused opens it; anything else returns to the tab
// saying how many were added (?added=) and what wasn't (?error=).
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
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBatchBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		fail(k.Choose)
		return
	}
	budget := int64(maxUploadBatchBytes)
	var added, pdfs []int64
	var failed []string
	files := 0
parts:
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			failed = append(failed, "the upload didn't arrive whole")
			break parts
		}
		switch part.FormName() {
		case "back":
			b, _ := io.ReadAll(io.LimitReader(part, 2048))
			back = string(b)
		case "file":
			if part.FileName() == "" {
				break
			}
			files++
			placed, refused, err := k.receiveUpload(part, dir, part.FileName(), &budget)
			failed = append(failed, refused...)
			for _, p := range placed {
				id, err := h.ingest(ctx, lib, p.path)
				if err != nil {
					slog.Warn("books upload: ingest failed", "kind", k.Key, "path", p.path, "err", err)
					failed = append(failed, p.name+": saved, but couldn't be added to the library")
					continue
				}
				added = append(added, id)
				if strings.EqualFold(filepath.Ext(p.path), ".pdf") {
					pdfs = append(pdfs, id)
				}
			}
			if err != nil {
				failed = append(failed, err.Error())
				part.Close()
				break parts
			}
		}
		part.Close()
	}
	if files == 0 && len(failed) == 0 {
		fail(k.Choose)
		return
	}
	slog.Info("books upload", "kind", k.Key, "library_id", lib.ID, "files", files, "added", len(added), "refused", len(failed))
	// A PDF has no cover until one of its pages is picked, so PDFs go to the
	// cover page first; it returns to the tab with the outcome.
	if len(pdfs) > 0 {
		http.Redirect(w, r, coverHref(pdfs, uploadBack(back, k.Tab, len(added), failed)), http.StatusSeeOther)
		return
	}
	if len(added) == 1 && len(failed) == 0 {
		http.Redirect(w, r, bookReaderHref(added[0]), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, uploadBack(back, k.Tab, len(added), failed), http.StatusSeeOther)
}

// uploadBack is the tab an upload returns to, carrying how many books were
// added and a summary of what was refused.
func uploadBack(back, def string, added int, failed []string) string {
	msg := ""
	if len(failed) > 0 {
		const show = 5
		lines := failed
		if len(lines) > show {
			lines = lines[:show]
		}
		// Lines lead with a file's own name, so they are never capitalised.
		msg = "Not added: " + strings.Join(lines, "; ")
		if more := len(failed) - len(lines); more > 0 {
			msg += fmt.Sprintf("; and %d more", more)
		}
		msg += "."
	}
	u := booksBack(back, def, msg)
	if added > 0 {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "added=" + url.QueryEscape(strconv.Itoa(added))
	}
	return u
}

// uploadAdded is a page's ?added= count, 0 when absent or not a count.
func uploadAdded(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("added"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
