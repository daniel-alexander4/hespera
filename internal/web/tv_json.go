package web

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// The TV pages as JSON, for the Roku app (roku/): what the pages show, already in
// words. Rules as in music_json.go; the cards are the home page's (home_json.go).

type tvHomeJSON struct {
	// The library tabs, All first; none with fewer than two libraries.
	Libraries []musicLibraryJSON `json:"libraries"`
	Watching  []homeCard         `json:"watching"`
	Added     []homeCard         `json:"added"`
	Unmatched int                `json:"unmatched"`
	Shows     bool               `json:"shows"` // false: nothing matched yet
}

type tvPageJSON struct {
	Page       int        `json:"page"`
	TotalPages int        `json:"totalPages"`
	Cards      []homeCard `json:"cards"`
}

type tvSeasonCard struct {
	homeCard
	Have  int    `json:"have"`  // episodes here; 0 for a season that isn't
	Line2 string `json:"line2"` // "7 of 10 episodes", when Subtitle says what is watched
	Next  string `json:"next"`  // "Next: Ep 9 · Friday"
	Dim   bool   `json:"dim"`   // not here, or not aired
}

type tvExtraJSON struct {
	File     int64  `json:"file"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Minutes  int    `json:"minutes"`
	Progress int    `json:"progress"`
}

type tvSeriesJSON struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Year     string         `json:"year"`
	Pills    []homePill     `json:"pills"`
	Genres   []string       `json:"genres"`
	Overview string         `json:"overview"`
	Backdrop string         `json:"backdrop"`
	NextLine string         `json:"nextLine"`
	Checked  string         `json:"checked"`
	Note     string         `json:"note"`
	Library  bool           `json:"library"` // has files here, so it can be scanned
	CanFix   bool           `json:"canFix"`
	Seasons  []tvSeasonCard `json:"seasons"`
	Extras   []tvExtraJSON  `json:"extras"`
	Cast     []homeCard     `json:"cast"`
	Similar  []homeCard     `json:"similar"`
}

type tvEpisodeJSON struct {
	File     int64      `json:"file"` // 0: no file here
	Number   int        `json:"number"`
	Name     string     `json:"name"`
	Art      string     `json:"art"`
	Date     string     `json:"date"`
	Airs     string     `json:"airs"` // "Airs Friday", for one that hasn't
	Overview string     `json:"overview"`
	Pills    []homePill `json:"pills"`
	Progress int        `json:"progress"`
	Watched  bool       `json:"watched"`
	Corrupt  bool       `json:"corrupt"`
}

type tvSeasonJSON struct {
	Series   string          `json:"series"`
	Season   int             `json:"season"`
	Title    string          `json:"title"`
	Overview string          `json:"overview"`
	Premiere string          `json:"premiere"`
	Note     string          `json:"note"`
	Watched  int             `json:"watched"`
	Total    int             `json:"total"`
	Episodes []tvEpisodeJSON `json:"episodes"`
}

// captionsJSON is the subtitle look picked in Settings: keys of capScale, capBG
// and capRaise (captions.go).
type captionsJSON struct {
	Size       string `json:"size"`
	Background string `json:"background"`
	Position   string `json:"position"`
}

type tvPlayerJSON struct {
	File     int64        `json:"file"`
	Show     string       `json:"show"`
	Line     string       `json:"line"` // "S01 — E02 — The Name"
	Series   string       `json:"series"`
	Season   int          `json:"season"`
	Extra    bool         `json:"extra"`
	Prev     int64        `json:"prev"`
	Next     int64        `json:"next"`
	NextAirs string       `json:"nextAirs"`
	Cast     []homeCard   `json:"cast"`
	Captions captionsJSON `json:"captions"`
}

// tvStatusJSON is what a show's status labels mean, for the app's message box.
type tvStatusJSON struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

func (s statusInfo) text() string {
	var out []string
	for _, m := range s.Meanings {
		out = append(out, m.Pill.Label+": "+m.Meaning)
	}
	return strings.Join(append(out, s.Lines...), "\n")
}

// openSeason is a card's Open for a season: the season number leads, so a show's
// id (a TMDB number, or "local-7") is read whole.
func openSeason(series string, season int, file int64) string {
	open := fmt.Sprintf("season:%d:%s", season, series)
	if file > 0 {
		open += fmt.Sprintf(":%d", file)
	}
	return open
}

// tvLibrariesJSON is libraryTabs as JSON: All is id 0.
func (h *Handler) tvLibrariesJSON(ctx context.Context, chosen int64) []musicLibraryJSON {
	out := []musicLibraryJSON{}
	libs := h.ownLibrariesOf(ctx, "tv")
	if len(libs) < 2 {
		return out
	}
	out = append(out, musicLibraryJSON{Name: "All", Active: chosen == 0})
	for _, l := range libs {
		out = append(out, musicLibraryJSON{ID: l.ID, Name: l.Name, Active: l.ID == chosen})
	}
	return out
}

func watchingCard(s tvSeriesRow) homeCard {
	c := showCard(s)
	c.Open = openSeason(s.SeriesID, s.SeasonNumber, 0)
	return c
}

func episodeCount(n int) string {
	if n == 1 {
		return "1 episode"
	}
	return fmt.Sprintf("%d episodes", n)
}

func seriesCard(s tvSeriesRow) homeCard {
	c := showCard(s)
	c.Subtitle = dotted(s.Year, episodeCount(s.EpisodeCount))
	return c
}

// seasonCards says what tv_series.html's season cards say.
func seasonCards(series string, seasons []tvSeasonRow) []tvSeasonCard {
	out := make([]tvSeasonCard, 0, len(seasons))
	for _, s := range seasons {
		c := tvSeasonCard{
			homeCard: homeCard{Title: s.Name, Art: fmt.Sprintf("/art/tv/season/%s/%d", series, s.SeasonNumber),
				Open: openSeason(series, s.SeasonNumber, 0), Poster: true, Pills: homePills(s.Pills)},
			Next: s.NextLabel,
			Dim:  s.Upcoming || s.Airing || s.Missing,
		}
		if !s.Missing {
			c.Have = s.EpisodeCount
		}
		switch {
		case s.Upcoming:
			c.Subtitle = s.AirLabel
		case s.Airing, s.Missing:
			c.Subtitle = s.AiredOf
		case s.Completed():
			c.Subtitle, c.Line2 = "Watched", s.PartialOf
		case s.WatchedCount > 0:
			c.Subtitle, c.Line2 = fmt.Sprintf("%d/%d watched", s.WatchedCount, s.EpisodeCount), s.PartialOf
		case s.PartialOf != "":
			c.Subtitle = s.PartialOf
		default:
			c.Subtitle = episodeCount(s.EpisodeCount)
		}
		out = append(out, c)
	}
	return out
}

func extrasJSON(extras []extraRow) []tvExtraJSON {
	out := make([]tvExtraJSON, 0, len(extras))
	for _, e := range extras {
		j := tvExtraJSON{File: e.FileID, Title: e.Title, Category: e.Category, Minutes: e.DurationMin}
		if !e.Completed {
			j.Progress = e.ResumePct
		}
		out = append(out, j)
	}
	return out
}

func castCard(c castMemberRow) homeCard {
	card := homeCard{Title: c.Name, Subtitle: c.Character, Open: fmt.Sprintf("person:%d", c.PersonID), Poster: true}
	if c.HasArt {
		card.Art = fmt.Sprintf("/art/person/%d", c.PersonID)
	}
	return card
}

// similarShowCard opens a show that is here; one that isn't opens nothing.
func similarShowCard(f filmographyRow) homeCard {
	c := homeCard{Title: f.Title, Subtitle: f.Year, Art: f.PosterURL, Open: "elsewhere", Poster: true}
	if f.Owned {
		id := strconv.Itoa(f.ID)
		c.Open, c.Art = "show:"+id, "/art/tv/poster/"+id
	}
	return c
}

func episodesJSON(episodes []tvEpisodeRow) []tvEpisodeJSON {
	out := make([]tvEpisodeJSON, 0, len(episodes))
	for _, e := range episodes {
		j := tvEpisodeJSON{
			File: e.FileID, Number: e.EpisodeNumber, Name: e.Name, Date: e.AirDate, Airs: e.AirLabel,
			Overview: e.Overview, Pills: homePills(e.Pills), Progress: e.ProgressPct, Watched: e.Completed, Corrupt: e.Flagged,
		}
		if j.Name == "" {
			j.Name = fmt.Sprintf("Episode %d", e.EpisodeNumber)
		}
		if e.HasThumb {
			j.Art = fmt.Sprintf("/art/episode/%d", e.FileID)
		}
		out = append(out, j)
	}
	return out
}
