package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
)

// A save that takes a place back to the start is usually a deliberate restart,
// and is also exactly what a lost place looks like (#135): the row keeps only
// the newest position, so afterwards nothing says a place was ever there. These
// log lines are that record. They never refuse the save — a restart writes ~0
// legitimately.
const (
	progressStartSecs = 15 // a save below this is "at the start"
	progressPlaceSecs = 60 // a stored position from here up is a place worth keeping
)

// noteProgressReset logs a playback save that moves a real place back to the
// start. Call it before the upsert. load is the kind's own load*Progress; it
// runs only for a save at the start, so ordinary ticks cost nothing.
func noteProgressReset(r *http.Request, kind string, id int64, pos float64, load func(context.Context, int64) (pos, dur float64, completed bool)) {
	if pos >= progressStartSecs {
		return
	}
	if old, _, _ := load(r.Context(), id); old >= progressPlaceSecs {
		logProgressReset(r, kind, id, old, pos)
	}
}

// logProgressReset writes the line. begin says whether the page was opened with
// an explicit start (the save's Referer is the player's own address); the raw
// Referer is not logged.
func logProgressReset(r *http.Request, kind string, id int64, from, to any) {
	begin := false
	if u, err := url.Parse(r.Referer()); err == nil {
		begin = u.Query().Get("begin") == "1"
	}
	slog.Info("progress went back to the start", "kind", kind, "id", id,
		"from", from, "to", to, "begin", begin, "remote", r.RemoteAddr)
}
