package comics

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Folder is where Comics files land inside a Books library.
const Folder = "Comics"

// SeriesFolder is Pepper&Carrot's folder under Folder.
const SeriesFolder = "Pepper&Carrot"

// maxEpisodes bounds a parse (39 episodes in Dec 2026).
const maxEpisodes = 2000

// maxEpisodePages bounds one episode (the longest has a dozen pages).
const maxEpisodePages = 100

// Episode is one Pepper&Carrot episode, in English.
type Episode struct {
	Name   string // "ep01_Potion-of-Flight" — the folder on the site
	Number int
	Title  string // "Potion of Flight"
	Pages  int    // story pages; the header image P00 comes on top
}

// epName is the site's folder name: the only shape PageURL will build a URL
// from, so a hostile list cannot steer a request anywhere else on the host.
var epName = regexp.MustCompile(`^ep([0-9]{2,3})_([A-Za-z0-9-]{1,120})$`)

// ParseEpisodes reads episodes.json and keeps the episodes translated into
// English, in order. A malformed entry is skipped, never fatal; a list with
// no usable episode is an error (the site answered something else).
func ParseEpisodes(data []byte) ([]Episode, error) {
	var raw []struct {
		Name      string   `json:"name"`
		Pages     int      `json:"total_pages"`
		Languages []string `json:"translated_languages"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("Pepper&Carrot's episode list isn't readable")
	}
	seen := map[int]bool{}
	var out []Episode
	for _, r := range raw {
		m := epName.FindStringSubmatch(r.Name)
		if m == nil || r.Pages < 1 || r.Pages > maxEpisodePages || !hasLang(r.Languages, "en") {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if n <= 0 || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, Episode{Name: r.Name, Number: n, Title: strings.ReplaceAll(m[2], "-", " "), Pages: r.Pages})
		if len(out) > maxEpisodes {
			return nil, fmt.Errorf("Pepper&Carrot lists more than %d episodes", maxEpisodes)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Pepper&Carrot's episode list has no episodes in English")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

func hasLang(langs []string, want string) bool {
	for _, l := range langs {
		if l == want {
			return true
		}
	}
	return false
}

// pageURL is page i of the episode (0 = the title header) at the site's
// low-res size, ~1,000 px wide — enough for a TV.
func (e Episode) pageURL(base string, i int) string {
	return fmt.Sprintf("%s/0_sources/%s/low-res/en_Pepper-and-Carrot_by-David-Revoy_E%02dP%02d.jpg", base, e.Name, e.Number, i)
}

// CoverURL is the episode's first story page, hotlinked by the browser.
func (e Episode) CoverURL() string { return e.pageURL("https://"+PepperCarrotHost, 1) }

// PageURL is the episode's page on the site.
func (e Episode) PageURL() string {
	return fmt.Sprintf("https://%s/en/webcomic/%s.html", PepperCarrotHost, e.Name)
}

// FileName is the episode's CBZ name inside SeriesFolder (made safe by the
// caller).
func (e Episode) FileName() string {
	return fmt.Sprintf("Episode %02d - %s", e.Number, e.Title)
}

// EpisodeList streams episodes.json into w.
func (c *Client) EpisodeList(ctx context.Context, w io.Writer) error {
	resp, err := c.get(ctx, pepperCarrotBase+"/0_sources/episodes.json", "Pepper&Carrot")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxEpisodeListBytes)
}

// EpisodeCBZ downloads an episode's pages and writes them to w as a CBZ, with
// a ComicInfo.xml carrying the credit and licence the episode is published
// under (CC BY 4.0 asks that both travel with the work).
func (c *Client) EpisodeCBZ(ctx context.Context, e Episode, w io.Writer) error {
	if !epName.MatchString(e.Name) || e.Pages < 1 || e.Pages > maxEpisodePages {
		return errors.New("not a valid Pepper&Carrot episode")
	}
	zw := zip.NewWriter(w)
	for i := 0; i <= e.Pages; i++ {
		var buf bytes.Buffer
		resp, err := c.get(ctx, e.pageURL(pepperCarrotBase, i), "Pepper&Carrot")
		if err != nil {
			return fmt.Errorf("page %d: %w", i, err)
		}
		err = copyCapped(&buf, resp.Body, MaxPageBytes)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("page %d: %w", i, err)
		}
		if !bytes.HasPrefix(buf.Bytes(), []byte{0xFF, 0xD8, 0xFF}) {
			return fmt.Errorf("page %d wasn't a JPEG", i)
		}
		// Stored, not deflated: a JPEG doesn't compress.
		f, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%03d.jpg", i), Method: zip.Store})
		if err != nil {
			return err
		}
		if _, err := f.Write(buf.Bytes()); err != nil {
			return err
		}
	}
	info, err := zw.Create("ComicInfo.xml")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(info, comicInfo(e)); err != nil {
		return err
	}
	return zw.Close()
}

func comicInfo(e Episode) string {
	esc := html.EscapeString
	return `<?xml version="1.0" encoding="utf-8"?>
<ComicInfo>
  <Title>` + esc(e.Title) + `</Title>
  <Series>Pepper&amp;Carrot</Series>
  <Number>` + strconv.Itoa(e.Number) + `</Number>
  <Writer>David Revoy</Writer>
  <Penciller>David Revoy</Penciller>
  <LanguageISO>en</LanguageISO>
  <Web>` + esc(e.PageURL()) + `</Web>
  <Notes>Pepper&amp;Carrot by David Revoy, licensed CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/). https://www.peppercarrot.com</Notes>
</ComicInfo>
`
}
