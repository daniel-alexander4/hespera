package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// The JSON the music pages answer a non-browser client with (the Roku app in
// roku/). Each page keeps its one handler and its one set of queries; only the
// last step differs. The shapes are declared here, never a template's view
// model, so a template change cannot break the TV: TestMusicJSONContract
// compares them with the sample files the app's own tests read.

// musicCard is one tile: an artist, an album or a playlist. Art is a path on
// this server, "" when there is no picture.
type musicCard struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Art      string `json:"art"`
}

// eraJSON is the years slider's range; zeros where no album has a year.
type eraJSON struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

func eraRange(p *eraPickerData) eraJSON {
	if p == nil {
		return eraJSON{}
	}
	return eraJSON{Min: p.MinYear, Max: p.MaxYear}
}

type musicLibraryJSON struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type musicHomeJSON struct {
	Libraries     []musicLibraryJSON `json:"libraries"`
	RecentArtists []musicCard        `json:"recentArtists"`
	RecentAlbums  []musicCard        `json:"recentAlbums"`
	Playlists     []musicCard        `json:"playlists"`
	Compilations  []musicCard        `json:"compilations"`
	Era           eraJSON            `json:"era"`
	Unmatched     int                `json:"unmatched"`
}

type musicPageJSON struct {
	Page       int         `json:"page"`
	TotalPages int         `json:"totalPages"`
	Cards      []musicCard `json:"cards"`
}

type musicArtistJSON struct {
	ID           int64       `json:"id"`
	Name         string      `json:"name"`
	Art          string      `json:"art"`
	Bio          string      `json:"bio"`
	Albums       []musicCard `json:"albums"`
	Compilations []musicCard `json:"compilations"`
	// Similar artists outside the library have id 0 and a picture elsewhere.
	Similar []musicCard `json:"similar"`
}

type musicTrackJSON struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Disc   int    `json:"disc"`
	Track  int    `json:"track"`
}

type musicAlbumJSON struct {
	ID          int64            `json:"id"`
	Title       string           `json:"title"`
	Year        int              `json:"year"`
	ArtistID    int64            `json:"artistId"`
	Artist      string           `json:"artist"`
	Compilation bool             `json:"compilation"`
	Art         string           `json:"art"`
	Tracks      []musicTrackJSON `json:"tracks"`
}

// acceptsJSON is requestWantsJSON without its X-Requested-With arm. A page that
// also serves HTML fragments must use this one: grid_pager.js sends that header
// and expects cards back.
func acceptsJSON(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
}

func artURL(kind string, id int64, artPath string) string {
	if artPath == "" {
		return ""
	}
	return fmt.Sprintf("/art/%s/%d", kind, id)
}

// dotted joins the parts that aren't empty the way the cards do: "Rainbow · 1975".
func dotted(parts ...string) string {
	kept := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " · ")
}

func yearText(year int) string {
	if year <= 0 {
		return ""
	}
	return strconv.Itoa(year)
}

func songCount(n int) string {
	if n == 1 {
		return "1 song"
	}
	return fmt.Sprintf("%d songs", n)
}

// musicCards maps rows to cards, never nil, so an empty list is [] and not null.
func musicCards[T any](rows []T, card func(T) musicCard) []musicCard {
	out := make([]musicCard, 0, len(rows))
	for _, row := range rows {
		out = append(out, card(row))
	}
	return out
}

func compilationCard(c compilationAlbumRow) musicCard {
	return musicCard{ID: c.ID, Title: c.Title, Subtitle: strings.TrimSpace(yearText(c.Year) + " " + c.DiscText), Art: artURL("album", c.ID, c.ArtPath)}
}

func recentArtistCard(a musicHomeArtistRow) musicCard {
	return musicCard{ID: a.ID, Title: a.Name, Art: artURL("artist", a.ID, a.ArtPath)}
}

func recentAlbumCard(a musicHomeAlbumRow) musicCard {
	return musicCard{ID: a.ID, Title: a.Title, Subtitle: dotted(a.ArtistName, yearText(a.Year)), Art: artURL("album", a.ID, a.ArtPath)}
}

func similarCard(s similarArtistCard) musicCard {
	c := musicCard{ID: s.LocalID, Title: s.Name, Subtitle: s.Comment, Art: s.ArtURL}
	if s.InCatalog {
		c.Subtitle = "In your library"
	}
	if c.Art == "" {
		c.Art = s.ImageURL
	}
	return c
}

// queueLimit is the optional &limit= on /music/queue: 0 (no limit) when absent
// or not a positive number.
func queueLimit(r *http.Request) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if err != nil || n < 0 {
		return 0
	}
	return n
}
