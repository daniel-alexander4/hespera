package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// What a status pill means, opened by clicking it (v0.84.1, Dan: "Clicking the
// pill should popup a window with more information"). Every pill carries the
// URL of its popup in data-pill-info (pillInfoURL); web/static/status_info.js
// fetches GET /tv/status and shows the fragment in the shell's #pill-modal.
// The facts are worked out on the click, from the same helpers the pages use
// (decorateSeasonRows, factsFromCaches, seriesNextLine), never stored, and
// never on a page's own render.

// pillInfoURL is a pill's popup: the show's, or with season > 0 one season's.
func pillInfoURL(seriesID string, season int) string {
	if seriesID == "" {
		return ""
	}
	u := "/tv/status?series=" + url.QueryEscape(seriesID)
	if season > 0 {
		u += "&season=" + strconv.Itoa(season)
	}
	return u
}

// maxSeasons is how many seasons the show's popup names: the newest, since a
// 50-season show missing most of them would otherwise fill the TV.
const maxSeasons = 6

// pillView is a pill group that knows its popup: the show page header's.
type pillView struct {
	Pills    []pill
	PillInfo string
}

// What each word means, said once. A show's Missing is not a season's: a show
// is Missing when some aired episode isn't here, a season when none is.
var showPillMeaning = map[string]string{
	"returning": "TMDB says the show is still being made.",
	"ended":     "TMDB says the show has ended.",
	"canceled":  "TMDB says the show was canceled.",
	"upcoming":  "TMDB says the show hasn't premiered yet.",
	"new":       "Episodes that aired in the last 30 days aren't here.",
	"missing":   "Some episodes that have aired aren't here.",
	"complete":  "Every episode that has aired is here.",
}

var seasonPillMeaning = map[string]string{
	"new":      "It finished in the last 30 days, and some of it isn't here.",
	"airing":   "It has started, and more episodes are coming.",
	"upcoming": "It hasn't started yet. TMDB has a date.",
	"tba":      "TMDB lists it, but no date has been announced.",
	"missing":  "None of the episodes that have aired are here.",
	"partial":  "Some of the episodes that have aired aren't here.",
}

type pillMeaning struct {
	Pill    pill
	Meaning string
}

type statusSeason struct {
	Name  string
	Href  string
	Pills []pill
	Note  string
}

// statusInfo is the popup: a title, its pills with what they mean, the facts
// (lines), the seasons that need something (show scope) and TMDB's freshness.
type statusInfo struct {
	Title    string
	Pills    []pill
	Meanings []pillMeaning
	Lines    []string
	Seasons  []statusSeason
	// SeasonMeanings: what the seasons' pills mean — kept apart, since a
	// show's Missing or New is not a season's.
	SeasonMeanings []pillMeaning
	// MoreSeasons: seasons that need something beyond the newest maxSeasons.
	MoreSeasons int
	Checked     string
}

func meanings(ps []pill, words map[string]string, seen map[string]bool) []pillMeaning {
	var out []pillMeaning
	for _, p := range ps {
		if seen[p.Kind] || words[p.Kind] == "" {
			continue
		}
		seen[p.Kind] = true
		out = append(out, pillMeaning{p, words[p.Kind]})
	}
	return out
}

