package web

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"hespera/internal/pathguard"
)

// bookSaveMaxBytes caps a saved PDF — the same 500 MiB the Textbooks and
// Comics intakes accept (maxComicBytes), since a marked-up textbook is that
// textbook plus a little. A var so a test can lower it.
var bookSaveMaxBytes int64 = maxComicBytes

// bookFileVersion names one state of a book's file: its size and its mtime to
// the nanosecond. The reader page carries it, and a save hands it back, so a
// file that changed in between — marked up on another device, replaced on
// disk — is never silently overwritten.
func bookFileVersion(fi os.FileInfo) string {
	return fmt.Sprintf("%d-%d", fi.Size(), fi.ModTime().UnixNano())
}

// bookSave writes a PDF's markup back into the file: the reader's pdf.js
// (nib's vendored copy) serializes the document with its highlights, drawings
// and text boxes, and POSTs it here. The PDF is changed in place, because that
// is where every PDF reader — nib included — looks for markup.
//
// POST /book/save?id=N&v=<version>&base=<bytes>, body = the update only.
// POST /book/save?id=N&v=<version>&overwrite=1,  body = the whole PDF.
//
// pdf.js always saves incrementally: what it returns is the file exactly as it
// loaded it, then an appended update holding every mark made since. So the
// reader sends only that update and the length it loaded (base), and the file
// is rebuilt here as its first base bytes plus the update. Sending the whole
// PDF back cost the browser about 15 times the file's size — a 476 MB textbook
// killed the tab — and a 52 MB one took 7 s; the update is a few KB. The first
// base bytes are still what pdf.js loaded because v names the file as this
// reader last saw it, and every save before this one wrote those same bytes
// back. The rebuilt file must chain like an incremental update or nothing is
// written (checkIncrementalUpdate). Save anyway (overwrite=1, after a 412)
// replaces a file somebody else changed, whose start is no longer what this
// reader loaded, so it sends the whole PDF.
//
// Guards, all before the file is replaced: POST only (and same-origin, via the
// global csrfGuard); the row must be a PDF; its file must resolve, symlinks
// followed, inside the root of the row's own library and be a regular file
// (the delete handler's rule); v must name the file as it is now (412 — the
// reader then offers to save anyway); a whole PDF must start %PDF-; the body
// must fit bookSaveMaxBytes. The write is a dot-named temp file in the same
// folder (the scanner and the watcher skip dot-files), fsynced, given the old
// file's permissions, then renamed over it — a crash leaves either the old file
// or the new one, never half of one. The row's size and mtime follow, so the
// next scan sees an unchanged file and a later move still relinks its reading
// progress.
func (h *Handler) bookSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("id")), 10, 64)
	if err != nil || id <= 0 {
		jsonError(w, "book not found", http.StatusNotFound)
		return
	}
	var absPath, format, libRoot string
	err = h.db.QueryRowContext(ctx,
		`SELECT b.abs_path, b.format, l.root_path FROM books b JOIN libraries l ON l.id = b.library_id WHERE b.id=?`, id,
	).Scan(&absPath, &format, &libRoot)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && format != "pdf") {
		jsonError(w, "book not found", http.StatusNotFound)
		return
	}
	if err != nil {
		jsonError(w, "database error", http.StatusInternalServerError)
		return
	}
	refuse := func(status int, reason, msg string) {
		slog.Warn("book save refused", "book_id", id, "path", absPath, "reason", reason)
		jsonError(w, msg, status)
	}

	resolved, err := pathguard.ResolveExistingUnderRoot(libRoot, absPath)
	if err != nil || resolved == filepath.Clean(libRoot) {
		refuse(http.StatusForbidden, "outside library", "This file isn't inside the library's folder, so Hespera won't change it.")
		return
	}

	h.bookSaveMu.Lock()
	defer h.bookSaveMu.Unlock()

	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		refuse(http.StatusForbidden, "not a regular file", "This isn't a regular file, so Hespera won't change it.")
		return
	}
	q := r.URL.Query()
	overwrite := q.Get("overwrite") == "1"
	var base int64 = -1 // -1: the body is the whole PDF
	if b := q.Get("base"); b != "" {
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 || overwrite {
			refuse(http.StatusBadRequest, "bad base", "That save can't be applied.")
			return
		}
		base = n
	}
	if !overwrite && base < 0 {
		refuse(http.StatusBadRequest, "no base", "That save can't be applied.")
		return
	}
	if !overwrite && q.Get("v") != bookFileVersion(fi) {
		refuse(http.StatusPreconditionFailed, "changed since opened", "This file changed after you opened it.")
		return
	}
	if base > fi.Size() {
		refuse(http.StatusBadRequest, "base past end", "That save can't be applied.")
		return
	}

	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, bookSaveMaxBytes))
	if base < 0 {
		if head, err := body.Peek(5); err != nil || !bytes.Equal(head, []byte("%PDF-")) {
			refuse(http.StatusBadRequest, "not a pdf", "That isn't a PDF.")
			return
		}
	}

	dir := filepath.Dir(resolved)
	tmp, err := os.CreateTemp(dir, ".hespera-save-*.pdf")
	if err != nil {
		refuse(http.StatusInternalServerError, "temp create", "Couldn't save: "+permissionHint(err))
		return
	}
	tmpName := tmp.Name()
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if base > 0 {
		src, err := os.Open(resolved)
		if err != nil {
			refuse(http.StatusInternalServerError, "open", "Couldn't save: "+err.Error())
			return
		}
		_, err = io.CopyN(tmp, src, base) // copy_file_range on Linux: no trip through memory
		_ = src.Close()
		if err != nil {
			refuse(http.StatusInternalServerError, "copy", "Couldn't save: "+err.Error())
			return
		}
	}
	if _, err := io.Copy(tmp, body); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			refuse(http.StatusRequestEntityTooLarge, "too large", "That PDF is too large to save.")
			return
		}
		refuse(http.StatusInternalServerError, "write", "Couldn't save: "+err.Error())
		return
	}
	if base > 0 {
		if err := checkIncrementalUpdate(tmp, base); err != nil {
			refuse(http.StatusBadRequest, "not an update: "+err.Error(), "That save doesn't fit this file, so nothing was written.")
			return
		}
	}
	if err := tmp.Chmod(fi.Mode().Perm()); err != nil {
		refuse(http.StatusInternalServerError, "chmod", "Couldn't save: "+err.Error())
		return
	}
	if err := tmp.Sync(); err != nil {
		refuse(http.StatusInternalServerError, "sync", "Couldn't save: "+err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		refuse(http.StatusInternalServerError, "close", "Couldn't save: "+err.Error())
		return
	}
	if err := os.Rename(tmpName, resolved); err != nil {
		refuse(http.StatusInternalServerError, "rename", "Couldn't save: "+permissionHint(err))
		return
	}
	done = true

	nfi, err := os.Stat(resolved)
	if err != nil {
		refuse(http.StatusInternalServerError, "stat after save", "Saved, but couldn't read the file back: "+err.Error())
		return
	}
	if _, err := h.db.ExecContext(ctx,
		"UPDATE books SET file_size_bytes=?, mtime_unix=?, updated_at=datetime('now') WHERE id=?",
		nfi.Size(), nfi.ModTime().Unix(), id); err != nil {
		// The file is saved; the next scan brings the row up to date.
		slog.Warn("book save: row update failed", "book_id", id, "err", err)
	}
	slog.Info("book saved", "book_id", id, "bytes", nfi.Size())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": bookFileVersion(nfi)})
}

