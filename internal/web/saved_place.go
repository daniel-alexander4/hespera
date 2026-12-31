package web

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
)

// progressLoad reads one file's saved playback place (a kind's load*Progress).
// No row is a file never opened: zeros and no error. An error means the place is
// unknown, and must never be shown to a player as "at the start".
type progressLoad func(ctx context.Context, id int64) (pos, dur float64, completed bool, err error)

func scanProgress(row *sql.Row) (pos, dur float64, completed bool, err error) {
	var c int
	err = row.Scan(&pos, &dur, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	return pos, dur, c == 1, err
}

// setResume fills in a playback session's saved place. When it can't be read the
// session says so instead: a player that took it for a start at 0 would save
// that over the real place. The stream itself is unaffected, so a session asked
// for at an explicit position still plays.
func (h *Handler) setResume(ctx context.Context, resp *playbackSessionResponse, kind string, id int64, load progressLoad) {
	pos, dur, done, err := load(ctx, id)
	if err != nil {
		notePlaceUnread(ctx, kind, id, err)
		resp.ResumeUnknown = true
		return
	}
	resp.ResumePosition = resumePosition(pos, dur)
	resp.DurationSecs = maxf(resp.DurationSecs, dur)
	resp.Completed = done
}

// notePlaceUnread logs a saved place that couldn't be read, unless the read
// only failed because the request is over.
func notePlaceUnread(ctx context.Context, kind string, id int64, err error) {
	if ctx.Err() != nil {
		return
	}
	slog.Warn("saved place not read", "kind", kind, "id", id, "err", err)
}