// seasonNote is the line a season card shows under its name.
func seasonNote(r tvSeasonRow) string {
	var parts []string
	for _, s := range []string{r.AirLabel, r.AiredOf, r.PartialOf, r.NextLabel} {
		if s != "" && s != "Airing now" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}

// episodeList names episodes as "E03, E05" — at most 12, then "and N more".
func episodeList(nums []int) string {
	const show = 12
	var b strings.Builder
	for i, n := range nums {
		if i == show {
			fmt.Fprintf(&b, " and %d more", len(nums)-show)
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "E%02d", n)
	}
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// tvStatus serves the popup fragment for /tv/status?series=<id>[&season=<n>].
func (h *Handler) tvStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	seriesID := r.URL.Query().Get("series")
	season, _ := strconv.Atoi(r.URL.Query().Get("season"))
	if !validSeriesID(seriesID) || season < 0 {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	show, ok := h.loadShowBlob(ctx, seriesID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	today := h.today()
	caches := h.loadSeasonCaches(ctx, seriesID)
	owned := h.ownedEpisodeSets(ctx, []string{seriesID})[seriesID]

	// Every numbered season TMDB lists, decorated exactly as the show page does.
	var rows []tvSeasonRow
	for _, s := range show.Seasons {
		if s.SeasonNumber <= 0 || (season > 0 && s.SeasonNumber != season) {
			continue
		}
		name := s.Name
		if name == "" {
			name = fmt.Sprintf("Season %d", s.SeasonNumber)
		}
		rows = append(rows, tvSeasonRow{SeasonNumber: s.SeasonNumber, Name: name, Missing: len(owned[s.SeasonNumber]) == 0})
	}
	decorateSeasonRows(rows, show, caches, owned, today)

	info := statusInfo{}
	seen := map[string]bool{}
	if season > 0 {
		if len(rows) == 0 {
			http.NotFound(w, r)
			return
		}
		row := rows[0]
		info.Title = show.Name + " — " + row.Name
		info.Pills = row.Pills
		info.Meanings = meanings(row.Pills, seasonPillMeaning, seen)
		if note := seasonNote(row); note != "" {
			info.Lines = append(info.Lines, note)
		}
		eps := numbered(caches[season])
		var notHere []int
		aired, have := 0, 0
		for _, e := range eps {
			if airStateOf(e.AirDate, today) != airAired {
				continue
			}
			aired++
			if owned[season][e.EpisodeNumber] {
				have++
			} else {
				notHere = append(notHere, e.EpisodeNumber)
			}
		}
		switch {
		case len(eps) == 0:
			info.Lines = append(info.Lines, "TMDB hasn't listed this season's episodes yet.")
		case aired == 0:
			info.Lines = append(info.Lines, "None of its "+plural(len(eps), "episode has", "episodes have")+" aired yet.")
		default:
			info.Lines = append(info.Lines, fmt.Sprintf("You have %d of the %s.", have, plural(aired, "episode that has aired", "episodes that have aired")))
			if len(notHere) > 0 {
				info.Lines = append(info.Lines, "Not here: "+episodeList(notHere)+".")
			}
		}
		if e, ok := earliestUpcoming(caches[season], today); ok {
			d, _ := parseAirDate(e.AirDate, today)
			line := fmt.Sprintf("Next: E%02d", e.EpisodeNumber)
			if e.Name != "" {
				line += " “" + e.Name + "”"
			}
			info.Lines = append(info.Lines, line+", "+airsWhen(d, today)+".")
		}
	} else {
		info.Title = show.Name
		info.Pills = pills(showStatusPill(show.Status), showHavePill(factsFromCaches(show, caches, owned, today), today))
		info.Meanings = meanings(info.Pills, showPillMeaning, map[string]bool{})
		aired, notHere, unlisted := 0, 0, 0
		for _, f := range factsFromCaches(show, caches, owned, today) {
			if f.number <= 0 {
				continue
			}
			if !f.listed {
				if airStateOf(f.date, today) == airAired {
					unlisted++
				}
				continue
			}
			aired += f.aired
			notHere += f.missingNew + f.missingOld
		}
		if aired > 0 {
			info.Lines = append(info.Lines, fmt.Sprintf("You have %d of the %s.", aired-notHere, plural(aired, "episode that has aired", "episodes that have aired")))
		}
		if unlisted > 0 {
			info.Lines = append(info.Lines, plural(unlisted, "season has", "seasons have")+" no saved episode list, so the count leaves "+map[bool]string{true: "it", false: "them"}[unlisted == 1]+" out.")
		}
		if next := seriesNextLine(show, caches, today); next != "" {
			info.Lines = append(info.Lines, next+".")
		}
		for _, row := range rows {
			if len(row.Pills) == 0 {
				continue
			}
			info.Seasons = append(info.Seasons, statusSeason{
				Name:  row.Name,
				Href:  fmt.Sprintf("/tv/season/?series=%s&season=%d", url.QueryEscape(seriesID), row.SeasonNumber),
				Pills: row.Pills,
				Note:  seasonNote(row),
			})
			info.SeasonMeanings = append(info.SeasonMeanings, meanings(row.Pills, seasonPillMeaning, seen)...)
		}
	}
	if n := len(info.Seasons); n > maxSeasons {
		info.MoreSeasons = n - maxSeasons
		info.Seasons = info.Seasons[n-maxSeasons:]
	}
	info.Checked = h.checkedLine(ctx, seriesID, today)
	if acceptsJSON(r) {
		writeJSON(w, http.StatusOK, tvStatusJSON{Title: info.Title, Text: info.text()})
		return
	}
	h.renderFragment(w, "tv_series.html", "tv-status", info)
}

// filmPillInfoURL is the popup of a Recently Released film's New pill.
func filmPillInfoURL(tmdbID int) string { return "/movie/status?id=" + strconv.Itoa(tmdbID) }

// filmStatus serves that popup: a film that isn't here, from the releases row
// its card was made of.
func (h *Handler) filmStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	var title, date, group string
	if err := h.db.QueryRowContext(r.Context(), `
SELECT title, release_date, group_name FROM releases WHERE kind = 'movie' AND item_id = ? LIMIT 1`, id).Scan(&title, &date, &group); err != nil {
		http.NotFound(w, r)
		return
	}
	info := statusInfo{Title: title, Pills: pills(pillNew), Meanings: []pillMeaning{{pillNew,
		fmt.Sprintf("It came out in the last %d days and isn't in your library.", releaseWindowMovies)}}}
	today := h.today()
	if d, ok := parseAirDate(date, today); ok {
		info.Lines = append(info.Lines, "Released "+releasedWhen(d, today)+".")
	}
	if group != "" {
		info.Lines = append(info.Lines, "You have another film from "+group+".")
	}
	h.renderFragment(w, "home.html", "tv-status", info)
}
