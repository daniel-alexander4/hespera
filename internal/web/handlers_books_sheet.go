package web

// Books → Sheet music: one search over three free sheet-music libraries.
//
//   - The Mutopia Project gets Free books' whole treatment: its catalog is
//     downloaded once (on Set up) and searched here, and Add copies a piece's
//     PDF into the Books library.
//   - IMSLP is searched live, through its API, when the user submits a search
//     (the podcast directory's precedent: a request the user just made), and a
//     work's files are listed with IMSLP's own copyright labels. Its downloads
//     are behind a human check, so the file links open in the user's browser
//     and Hespera never fetches a score from IMSLP.
//   - CPDL answers automated clients with a bot challenge everywhere it serves
//     files, so it is a link to CPDL's own search and nothing more.
//
// A score downloaded in the browser comes back through "Add a PDF", an upload
// that files it under Sheet Music in the same library. Nothing here contacts
// any of the three before the user acts: Set up, a search, or a click.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"archive/zip"

	"hespera/internal/bookscan"
	"hespera/internal/gutenberg"
	"hespera/internal/pathguard"
	"hespera/internal/sheetmusic"
)

const (
	mutopiaCatalogJob = "mutopia_catalog"
	// imslpResults bounds the IMSLP section of a search.
	imslpResults = 12
	// imslpTimeout bounds a live IMSLP request made while a page renders.
	imslpTimeout = 8 * time.Second
	// maxZipParts bounds how many PDFs one zipped Mutopia piece may unpack to
	// (the largest real one holds a few dozen parts).
	maxZipParts = 200
	// maxUploadBytes bounds "Add a PDF".
	maxUploadBytes = 200 << 20
)

// sheetFetcher is the seam between the handlers and the outside: Mutopia's
// catalog and files, and IMSLP's API. A Handler field so no test makes a live
// request.
type sheetFetcher interface {
	MutopiaCatalog(ctx context.Context, w io.Writer) error
	MutopiaScore(ctx context.Context, p sheetmusic.Piece, w io.Writer) error
	IMSLPSearch(ctx context.Context, q string, limit int) ([]sheetmusic.Work, error)
	IMSLPWork(ctx context.Context, title string) ([]sheetmusic.ScoreFile, error)
}

