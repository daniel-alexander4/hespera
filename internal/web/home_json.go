package web

import "fmt"

// The home page as JSON, for the Roku app (roku/): the same rows, titles and
// card lines as home.html, already in words. Rules as in music_json.go.

type homeCard struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Art      string `json:"art"`
	// Open is what the card leads to: "artist:12", "album:5", "show:849",
	// "season:2:849" (the season, then the show, then the episode file to land on
	// when there is one), or only the section it belongs to (movies, books, audiobooks).
	Open     string     `json:"open"`
	Poster   bool       `json:"poster"` // a tall 2:3 picture, not a square one
	Progress int        `json:"progress"`
	Pills    []homePill `json:"pills"`
}

type homePill struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

type homeRow struct {
	Title string     `json:"title"`
	Cards []homeCard `json:"cards"`
}

type homeJSON struct {
	Library int64     `json:"library"` // the music library the page plays from; 0 for none
	Era     eraJSON   `json:"era"`
	Rows    []homeRow `json:"rows"`
}

// add leaves an empty row out, as the page does.
func (h *homeJSON) add(title string, cards []homeCard) {
	if len(cards) > 0 {
		h.Rows = append(h.Rows, homeRow{Title: title, Cards: cards})
	}
}

func homeCards[T any](rows []T, card func(T) homeCard) []homeCard {
	out := make([]homeCard, 0, len(rows))
	for _, row := range rows {
		c := card(row)
		if c.Pills == nil {
			c.Pills = []homePill{}
		}
		out = append(out, c)
	}
	return out
}

func homePills(pills []pill) []homePill {
	out := make([]homePill, 0, len(pills))
	for _, p := range pills {
		out = append(out, homePill(p))
	}
	return out
}

func musicHomeCard(kind string, c musicCard) homeCard {
	return homeCard{Title: c.Title, Subtitle: c.Subtitle, Art: c.Art, Open: fmt.Sprintf("%s:%d", kind, c.ID)}
}

func continueCard(c continueItem) homeCard {
	if c.Kind == "movie" {
		return homeCard{Title: c.Title, Subtitle: dotted(c.Year, "Resume"), Art: fmt.Sprintf("/art/movie/poster/%d", c.TMDBID), Open: "movies", Poster: true}
	}
	card := homeCard{Title: c.Title, Subtitle: c.Year, Open: openSeason(c.SeriesID, c.SeasonNumber, c.NextFileID), Poster: true}
	if c.HasPoster {
		card.Art = "/art/tv/poster/" + c.SeriesID
	}
	switch {
	case c.NextFileID > 0:
		verb := "Play next"
		if c.InProgress {
			verb, card.Progress = "Resume", c.ProgressPct
		}
		card.Subtitle = dotted(verb, fmt.Sprintf("S%dE%d", c.SeasonNumber, c.NextEpisode))
	case c.NextAirs != "":
		card.Subtitle, card.Open = c.NextAirs, "show:"+c.SeriesID
	}
	return card
}

func releasedCard(r releaseItem) homeCard {
	open := openSeason(r.SeriesID, r.Season, 0)
	if r.Kind == "movie" {
		open = "movies"
	}
	return homeCard{Title: r.Title, Subtitle: r.Label, Art: r.PosterURL, Open: open, Poster: true, Pills: homePills(r.Pills)}
}

func showCard(s tvSeriesRow) homeCard {
	c := homeCard{Title: s.Name, Subtitle: s.Year, Open: "show:" + s.SeriesID, Poster: true, Pills: homePills(s.Pills)}
	if s.PosterPath != "" {
		c.Art = "/art/tv/poster/" + s.SeriesID
	}
	return c
}

func movieCard(m movieRow) homeCard {
	return homeCard{Title: m.Title, Subtitle: m.Year, Art: fmt.Sprintf("/art/movie/poster/%d", m.TMDBID), Open: "movies", Poster: true}
}

func homeBookCard(b bookCard) homeCard {
	c := homeCard{Title: b.Title, Subtitle: b.Author, Open: "books", Poster: true}
	if b.Episodes > 0 {
		c.Subtitle = fmt.Sprintf("%d episodes", b.Episodes)
	}
	if b.HasThumb {
		c.Art = fmt.Sprintf("/art/book/%d", b.ID)
	}
	return c
}

func homeAudiobookCard(a audiobookCard) homeCard {
	c := homeCard{Title: a.Title, Subtitle: a.Author, Open: "audiobooks"}
	if a.HasThumb {
		c.Art = fmt.Sprintf("/art/audiobook/%d", a.ID)
	}
	return c
}
