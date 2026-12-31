package scan

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"hespera/internal/music"
)

// A compilation the scanner inferred (finalizeCompilations) is known only to
// the database: its files still name their own artists as album artist. Reading
// one of them again therefore files it on that artist's own album, and the
// folder rule cannot bring it back, since an existing compilation never joins a
// cluster. So a scan notes which tracks it took off a compilation, and
// rejoinCompilations puts back those that still belong.

// fileRun is what one scan's files share.
type fileRun struct {
	skipUnchanged bool        // a library walk: a file whose size and mtime are its row's is done
	untagged      *[]string   // when set, receives files to be filed by path instead of filing them
	left          []departure // tracks this scan took off a compilation
}

// departure is a track whose tags, read again, no longer put it on the
// compilation it was on.
type departure struct {
	track, from int64
}

// rejoinCompilations returns departed tracks to the compilation they left, when
// the track's album is still that title and year and the compilation, with all
// of them back, is still by no one act (the rule that made it one). A
// compilation whose remaining files say so in their own tags was never
// inferred: a track that stopped saying it was retagged to leave.
func (s *Scanner) rejoinCompilations(ctx context.Context, left []departure) error {
	byAlbum := map[int64][]int64{}
	var albums []int64
	for _, d := range left {
		if byAlbum[d.from] == nil {
			albums = append(albums, d.from)
		}
		byAlbum[d.from] = append(byAlbum[d.from], d.track)
	}
	for _, album := range albums {
		tagged, err := s.isTaggedCompilation(ctx, album)
		if err != nil {
			return err
		}
		if tagged {
			continue
		}
		if err := s.rejoin(ctx, album, byAlbum[album]); err != nil {
			return fmt.Errorf("rejoin compilation %d: %w", album, err)
		}
	}
	return nil
}

// isTaggedCompilation reports whether a file still on the album carries the
// compilation mark in its own tags. An album with no files left, or whose file
// can't be read, has nothing to say.
func (s *Scanner) isTaggedCompilation(ctx context.Context, album int64) (bool, error) {
	var path string
	err := s.DB.QueryRowContext(ctx, "SELECT abs_path FROM music_tracks WHERE album_id=? ORDER BY id LIMIT 1", album).Scan(&path)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	meta, err := music.ReadTrackMeta(path)
	return err == nil && meta.IsCompilation, nil
}

func (s *Scanner) rejoin(ctx context.Context, album int64, tracks []int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args := []any{album}
	for _, id := range tracks {
		args = append(args, id)
	}
	// back is the departed tracks still on an album of the same title and year.
	back := `SELECT t.id FROM music_tracks t
JOIN music_albums now ON now.id = t.album_id
JOIN music_albums was ON was.id = ?
WHERE t.id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(tracks)), ",") + `)
  AND lower(trim(now.title)) = lower(trim(was.title)) AND now.year = was.year`
	rows, err := tx.QueryContext(ctx, `
SELECT artist_id, COUNT(*) FROM music_tracks
WHERE album_id = ? OR id IN (`+back+`) GROUP BY artist_id`, append([]any{album}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	c := albumCluster{byArtist: map[int64]int{}}
	for rows.Next() {
		var artist int64
		var n int
		if err := rows.Scan(&artist, &n); err != nil {
			return err
		}
		c.byArtist[artist] = n
		c.total += n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if !c.noMajority() {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE music_tracks SET album_id = ? WHERE id IN ("+back+")", append([]any{album}, args...)...); err != nil {
		return err
	}
	return tx.Commit()
}

// followPlays points every play at its track's present album and artist.
// play_history references both ON DELETE CASCADE, so a play left on the album
// or artist a track has moved off is deleted along with that row once it is
// empty. It runs before anything deletes an album or artist.
func followPlays(ctx context.Context, x interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, libraryID int64) error {
	_, err := x.ExecContext(ctx, `
UPDATE play_history SET (album_id, artist_id) =
  (SELECT t.album_id, t.artist_id FROM music_tracks t WHERE t.id = play_history.track_id)
WHERE library_id = ?
  AND EXISTS (SELECT 1 FROM music_tracks t WHERE t.id = play_history.track_id
              AND (t.album_id <> play_history.album_id OR t.artist_id <> play_history.artist_id))`, libraryID)
	return err
}