func (h *Handler) sheetClient() sheetFetcher {
	if h.sheet != nil {
		return h.sheet
	}
	return sheetmusic.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// --- catalog -----------------------------------------------------------------

func (h *Handler) mutopiaJob(ctx context.Context) catalogJob {
	return h.latestCatalogJob(ctx, mutopiaCatalogJob)
}

func (h *Handler) enqueueMutopiaRefresh(ctx context.Context, createdBy string) {
	if h.mutopiaJob(ctx).Active {
		return
	}
	if _, err := h.jobs.EnqueueUnique(mutopiaCatalogJob, 0, createdBy, func(ctx context.Context, jobID, _ int64) error {
		var buf bytes.Buffer
		if err := h.sheetClient().MutopiaCatalog(ctx, &buf); err != nil {
			return fmt.Errorf("download the Mutopia catalog: %w", err)
		}
		pieces, skipped, err := h.sheetCatalog.Replace(buf.Bytes())
		if err != nil {
			return fmt.Errorf("read the Mutopia catalog: %w", err)
		}
		_, _ = h.db.ExecContext(ctx, "UPDATE scan_jobs SET progress_current=?, progress_total=? WHERE id=?", pieces, pieces, jobID)
		slog.Info("mutopia catalog refreshed", "pieces", pieces, "skipped_records", skipped)
		return nil
	}); err != nil {
		slog.Warn("mutopia: enqueue catalog refresh failed", "err", err)
	}
}

// --- page --------------------------------------------------------------------

type sheetCard struct {
	ID         int
	Title      string
	Composer   string
	Detail     string // instrumentation · style
	PreviewURL string
	PageURL    string
	Licence    string
	Parts      bool // a zip of several PDFs
	InLibrary  bool
	BookID     int64
}

// sheetQuery is the page's state, rendered back into every link.
type sheetQuery struct {
	Q, Composer, Instrument, Style string
}

func readSheetQuery(r *http.Request) sheetQuery {
	v := r.URL.Query()
	return sheetQuery{
		Q:          strings.TrimSpace(v.Get("q")),
		Composer:   v.Get("composer"),
		Instrument: v.Get("instrument"),
		Style:      v.Get("style"),
	}
}

func (q sheetQuery) values() url.Values {
	v := url.Values{}
	for k, val := range map[string]string{"q": q.Q, "composer": q.Composer, "instrument": q.Instrument, "style": q.Style} {
		if val != "" {
			v.Set(k, val)
		}
	}
	return v
}

func sheetHref(kind, value string) string {
	return "/books/sheet?" + url.Values{kind: {value}}.Encode()
}

// imslpResult is one IMSLP work in the search's IMSLP section.
type imslpResult struct {
	Name, Composer, Href string
}

func (h *Handler) booksSheet(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/books/sheet" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksSheet", "err", err)
		return
	}
	target, hasLib := h.freeTarget(ctx, libs)
	q := readSheetQuery(r)
	job := h.mutopiaJob(ctx)
	cat := h.sheetCatalog.Catalog()

	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, {Label: "Books", Href: "/books"}},
		"Title":      "Sheet music",
		"Query":      q,
		"Error":      r.URL.Query().Get("error"),
		"Back":       sheetBackURL(r),
	}
	if !hasLib || cat == nil {
		data["NeedsLibrary"] = !hasLib
		data["DefaultFolder"] = filepath.Join(h.cfg.MediaRoot, "Books")
		data["MediaRoot"] = h.cfg.MediaRoot
		data["Library"] = target
		switch {
		case hasLib && job.Active:
			data["CatalogPending"] = true
		case job.Failed && hasLib:
			data["Error"] = job.Error
			data["NeedsSetup"] = true
		default:
			data["NeedsSetup"] = true
		}
		h.render(w, "books_sheet.html", data)
		return
	}

	if time.Since(h.sheetCatalog.RefreshedAt()) > gutenbergCatalogMaxAge {
		h.enqueueMutopiaRefresh(ctx, "user")
	}
	data["Library"] = target
	data["Libraries"] = libs
	data["CatalogDate"] = h.sheetCatalog.RefreshedAt().Format("2 Jan 2006")
	data["CatalogRefreshing"] = job.Active

	listKind, listValue := "", ""
	switch {
	case q.Composer != "":
		listKind, listValue = sheetmusic.KindComposer, q.Composer
	case q.Instrument != "":
		listKind, listValue = sheetmusic.KindInstrument, q.Instrument
	case q.Style != "":
		listKind, listValue = sheetmusic.KindStyle, q.Style
	}
	grid := r.URL.Query().Get("grid") == "1"
	page := pageParam(r)
	fetch := func(off int) ([]sheetmusic.Piece, int) {
		if listKind != "" {
			return cat.List(listKind, listValue, listPageSize, off)
		}
		return cat.Search(q.Q, listPageSize, off)
	}
	switch {
	case listKind != "":
		data["Heading"] = listValue
	case len([]rune(q.Q)) >= freeMinQuery:
		data["Searching"] = true
		if !grid {
			data["Composers"] = sheetFacets(cat, sheetmusic.KindComposer, q.Q)
			data["Instruments"] = sheetFacets(cat, sheetmusic.KindInstrument, q.Q)
			if page == 1 {
				h.imslpSection(ctx, q.Q, data)
			}
			data["CPDLURL"] = sheetmusic.CPDLSearchURL(q.Q)
		}
	default:
		styles := cat.Facets(sheetmusic.KindStyle)
		facets := make([]freeFacet, 0, len(styles))
		for _, s := range styles {
			facets = append(facets, freeFacet{Label: s.Value, Count: s.Count, Href: sheetHref("style", s.Value)})
		}
		data["Categories"] = facets
		h.render(w, "books_sheet.html", data)
		return
	}
	pieces, total := fetch((page - 1) * listPageSize)
	nav, clamped := paginate(page, total, "/books/sheet")
	if clamped != (page-1)*listPageSize {
		pieces, _ = fetch(clamped)
	}
	nav.Query = template.URL(q.values().Encode())
	data["Page"] = nav
	data["Total"] = total
	data["Cards"] = h.sheetCards(ctx, target, pieces)
	data["AddAll"] = listKind != "" && total >= 2 && total <= listPageSize

	if grid {
		h.renderFragment(w, "books_sheet.html", "sheet-cards", data)
		return
	}
	h.render(w, "books_sheet.html", data)
}

