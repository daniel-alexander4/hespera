package web

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"

	"hespera/internal/music"
	"hespera/internal/video"
)

// The equalizer for the Roku app, which can't change sound itself: the server
// makes a copy of the song with it (video.EnsureEQ). The app first asks for the
// copy (POST /music/eq/prepare, 204 when it is there) and only then opens
// /stream/track/{id}?eq=…, so that a slow copy never looks like a song that
// won't play. A browser has its own equalizer (player.js) and uses neither.

// musicEQCacheMaxBytes is about 200 songs.
const musicEQCacheMaxBytes = 2 << 30

func (h *Handler) musicEQCacheRoot() string {
	return filepath.Join(h.cfg.DataDir, "cache", "music-eq")
}

// eqCopy is where the song's copy is; "" for a flat setting, which is the file itself.
func (h *Handler) eqCopy(ctx context.Context, trackID int64, t trackFile, bands video.EQBands) (string, error) {
	if bands.Flat() {
		return "", nil
	}
	// The gain that evens out songs, as the browser applies it after its equalizer.
	var lufs, peak float64
	if err := h.db.QueryRowContext(ctx, "SELECT loudness_lufs, loudness_tp FROM music_tracks WHERE id=?", trackID).Scan(&lufs, &peak); err != nil {
		return "", err
	}
	return video.EnsureEQ(ctx, h.musicEQCacheRoot(), t.path, t.st.ModTime(), t.st.Size(), bands, music.LevelGainDB(lufs, peak))
}

func (h *Handler) musicEQPrepare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	trackID, err := strconv.ParseInt(r.FormValue("track_id"), 10, 64)
	bands, eqErr := video.ParseEQ(r.FormValue("eq"))
	if err != nil || eqErr != nil {
		http.Error(w, "invalid song or equalizer setting", http.StatusBadRequest)
		return
	}
	t, ok := h.openTrackFile(w, r, trackID, "musicEQPrepare")
	if !ok {
		return
	}
	defer t.f.Close()
	if _, err := h.eqCopy(r.Context(), trackID, t, bands); err != nil {
		httpError(w, http.StatusInternalServerError, "couldn't make the equalizer copy", "equalizer copy failed", "track_id", trackID, "err", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) streamTrackEQ(w http.ResponseWriter, r *http.Request, trackID int64, t trackFile, eq string) {
	bands, err := video.ParseEQ(eq)
	if err != nil {
		http.Error(w, "invalid equalizer setting", http.StatusBadRequest)
		return
	}
	path, err := h.eqCopy(r.Context(), trackID, t, bands)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "couldn't make the equalizer copy", "equalizer copy failed", "track_id", trackID, "err", err)
		return
	}
	mime := "audio/mpeg"
	if path == "" {
		path, mime = t.path, t.mime
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, path)
}