// checkIncrementalUpdate reports whether f — a book's first base bytes plus
// an update the reader sent — reads as one more revision of that book: the
// last startxref points into the update, at an xref section (a table or an
// xref stream object), and that section's /Prev points back inside the first
// base bytes, at an xref section too. pdf.js computes both offsets from the
// length it loaded, so a base that isn't that length, or bytes that aren't an
// update, fail here and the file is left alone.
func checkIncrementalUpdate(f *os.File, base int64) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	size := fi.Size()
	tailLen := min(size, 1024)
	end := make([]byte, tailLen)
	if _, err := f.ReadAt(end, size-tailLen); err != nil {
		return err
	}
	m := startxrefRe.FindAllSubmatch(end, -1)
	if m == nil {
		return errors.New("no startxref at the end")
	}
	xref, err := strconv.ParseInt(string(m[len(m)-1][1]), 10, 64)
	if err != nil || xref < base || xref >= size {
		return errors.New("startxref outside the update")
	}
	section := make([]byte, min(size-xref, 1<<20))
	if _, err := f.ReadAt(section, xref); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if !xrefSectionAt(section) {
		return errors.New("startxref is not at an xref section")
	}
	p := prevRe.FindSubmatch(section)
	if p == nil {
		return errors.New("no /Prev")
	}
	prev, err := strconv.ParseInt(string(p[1]), 10, 64)
	if err != nil || prev < 0 || prev >= base {
		return errors.New("/Prev outside the original")
	}
	head := make([]byte, min(base-prev, 64))
	if _, err := f.ReadAt(head, prev); err != nil {
		return err
	}
	if !xrefSectionAt(head) {
		return errors.New("/Prev is not at an xref section")
	}
	return nil
}

var (
	startxrefRe = regexp.MustCompile(`startxref\s+(\d+)`)
	prevRe      = regexp.MustCompile(`/Prev\s+(\d+)`)
	xrefObjRe   = regexp.MustCompile(`^\d+\s+\d+\s+obj\b`)
)

// xrefSectionAt: b begins, after white space, with a cross-reference table
// ("xref") or an object (an xref stream).
func xrefSectionAt(b []byte) bool {
	b = bytes.TrimLeft(b, "\x00\t\n\f\r ")
	return bytes.HasPrefix(b, []byte("xref")) || xrefObjRe.Match(b)
}