// imslpSection fills the search's IMSLP results — or the reason there are
// none, which never fails the page: Mutopia's results are local and stand on
// their own.
func (h *Handler) imslpSection(ctx context.Context, q string, data map[string]any) {
	data["IMSLPSearchURL"] = sheetmusic.IMSLPSearchURL(q)
	ctx, cancel := context.WithTimeout(ctx, imslpTimeout)
	defer cancel()
	works, err := h.sheetClient().IMSLPSearch(ctx, q, imslpResults)
	if err != nil {
		slog.Warn("imslp search failed", "err", err)
		data["IMSLPError"] = "IMSLP didn't answer, so only Mutopia is shown."
		return
	}
	out := make([]imslpResult, 0, len(works))
	for _, w := range works {
		out = append(out, imslpResult{
			Name:     w.Name,
			Composer: w.Composer,
			Href:     "/books/sheet/imslp?" + url.Values{"title": {w.Title}}.Encode(),
		})
	}
	data["IMSLP"] = out
	data["IMSLPSearched"] = true
}

func sheetFacets(cat *sheetmusic.Catalog, kind, q string) []freeFacet {
	found := cat.MatchFacets(kind, q, freeSectionCap)
	out := make([]freeFacet, 0, len(found))
	for _, f := range found {
		out = append(out, freeFacet{Label: f.Value, Count: f.Count, Href: sheetHref(kind, f.Value)})
	}
	return out
}

func (h *Handler) sheetCards(ctx context.Context, lib bookLibrary, pieces []sheetmusic.Piece) []sheetCard {
	out := make([]sheetCard, 0, len(pieces))
	for _, p := range pieces {
		detail := p.Instruments
		if p.Style != "" {
			if detail != "" {
				detail += " · "
			}
			detail += p.Style
		}
		c := sheetCard{
			ID:         p.ID,
			Title:      p.Title,
			Composer:   p.Composer,
			Detail:     detail,
			PreviewURL: p.PreviewURL(),
			PageURL:    p.PageURL(),
			Licence:    p.Licence,
			Parts:      p.Zipped(),
		}
		if dst, err := sheetDestination(lib, p); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.BookID = h.sheetBookID(ctx, lib.ID, p, dst)
			}
		}
		out = append(out, c)
	}
	return out
}

// sheetDestination is where piece p lands in lib — a PDF, or a folder of PDFs
// for a zipped piece — checked to stay inside the library.
func sheetDestination(lib bookLibrary, p sheetmusic.Piece) (string, error) {
	dst := filepath.Join(append([]string{lib.Root}, sheetmusic.RelPath(p, gutenberg.SafeName)...)...)
	if !pathguard.WithinRoot(dst, lib.Root) || filepath.Clean(dst) == filepath.Clean(lib.Root) {
		return "", fmt.Errorf("refusing a path outside the library: %s", dst)
	}
	return dst, nil
}

// sheetBookID is the books row a card's Read button opens: the PDF itself, or
// for a folder of parts the full score (see pdfsIn). 0 until scanned.
func (h *Handler) sheetBookID(ctx context.Context, libID int64, p sheetmusic.Piece, dst string) int64 {
	if !p.Zipped() {
		return h.bookIDAt(ctx, libID, dst)
	}
	parts := pdfsIn(dst)
	if len(parts) == 0 {
		return 0
	}
	return h.bookIDAt(ctx, libID, parts[0])
}

// pdfsIn lists the visible PDFs directly inside dir, by name — except that a
// part named as the score comes first, so Read opens the whole piece rather
// than whichever instrument sorts first ("basso" before "score").
func pdfsIn(dir string) []string {
	out := pdfsByName(dir)
	for i, p := range out {
		if strings.Contains(strings.ToLower(filepath.Base(p)), "score") {
			return append(append([]string{p}, out[:i]...), out[i+1:]...)
		}
	}
	return out
}

func pdfsByName(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") && strings.EqualFold(filepath.Ext(e.Name()), ".pdf") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func sheetBackURL(r *http.Request) string {
	v := r.URL.Query()
	v.Del("error")
	v.Del("grid")
	if len(v) == 0 {
		return r.URL.Path
	}
	return r.URL.Path + "?" + v.Encode()
}

