package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"hespera/internal/video"
)

const (
	// tvArtDim is the longest side of the copy a TV gets. The Roku app draws on
	// 1280x720 and its widest picture there is 512.
	tvArtDim = 512
	// A stored picture this small is sent as it is: a copy would save nothing.
	tvArtKeepBytes = 60 << 10
	// The copies of a library of thousands are ~30 KB each.
	tvArtCacheMaxBytes = 512 << 20
)

// tvArtMu lets one copy be made at a time: a page asks for dozens of pictures at
// once, and each is an ffmpeg.
var tvArtMu sync.Mutex

func (h *Handler) tvArtCacheRoot() string {
	return filepath.Join(h.cfg.DataDir, "cache", "tv-art")
}

// artTag names a picture's bytes. The path is in it because an album can be
// given another file that is older than the one it had.
func artTag(path string, st os.FileInfo) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", path, st.ModTime().UnixNano(), st.Size())))
	return hex.EncodeToString(sum[:16])
}

// serveArtFile sends a stored picture (path is already resolved under the data
// directory). A browser gets the file itself and asks each time whether it
// changed; its rows and grids ask for ?size=card, a small copy made ahead of time
// (art_cards.go). ?size=tv gets a small copy that may be kept for a day: full-size
// covers were 11 MB for one page of the Roku app, sent again on every visit.
func (h *Handler) serveArtFile(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	tag := artTag(path, st)
	// Uploaded art is user-controlled bytes: never let a browser guess a type.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	size := r.URL.Query().Get("size")
	if size == "card" {
		if c, cst := h.openArtCard(tag, st.Size()); c != nil {
			defer c.Close()
			w.Header().Set("Content-Type", "image/webp")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", `"`+tag+`-card"`)
			http.ServeContent(w, r, "", cst.ModTime(), c)
			return
		}
	}
	if size == "tv" {
		small, err := h.tvArtCopy(r.Context(), path, st, tag)
		if err == nil {
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.Header().Set("Content-Type", artMIMEFromExt(small))
			http.ServeFile(w, r, small)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		slog.Debug("tv picture failed, sending the original", "path", path, "err", err)
	}
	w.Header().Set("Content-Type", artMIMEFromExt(path))
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", `"`+tag+`"`)
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// tvArtCopy returns the file to send a TV: a copy made once, or the original
// when it is small already.
func (h *Handler) tvArtCopy(ctx context.Context, path string, st os.FileInfo, tag string) (string, error) {
	if st.Size() <= tvArtKeepBytes {
		return path, nil
	}
	// A folder per first two digits, which is what PruneCache removes by.
	dir := filepath.Join(h.tvArtCacheRoot(), tag[:2])
	small := filepath.Join(dir, tag+".webp")
	made := func() bool {
		fi, err := os.Stat(small)
		return err == nil && fi.Size() > 0
	}
	if made() {
		return small, nil
	}
	tvArtMu.Lock()
	defer tvArtMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err // whoever asked left while waiting
	}
	if made() {
		return small, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := video.PhotoThumb(ctx, path, small, tvArtDim, 0, false); err != nil {
		return "", err
	}
	return small, nil
}
