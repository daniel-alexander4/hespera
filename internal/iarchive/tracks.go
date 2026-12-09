package iarchive

import (
	"sort"
	"strconv"
	"strings"
)

// IDFromDetailsURL reads an item id back out of the details-page address
// DetailsURL wrote. Anything else — another host, another path, an id that
// isn't one — is refused, so a stored address can only ever name an item.
func IDFromDetailsURL(u string) (string, bool) {
	const prefix = "https://" + Host + "/details/"
	id, found := strings.CutPrefix(u, prefix)
	if !found || !ValidID(id) {
		return "", false
	}
	return id, true
}

// SortTracks puts an item's audio files in playing order and says how it
// decided. By track number when every file carries a positive number of its
// own ("track"); otherwise by name, numbers compared as numbers ("name"). A
// repeated number — discs that each start at 1 — falls back to names, which
// carry the disc (d1t01, d2t01).
func SortTracks(files []File) string {
	tracks := make(map[string]int, len(files))
	seen := make(map[int]bool, len(files))
	byTrack := len(files) > 0
	for _, f := range files {
		n := trackNumber(f.Track)
		if n <= 0 || seen[n] {
			byTrack = false
			break
		}
		seen[n] = true
		tracks[f.Name] = n
	}
	if byTrack {
		sort.SliceStable(files, func(i, j int) bool { return tracks[files[i].Name] < tracks[files[j].Name] })
		return "track"
	}
	sort.SliceStable(files, func(i, j int) bool { return NaturalLess(files[i].Name, files[j].Name) })
	return "name"
}

// trackNumber reads "3" or "03" or "3/12"; anything else is 0.
func trackNumber(t string) int {
	t, _, _ = strings.Cut(strings.TrimSpace(t), "/")
	n, err := strconv.Atoi(strings.TrimSpace(t))
	if err != nil {
		return 0
	}
	return n
}

// NaturalLess orders names with runs of digits compared as numbers, so
// "Episode 2" sorts before "Episode 10". Leading zeros don't count.
func NaturalLess(a, b string) bool {
	for a != "" && b != "" {
		da, db := digitRun(a), digitRun(b)
		if da > 0 && db > 0 {
			na := strings.TrimLeft(a[:da], "0")
			nb := strings.TrimLeft(b[:db], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func digitRun(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}