func sheetBack(r *http.Request, msg string) string {
	return booksBack(r.FormValue("back"), "/books/sheet", msg)
}

// --- IMSLP work --------------------------------------------------------------

// booksSheetIMSLP lists one IMSLP work's score files with their copyright
// labels, each linking to IMSLP's own file page — where the user's browser
// downloads it.
func (h *Handler) booksSheetIMSLP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	title := strings.TrimSpace(r.URL.Query().Get("title"))
	if title == "" || len(title) > 512 || strings.ContainsAny(title, "|\r\n") {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	name, composer := sheetmusic.SplitWorkTitle(title)
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, {Label: "Books", Href: "/books"}, {Label: "Sheet music", Href: "/books/sheet"}},
		"Title":      name,
		"WorkName":   name,
		"Composer":   composer,
		"WorkURL":    sheetmusic.WorkURL(title),
		"Back":       sheetBackURL(r),
		"Error":      r.URL.Query().Get("error"),
	}
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksSheetIMSLP", "err", err)
		return
	}
	if lib, ok := h.freeTarget(ctx, libs); ok {
		data["Library"] = lib
		data["HasLibrary"] = true
	}
	tctx, cancel := context.WithTimeout(ctx, imslpTimeout)
	defer cancel()
	files, err := h.sheetClient().IMSLPWork(tctx, title)
	switch {
	case errors.Is(err, sheetmusic.ErrNoWork):
		data["WorkError"] = "IMSLP has no page with that title."
	case err != nil:
		slog.Warn("imslp work failed", "err", err)
		data["WorkError"] = "IMSLP didn't answer. The work's page on IMSLP may still open."
	default:
		// PD and CC pick the badge colour: public domain green, a Creative
		// Commons licence neutral (free to download and play), anything else
		// — "Non-PD US", "Non-PD EU", a missing label — a warning.
		type fileRow struct {
			Description, Copyright, Edition, Href string
			PD, CC                                bool
		}
		rows := make([]fileRow, 0, len(files))
		for _, f := range files {
			// Only PDFs: an engraving file (MusicXML, a Finale zip) is
			// nothing "Add a PDF" can take or the reader can show.
			if !strings.EqualFold(path.Ext(f.Name), ".pdf") {
				continue
			}
			desc := f.Description
			if desc == "" {
				desc = f.Name
			}
			rows = append(rows, fileRow{
				Description: desc,
				Copyright:   f.Copyright,
				Edition:     f.Edition,
				Href:        sheetmusic.IMSLPFileURL(f.Name),
				PD:          strings.HasPrefix(f.Copyright, "Public Domain"), // incl. "(dedicated)"
				CC:          strings.HasPrefix(f.Copyright, "Creative Commons"),
			})
		}
		data["Files"] = rows
	}
	h.render(w, "books_sheet_imslp.html", data)
}

// --- actions -----------------------------------------------------------------

// booksSheetSetup is the tab's one-press start: the Books library if there is
// none, then Mutopia's catalog.
func (h *Handler) booksSheetSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	if msg, err := h.ensureBooksLibrary(ctx, r.FormValue("folder")); err != nil {
		httpError(w, 500, "internal server error", "create books library failed", "handler", "booksSheetSetup", "err", err)
		return
	} else if msg != "" {
		http.Redirect(w, r, sheetBack(r, msg), http.StatusSeeOther)
		return
	}
	if !h.sheetCatalog.Ready() {
		h.enqueueMutopiaRefresh(ctx, "user")
	}
	http.Redirect(w, r, "/books/sheet", http.StatusSeeOther)
}

func (h *Handler) booksSheetRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	h.enqueueMutopiaRefresh(r.Context(), "user")
	http.Redirect(w, r, sheetBack(r, ""), http.StatusSeeOther)
}

func (h *Handler) booksSheetStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	job := h.mutopiaJob(r.Context())
	msg := ""
	if job.Failed {
		msg = job.Error
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ready":   h.sheetCatalog.Ready() && !job.Active,
		"pending": job.Active,
		"error":   msg,
	})
}

