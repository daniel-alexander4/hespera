package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"hespera/internal/jobs"
	"hespera/internal/pathguard"
	"hespera/internal/photoscan"
	"hespera/internal/video"
)

// The rows and grids ask for /art/...?size=card: a small copy of the stored
// picture, made ahead of time by one background job. No request makes one. A
// picture without its copy is sent whole, and being asked for is what starts
// the job, so whatever saves a picture need not know about copies.

const (
	// A card is at most 190 CSS px wide on a 1920 screen (TV layout), 380 on 4K.
	artCardW, artCardH = 480, 720
	// A stored picture this small is sent as it is.
	artCardKeepBytes = 30 << 10
	// How long a picture that couldn't be shrunk is left alone.
	artCardRetry = 30 * 24 * time.Hour
)

// artCardsDelay lets a page finish loading, and its other missing copies be
// asked for, before the job is queued. A var for the tests.
var artCardsDelay = 10 * time.Second

func (h *Handler) artCardsRoot() string {
	return filepath.Join(h.cfg.DataDir, "cache", "art-cards")
}

// artCardPath is where the copy of the picture named by tag (artTag) belongs. A
// replaced picture has another tag, so a copy is never out of date. An empty
// file there means the picture couldn't be shrunk.
func (h *Handler) artCardPath(tag string) string {
	return filepath.Join(h.artCardsRoot(), tag+".webp")
}

// openArtCard returns the picture's small copy, or nil to send the original.
func (h *Handler) openArtCard(tag string, size int64) (*os.File, os.FileInfo) {
	if size <= artCardKeepBytes {
		return nil, nil
	}
	f, err := os.Open(h.artCardPath(tag))
	if err != nil {
		h.askForArtCards()
		return nil, nil
	}
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		f.Close()
		return nil, nil
	}
	return f, st
}

// askForArtCards queues the job shortly, once however many pictures ask. It runs
// inside picture requests: it must stay free of disk and database work.
func (h *Handler) askForArtCards() {
	if !h.artCardsAsked.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(artCardsDelay, func() {
		h.artCardsAsked.Store(false)
		h.enqueueArtCards()
	})
}

func (h *Handler) enqueueArtCards() {
	if h.bgCtx.Err() != nil {
		return
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return
	}
	const key = "art-cards"
	claim := h.claimMetaFetch(key)
	if claim == nil {
		return // one is queued or running
	}
	// Not one of the jobs package's cosmetic types: it is short next to the
	// loudness and seek-preview sweeps, and they step aside for it.
	id, err := h.jobs.EnqueueUnique("art_cards", 0, "system", func(ctx context.Context, jobID, _ int64) error {
		defer h.releaseMetaFetch(key, claim)
		return h.makeArtCards(ctx, jobID)
	})
	claim.bind(id)
	if err != nil {
		h.releaseMetaFetch(key, claim)
		slog.Warn("enqueue art cards", "err", err)
	}
}

// startArtCards queues the job at boot when there is something for it to do.
func (h *Handler) startArtCards() {
	todo, stale, err := h.planArtCards()
	if err != nil {
		slog.Warn("art cards: look", "err", err)
		return
	}
	if len(todo)+len(stale) > 0 {
		h.enqueueArtCards()
	}
}

type missingCard struct {
	src, dst string
	size     int64
}

// planArtCards lists the pictures that need a copy, and the files among the
// copies that belong to no picture. It fails rather than guess when a folder
// can't be read: a picture it missed would lose its copy.
func (h *Handler) planArtCards() (todo []missingCard, stale []string, err error) {
	dataDir := filepath.Clean(h.cfg.DataDir)
	wanted := map[string]bool{}
	for _, kind := range []string{"music", "tv", "movies"} {
		dir := filepath.Join(dataDir, "thumbs", kind)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(artMIMEFromExt(e.Name()), "image/") {
				continue
			}
			// Resolved as the handlers do: the path is part of the tag.
			src, err := pathguard.ResolveExistingUnderRoot(dataDir, filepath.Join(dir, e.Name()))
			if err != nil {
				continue // gone since the listing
			}
			st, err := os.Stat(src)
			if err != nil {
				continue
			}
			dst := h.artCardPath(artTag(src, st))
			wanted[filepath.Base(dst)] = true
			if st.Size() <= artCardKeepBytes {
				continue
			}
			if c, err := os.Stat(dst); err == nil && (c.Size() > 0 || time.Since(c.ModTime()) < artCardRetry) {
				continue
			}
			todo = append(todo, missingCard{src: src, dst: dst, size: st.Size()})
		}
	}
	cards, err := os.ReadDir(h.artCardsRoot())
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	for _, c := range cards {
		if !c.IsDir() && !wanted[c.Name()] {
			stale = append(stale, filepath.Join(h.artCardsRoot(), c.Name()))
		}
	}
	return todo, stale, nil
}

// makeArtCards is the job. It steps aside for a waiting scan or match.
func (h *Handler) makeArtCards(ctx context.Context, jobID int64) error {
	start := time.Now()
	todo, stale, err := h.planArtCards()
	if err != nil {
		return fmt.Errorf("list pictures: %w", err)
	}
	progress := func(n int) {
		_, _ = h.db.ExecContext(ctx, "UPDATE scan_jobs SET progress_current=? WHERE id=?", n, jobID)
	}
	_, _ = h.db.ExecContext(ctx, "UPDATE scan_jobs SET progress_total=? WHERE id=?", len(todo), jobID)
	if err := os.MkdirAll(h.artCardsRoot(), 0o755); err != nil {
		return err
	}
	removed := 0
	for _, p := range stale {
		if os.Remove(p) == nil {
			removed++
		}
	}
	made, failed, left := 0, 0, 0
	defer func() {
		slog.Info("art cards", "missing", len(todo), "made", made, "failed", failed, "left", left,
			"removed", removed, "ms", time.Since(start).Milliseconds())
	}()
	for i, c := range todo {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 && h.jobs.HasQueuedInteractive() {
			progress(i)
			return jobs.ErrYielded
		}
		_, orientation := photoscan.ReadEXIF(c.src)
		err := video.ArtCard(ctx, c.src, c.dst, artCardW, artCardH, orientation)
		switch {
		case err == nil:
			made++
			if st, serr := os.Stat(c.dst); serr == nil && st.Size() >= c.size {
				_ = os.WriteFile(c.dst, nil, 0o644) // no smaller: send the original
			}
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, video.ErrBusy):
			left++ // playback has ffmpeg; the next run makes it
		default:
			failed++
			slog.Warn("art card", "path", c.src, "err", err)
			_ = os.WriteFile(c.dst, nil, 0o644)
		}
		if (i+1)%5 == 0 || i+1 == len(todo) {
			progress(i + 1)
		}
	}
	return nil
}
