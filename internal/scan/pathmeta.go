package scan

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"hespera/internal/music"
	"hespera/internal/organize"
	"hespera/internal/pathguard"
)

// A file whose tags name neither an artist nor an album is filed by its path:
// ".../Artist/Album/03 Title.mp3". Only the folders between the library root
// and the file count.

const (
	unknownArtist = "Unknown Artist"
	unknownAlbum  = "Unknown Album"
)

// FiledByPath reports whether a file's tags say nothing about whose track it is
// or what it is on, so its library row comes from its path.
func FiledByPath(m music.TrackMeta) bool {
	return m.Artist == unknownArtist && m.Album == unknownAlbum
}

var (
	// discFolder is a folder that is one disc of the album above it.
	discFolder = regexp.MustCompile(`(?i)^(?:cd|dis[ck])\s*(\d{1,2})$`)
	// folderYear is the "(1980)" an album folder ends with.
	folderYear = regexp.MustCompile(`^(.*\S)\s*\(((?:19|20)\d{2})\)$`)
	// discTrack is Tidy names' multi-disc file name, "2-05 - Title".
	discTrack = regexp.MustCompile(`^(\d{1,2})-(\d{2}) - (.+)$`)
)

// fillFromPath gives a track its folders' album and artist, and a title without
// the track number its file name starts with.
//
// When most of the file's folder is already one album, the file is on that
// album. Otherwise the folder above the file is the album. The one above that is the artist,
// unless it is a folder of many acts (see folderArtist). A file with a single
// folder above it has no way to say which of the two that folder is: it is the
// artist when the library already has an artist of that name, else the album.
// An artist the path does not establish stays Unknown Artist, which no match
// accepts and Tidy names never moves.
func (s *Scanner) fillFromPath(ctx context.Context, libraryID int64, path string, m *music.TrackMeta) error {
	var root string
	if err := s.DB.QueryRowContext(ctx, "SELECT root_path FROM libraries WHERE id=?", libraryID).Scan(&root); err != nil {
		return err
	}
	root, _, err := pathguard.ResolveLibraryRoot(s.Cfg.MediaRoot, root)
	if err != nil {
		return err
	}

	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if m.Title == stem {
		if d := discTrack.FindStringSubmatch(stem); d != nil {
			disc, _ := strconv.Atoi(d[1])
			track, _ := strconv.Atoi(d[2])
			m.Title = d[3]
			setIfZero(&m.Disc, disc)
			setIfZero(&m.Track, track)
		} else if rest, n, ok := organize.StripTrackNumber(stem, audioFilesIn(filepath.Dir(path))); ok {
			m.Title = rest
			setIfZero(&m.Track, n)
		}
	}

	dir := filepath.Dir(path)
	if joined, err := s.joinFolderAlbum(ctx, libraryID, dir, m); err != nil || joined {
		return err
	}
	if d := discFolder.FindStringSubmatch(filepath.Base(dir)); d != nil && filepath.Dir(dir) != root {
		disc, _ := strconv.Atoi(d[1])
		setIfZero(&m.Disc, disc)
		dir = filepath.Dir(dir)
	}
	if !strings.HasPrefix(dir, strings.TrimSuffix(root, string(os.PathSeparator))+string(os.PathSeparator)) {
		return nil // loose in the library root
	}
	album, parent := filepath.Base(dir), filepath.Dir(dir)
	if parent == root {
		name, err := s.libraryArtist(ctx, libraryID, album)
		if err != nil {
			return err
		}
		if name != "" {
			creditAlbumArtist(m, name)
			return nil
		}
	} else {
		name, err := s.folderArtist(ctx, libraryID, parent)
		if err != nil {
			return err
		}
		if name != "" {
			creditAlbumArtist(m, name)
		}
	}
	if y := folderYear.FindStringSubmatch(album); y != nil {
		album = y[1]
		if m.Year == 0 {
			m.Year, _ = strconv.Atoi(y[2])
		}
	}
	m.Album = album
	return nil
}