func (h *Handler) booksSheetAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addSheetPiece(r.Context(), r.FormValue("id"))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, sheetBack(r, res.Message), http.StatusSeeOther)
}

func (h *Handler) addSheetPiece(ctx context.Context, rawID string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	id, err := strconv.Atoi(strings.TrimSpace(rawID))
	if err != nil || id <= 0 {
		return fail(http.StatusBadRequest, "That isn't a Mutopia piece number.")
	}
	cat := h.sheetCatalog.Catalog()
	if cat == nil {
		return fail(http.StatusConflict, "Set up Sheet music first.")
	}
	p, ok := cat.Piece(id)
	if !ok {
		return fail(http.StatusNotFound, "That piece isn't in the Mutopia catalog.")
	}
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		slog.Error("mutopia add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	lib, ok := h.freeTarget(ctx, libs)
	if !ok {
		return fail(http.StatusConflict, "Set up a Books library first.")
	}
	dst, err := sheetDestination(lib, p)
	if err != nil {
		slog.Error("mutopia add: destination escaped the library", "id", id, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this piece.")
	}

	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if err := h.downloadSheetPiece(ctx, p, dst); err != nil {
			slog.Warn("mutopia add", "id", id, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this piece: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}

	files := []string{dst}
	if p.Zipped() {
		files = pdfsIn(dst)
	}
	scanner := bookscan.New(h.cfg, h.db)
	var bookID int64
	for i, f := range files {
		bid, err := scanner.ScanFile(ctx, lib.ID, f)
		if err != nil {
			slog.Warn("mutopia add: ingest failed", "id", id, "path", f, "err", err)
			return fail(http.StatusInternalServerError, "The piece was saved but couldn't be added to the library: "+err.Error())
		}
		if i == 0 {
			bookID = bid
		}
	}
	h.enqueueBookThumbs(lib.ID, scanner)
	slog.Info("mutopia add", "id", id, "outcome", state, "library_id", lib.ID, "book_id", bookID, "files", len(files))
	return addResult{OK: true, State: state, BookID: bookID, Href: fmt.Sprintf("/books/view?id=%d", bookID)}, http.StatusOK
}

// enqueueBookThumbs leaves cover thumbnails to the background: cosmetic, and
// they need ffmpeg.
func (h *Handler) enqueueBookThumbs(libID int64, scanner *bookscan.Scanner) {
	_, _ = h.jobs.EnqueueUnique("book_thumb", libID, "system", func(ctx context.Context, jobID, libID int64) error {
		return scanner.GenerateThumbsMissing(ctx, jobID, libID)
	})
}

// downloadSheetPiece writes piece p to dst through a hidden temp in the same
// folder (the scanner and the watcher skip dot-names), checked to be a PDF —
// or, for a zipped piece, unpacked into a hidden temp folder of PDFs that is
// renamed into place whole.
func (h *Handler) downloadSheetPiece(ctx context.Context, p sheetmusic.Piece, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return fmt.Errorf("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)

	tmp, err := os.CreateTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	err = h.sheetClient().MutopiaScore(ctx, p, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, sheetmusic.ErrTooLarge) {
		return fmt.Errorf("it is larger than %d MB", sheetmusic.MaxScoreBytes>>20)
	}
	if err != nil {
		return err
	}
	if !p.Zipped() {
		if !fileIsPDF(tmpName) {
			return errors.New("the download wasn't a PDF")
		}
		if _, err := os.Stat(dst); err == nil {
			return nil
		}
		return os.Rename(tmpName, dst)
	}

	if !isZipFile(tmpName) {
		return errors.New("the download wasn't a zip of PDFs")
	}
	tmpDir, err := os.MkdirTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir) // a no-op once renamed
	n, err := unzipPDFs(tmpName, tmpDir)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("the download had no PDFs in it")
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(tmpDir, dst)
}

// unzipPDFs extracts the PDFs of a zip into dir, flat: each entry's base name
// only (through SafeName), so no entry can name a path outside dir; every
// part checked to be a PDF and capped in size and number.
func unzipPDFs(zipPath, dir string) (int, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, fmt.Errorf("the download wasn't a readable zip: %w", err)
	}
	defer zr.Close()
	n := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !strings.EqualFold(path.Ext(f.Name), ".pdf") {
			continue
		}
		if n >= maxZipParts {
			return n, fmt.Errorf("the download has more than %d parts", maxZipParts)
		}
		base := strings.TrimSuffix(path.Base(strings.ReplaceAll(f.Name, "\\", "/")), path.Ext(f.Name))
		name := gutenberg.SafeName(base, fmt.Sprintf("part %d", n+1)) + ".pdf"
		out := filepath.Join(dir, name)
		if _, err := os.Stat(out); err == nil {
			out = filepath.Join(dir, fmt.Sprintf("%s (%d).pdf", strings.TrimSuffix(name, ".pdf"), n+1))
		}
		if err := extractPDF(f, out); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func extractPDF(f *zip.File, out string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	w, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	cerr := copyLimited(w, rc, sheetmusic.MaxScoreBytes)
	if err := w.Close(); cerr == nil {
		cerr = err
	}
	if cerr == nil && !fileIsPDF(out) {
		cerr = fmt.Errorf("%s in the download isn't a PDF", path.Base(f.Name))
	}
	return cerr
}

func copyLimited(w io.Writer, r io.Reader, max int64) error {
	n, err := io.Copy(w, io.LimitReader(r, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return fmt.Errorf("a part is larger than %d MB", max>>20)
	}
	return nil
}

func fileIsPDF(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 5)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return sheetmusic.IsPDF(head)
}

// --- Add a PDF -----------------------------------------------------------------

// booksSheetUpload files a PDF the user downloaded in their browser (from IMSLP
// or CPDL, whose files Hespera cannot fetch) under Sheet Music in the target
// library, and opens it. The body is streamed straight into a hidden temp in
// the destination folder, never held in memory.
func (h *Handler) booksSheetUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	back := "/books/sheet"
	fail := func(msg string) {
		http.Redirect(w, r, booksBack(back, "/books/sheet", msg), http.StatusSeeOther)
	}
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksSheetUpload", "err", err)
		return
	}
	lib, ok := h.freeTarget(ctx, libs)
	if !ok {
		fail("Set up a Books library first.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		fail("Choose a PDF file to add.")
		return
	}
	dir := filepath.Join(lib.Root, sheetmusic.Folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail("Couldn't create the Sheet Music folder: " + err.Error())
		return
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		fail("The library folder leads outside your media folder.")
		return
	}
	sweepStaleDownloads(dir)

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
			saved, err = savePDFUpload(part, dir)
			if err != nil {
				fail(err.Error())
				return
			}
		}
		part.Close()
	}
	if saved == "" {
		fail("Choose a PDF file to add.")
		return
	}
	scanner := bookscan.New(h.cfg, h.db)
	bookID, err := scanner.ScanFile(ctx, lib.ID, saved)
	if err != nil {
		slog.Warn("sheet upload: ingest failed", "path", saved, "err", err)
		fail("The PDF was saved but couldn't be added to the library: " + err.Error())
		return
	}
	h.enqueueBookThumbs(lib.ID, scanner)
	slog.Info("sheet upload", "library_id", lib.ID, "book_id", bookID)
	http.Redirect(w, r, fmt.Sprintf("/books/view?id=%d", bookID), http.StatusSeeOther)
}

// savePDFUpload streams one uploaded file into dir under its own (safe) name,
// refusing anything that isn't a PDF. A name already taken gets " (2)", " (3)"…
func savePDFUpload(part *multipart.Part, dir string) (string, error) {
	tmp, err := os.CreateTemp(dir, ".hespera-dl-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	n, err := io.Copy(tmp, io.LimitReader(part, maxUploadBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || n > maxUploadBytes:
		return "", fmt.Errorf("that file is larger than %d MB", maxUploadBytes>>20)
	case err != nil:
		return "", errors.New("the upload didn't arrive whole")
	case !fileIsPDF(tmpName):
		return "", errors.New("that file isn't a PDF")
	}
	raw := strings.ReplaceAll(part.FileName(), "\\", "/")
	base := path.Base(raw)
	base = strings.TrimSuffix(base, path.Ext(base))
	name := gutenberg.SafeName(base, "Sheet music")
	for i := 1; i < 1000; i++ {
		candidate := name + ".pdf"
		if i > 1 {
			candidate = fmt.Sprintf("%s (%d).pdf", name, i)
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