// creditAlbumArtist makes name the album's artist and the track's. On a various
// artists album the track's own artist is the one its file name gives
// ("Artist - Title"), if any.
func creditAlbumArtist(m *music.TrackMeta, name string) {
	if !music.IsGenericCompilationArtist(name) {
		m.Artist, m.AlbumArtist = name, name
		return
	}
	m.AlbumArtist, m.IsCompilation = "Various Artists", true
	if artist, title := music.ParseFilenameArtistTitle(m.Title); artist != "" {
		m.Artist, m.Title = artist, title
	}
}

// joinFolderAlbum puts the track on the album its folder holds: the only one
// with tracks there, holding more than half of the folder's audio files. A
// folder that mixes albums, or is mostly unidentified files beside one tagged
// one, says nothing.
func (s *Scanner) joinFolderAlbum(ctx context.Context, libraryID int64, dir string, m *music.TrackMeta) (bool, error) {
	from, to := pathRange(dir)
	rows, err := s.DB.QueryContext(ctx, `
SELECT al.title, al.year, ar.name, COUNT(*)
FROM music_tracks t
JOIN music_albums al ON al.id = t.album_id
JOIN music_artists ar ON ar.id = al.album_artist_id
WHERE t.library_id = ? AND t.abs_path >= ? AND t.abs_path < ?
  AND instr(substr(t.abs_path, ?), ?) = 0
  AND al.title <> 'Unknown Album'
GROUP BY al.id LIMIT 2`,
		libraryID, from, to, utf8.RuneCountInString(from)+1, string(os.PathSeparator))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var album, artist string
	var year, tracks, albums int
	for rows.Next() {
		if err := rows.Scan(&album, &year, &artist, &tracks); err != nil {
			return false, err
		}
		albums++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if albums != 1 || tracks*2 <= audioFilesIn(dir) {
		return false, nil
	}
	m.Album, m.Year = album, year
	creditAlbumArtist(m, artist)
	return true, nil
}

// pathRange bounds the paths under dir: [dir/, dir0), '0' being the character
// after '/'. The UNIQUE(library_id, abs_path) index serves the range.
func pathRange(dir string) (from, to string) {
	dir = strings.TrimSuffix(dir, string(os.PathSeparator))
	return dir + string(os.PathSeparator), dir + string(rune(os.PathSeparator+1))
}

func setIfZero(p *int, v int) {
	if *p <= 0 {
		*p = v
	}
}

// audioFilesIn counts the audio files in a folder: the highest track number a
// file name there can start with.
func audioFilesIn(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") && music.IsAudioExt(filepath.Ext(e.Name())) {
			n++
		}
	}
	return n
}

// libraryArtist is the library's own spelling of an artist name, "" when it has
// no such artist.
func (s *Scanner) libraryArtist(ctx context.Context, libraryID int64, name string) (string, error) {
	var got string
	err := s.DB.QueryRowContext(ctx,
		"SELECT name FROM music_artists WHERE library_id=? AND name=? COLLATE NOCASE ORDER BY id LIMIT 1", libraryID, name).Scan(&got)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return got, err
}

// containerArtists is how many acts' albums a folder holds before it is a
// folder of many acts ("A Music", "Soul", "Downloads") and not one artist's.
// Two still happens inside an artist's own folder: a second billing ("Elvis
// Costello" and "Elvis Costello & The Attractions").
const containerArtists = 3

// folderArtist is the artist a folder of albums is named after, "" when the
// tagged music under it shows it is not an artist's folder.
func (s *Scanner) folderArtist(ctx context.Context, libraryID int64, dir string) (string, error) {
	name, err := s.libraryArtist(ctx, libraryID, filepath.Base(dir))
	if err != nil || name != "" {
		return name, err
	}
	from, to := pathRange(dir)
	var acts int
	if err := s.DB.QueryRowContext(ctx, `
SELECT COUNT(DISTINCT al.album_artist_id)
FROM music_tracks t
JOIN music_albums al ON al.id = t.album_id
JOIN music_artists ar ON ar.id = al.album_artist_id
WHERE t.library_id = ? AND t.abs_path >= ? AND t.abs_path < ? AND ar.name <> 'Unknown Artist'`,
		libraryID, from, to).Scan(&acts); err != nil {
		return "", err
	}
	if acts >= containerArtists {
		return "", nil
	}
	return filepath.Base(dir), nil
}
