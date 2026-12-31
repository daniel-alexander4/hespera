package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"hespera/internal/match"
)

// enqueueMusicFetch enqueues a one-off background music-metadata fetch (similar
// artists, out-of-catalog artist bio), deduped by key so a cache-miss page view
// fires at most one job per entity while queued/running. Unlike enqueueMetaFetch
// (TMDB) this needs no API key — ListenBrainz/MusicBrainz/Wikipedia are keyless;
// the fanart.tv/TheAudioDB backfill is optional inside the matcher.
func (h *Handler) enqueueMusicFetch(ctx context.Context, dedupeKey, jobType string, run func(ctx context.Context, m *match.Matcher) error) {
	claim := h.claimMetaFetch(dedupeKey)
	if claim == nil {
		return
	}
	matcher := match.New(h.db, h.cfg.DataDir, h.effectiveFanartKey(ctx), h.effectiveAudioDBKey(ctx), h.effectiveLastfmKey(ctx))
	jobID, err := h.jobs.Enqueue(jobType, 0, "system", func(jctx context.Context, jobID, libID int64) error {
		defer h.releaseMetaFetch(dedupeKey, claim)
		return run(jctx, matcher)
	})
	claim.bind(jobID)
	if err != nil {
		h.releaseMetaFetch(dedupeKey, claim)
		slog.Warn("enqueue music fetch", "job", jobType, "key", dedupeKey, "err", err)
	}
}

// similarArtistCard is one "Similar Artists" card. In-catalog artists deep-link
// to their local page and show their own picture (ArtURL); the rest link to the
// out-of-catalog external page and show the picture found for it (ImageURL, a
// hotlink like that page's), once one has been found.
type similarArtistCard struct {
	Name      string
	Comment   string
	MBID      string
	LocalID   int64
	InCatalog bool
	ArtURL    string
	ImageURL  string
}

// fanartFull is where fanart.tv serves an artist picture at full size; the same
// path under /preview/ is the same picture 200px wide.
const fanartFull = "https://assets.fanart.tv/fanart/"

// ImageSrcset lets the browser take fanart.tv's 200px picture where the card is
// no wider than that and the full one (1000px, often 0.5 MB) where it is, as on
// a TV: a page of these cards was 6 MB. The template's sizes="auto" is what
// gives the browser the card's real width. Empty for any other source, whose URL is used
// as it is.
func (c similarArtistCard) ImageSrcset() string {
	name, ok := strings.CutPrefix(c.ImageURL, fanartFull)
	if !ok || name == "" || strings.ContainsAny(name, " ,") {
		return ""
	}
	return "https://assets.fanart.tv/preview/" + name + " 200w, " + c.ImageURL + " 1000w"
}

// similarImageBatch caps how many pictures one artist-page view asks for.
const similarImageBatch = 20

// localArtist is the library row a similar artist's MBID resolves to.
type localArtist struct {
	ID     int64
	HasArt bool
}

// loadArtistSimilarCards turns the cached similar_json into cards, resolving which
// similar artists are already in the local catalog (one IN query) and which
// pictures are known for the rest (one more). todo is the out-of-catalog cards
// whose picture has never been looked for (or was last looked for over 30 days
// ago without one), at most similarImageBatch of them.
func (h *Handler) loadArtistSimilarCards(ctx context.Context, similarJSON string) (cards, todo []similarArtistCard) {
	if similarJSON == "" {
		return nil, nil
	}
	var list []match.SimilarArtist
	if json.Unmarshal([]byte(similarJSON), &list) != nil || len(list) == 0 {
		return nil, nil
	}
	local := h.localArtistIDsByMBID(ctx, list)
	cards = make([]similarArtistCard, 0, len(list))
	var external []string
	for _, a := range list {
		c := similarArtistCard{Name: a.Name, Comment: a.Comment, MBID: a.MBID}
		if la, ok := local[a.MBID]; ok {
			c.LocalID, c.InCatalog = la.ID, true
			if la.HasArt {
				c.ArtURL = fmt.Sprintf("/art/artist/%d", la.ID)
			}
		} else if mbidPattern.MatchString(a.MBID) {
			external = append(external, a.MBID)
		}
		cards = append(cards, c)
	}
	known := h.externalArtistImages(ctx, external)
	for i := range cards {
		c := &cards[i]
		if c.InCatalog || !mbidPattern.MatchString(c.MBID) {
			continue
		}
		img, ok := known[c.MBID]
		c.ImageURL = img.url
		if (!ok || !img.checked) && len(todo) < similarImageBatch {
			todo = append(todo, *c)
		}
	}
	return cards, todo
}

// externalImage is what external_artists knows about one artist's picture.
type externalImage struct {
	url     string
	checked bool // a picture is known, or one was looked for in the last 30 days
}

// externalArtistImages reads the known pictures of out-of-catalog artists in
// one query. Either stamp counts as a look: the image job's image_checked_at,
// or the external page's full fetch (fetched_at).
func (h *Handler) externalArtistImages(ctx context.Context, mbids []string) map[string]externalImage {
	if len(mbids) == 0 {
		return nil
	}
	args := make([]any, len(mbids))
	for i, m := range mbids {
		args[i] = m
	}
	q := `SELECT mbid, image_url,
       image_url <> '' OR max(image_checked_at, fetched_at) > datetime('now', '-30 days')
FROM external_artists WHERE mbid IN (?` + strings.Repeat(",?", len(mbids)-1) + ")"
	rows, err := h.db.QueryContext(ctx, q, args...)
	if err != nil {
		slog.Warn("similar artist images", "err", err)
		return nil
	}
	defer rows.Close()
	out := make(map[string]externalImage, len(mbids))
	for rows.Next() {
		var mbid string
		var img externalImage
		if rows.Scan(&mbid, &img.url, &img.checked) == nil {
			out[mbid] = img
		}
	}
	return out
}

// fetchSimilarArtistImages is the similar_artist_images job body: look for a
// picture for each out-of-catalog similar artist and record what was found,
// empty included, so a picture-less artist isn't asked again for 30 days. It
// writes only the picture columns: fetched_at stays empty, so the artist's own
// page still does its full fetch (bio, releases) when opened. A MusicBrainz
// refusal stops the job and records nothing for the rest; the next view asks
// again. Any other source failing skips that artist unrecorded.
func (h *Handler) fetchSimilarArtistImages(ctx context.Context, resolve func(context.Context, string) (string, error), todo []similarArtistCard) error {
	for _, c := range todo {
		if err := ctx.Err(); err != nil {
			return err
		}
		u, err := resolve(ctx, c.MBID)
		if errors.Is(err, match.ErrMBUnavailable) {
			slog.Info("similar artist images: musicbrainz refused; the rest wait for the next view", "mbid", c.MBID)
			return nil
		}
		if err != nil {
			slog.Warn("similar artist image", "mbid", c.MBID, "err", err)
			continue
		}
		if _, err := h.db.ExecContext(ctx, `
INSERT INTO external_artists(mbid, name, comment, image_url, image_checked_at)
VALUES(?,?,?,?,datetime('now'))
ON CONFLICT(mbid) DO UPDATE SET
  name = CASE WHEN external_artists.name = '' THEN excluded.name ELSE external_artists.name END,
  comment = CASE WHEN external_artists.comment = '' THEN excluded.comment ELSE external_artists.comment END,
  image_url = CASE WHEN excluded.image_url <> '' THEN excluded.image_url ELSE external_artists.image_url END,
  image_checked_at = excluded.image_checked_at`,
			c.MBID, c.Name, c.Comment, u); err != nil {
			return err
		}
	}
	return nil
}

// artistImageResolver is the picture lookup the image job uses: the test seam
// when one is set, else the matcher's own.
func (h *Handler) artistImageResolver(m *match.Matcher) func(context.Context, string) (string, error) {
	if h.artistImage != nil {
		return func(ctx context.Context, mbid string) (string, error) { return h.artistImage(ctx, m, mbid) }
	}
	return m.ResolveArtistImageURL
}

// localArtistIDsByMBID maps each similar artist's MBID to a local music_artists
// row when one exists, in a single query. One MBID can sit on several rows (the
// same artist in two libraries); the row with a picture wins, then the lowest id.
func (h *Handler) localArtistIDsByMBID(ctx context.Context, list []match.SimilarArtist) map[string]localArtist {
	mbids := make([]any, 0, len(list))
	for _, a := range list {
		if a.MBID != "" {
			mbids = append(mbids, a.MBID)
		}
	}
	if len(mbids) == 0 {
		return nil
	}
	q := "SELECT musicbrainz_id, id, COALESCE(art_path,'') <> '' FROM music_artists WHERE musicbrainz_id IN (?" + strings.Repeat(",?", len(mbids)-1) + ") ORDER BY id"
	rows, err := h.db.QueryContext(ctx, q, mbids...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[string]localArtist, len(mbids))
	for rows.Next() {
		var mbid string
		var la localArtist
		if rows.Scan(&mbid, &la.ID, &la.HasArt) != nil {
			continue
		}
		if prev, ok := out[mbid]; !ok || (la.HasArt && !prev.HasArt) {
			out[mbid] = la
		}
	}
	return out
}

// fetchArtistSimilar is the artist_similar_fetch job body: cache one artist's
// similar list on its row. The work lives in match.StoreArtistSimilar — the
// single writer of those two columns, shared with the match pipeline's
// pre-warming phase, so the lazy and bulk paths can't drift in what they store.
// This lazy path remains the belt for an artist added between match runs.
func (h *Handler) fetchArtistSimilar(ctx context.Context, m *match.Matcher, artistID int64, mbid string) error {
	return m.StoreArtistSimilar(ctx, artistID, mbid)
}

// musicArtistExternal renders the dedicated page for an out-of-catalog artist (a
// "Similar Artist" the user doesn't own): bio + image + notable releases. The
// data is fetched lazily in the background on first view (like the actor page).
// If the MBID turns out to be in the local catalog, redirect to the local page.
func (h *Handler) musicArtistExternal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	mbid := strings.TrimSpace(r.URL.Query().Get("mbid"))
	if !mbidPattern.MatchString(mbid) {
		http.NotFound(w, r)
		return
	}

	// A similar artist that IS in the catalog belongs on its local page.
	var localID int64
	if h.db.QueryRowContext(r.Context(), "SELECT id FROM music_artists WHERE musicbrainz_id=? LIMIT 1", mbid).Scan(&localID) == nil {
		http.Redirect(w, r, fmt.Sprintf("/music/artist/%d", localID), http.StatusFound)
		return
	}

	var name, comment, bio, bioURL, imageURL, releasesJSON, fetchedAt string
	hasRow := h.db.QueryRowContext(r.Context(),
		"SELECT name, comment, bio, bio_source_url, image_url, releases_json, fetched_at FROM external_artists WHERE mbid=?", mbid,
	).Scan(&name, &comment, &bio, &bioURL, &imageURL, &releasesJSON, &fetchedAt) == nil

	if !hasRow || fetchedAt == "" {
		key := mbid
		h.enqueueMusicFetch(r.Context(), "ext-artist:"+key, "external_artist_fetch",
			func(ctx context.Context, m *match.Matcher) error { return h.fetchExternalArtist(ctx, m, key) })
	}

	var releases []match.ReleaseGroupBrief
	if releasesJSON != "" {
		_ = json.Unmarshal([]byte(releasesJSON), &releases)
	}

	h.render(w, "music_artist_external.html", map[string]any{
		"Breadcrumb":   []crumb{bcHome, bcMusic},
		"Title":        nonEmpty(name, "Artist"),
		"Name":         name,
		"Comment":      comment,
		"Bio":          bio,
		"BioSourceURL": bioURL,
		"ImageURL":     imageURL,
		"Releases":     releases,
		"MBID":         mbid,
	})
}

// fetchExternalArtist is the external_artist_fetch job body: resolve the artist's
// bio + image URL + release-groups and upsert the cache row.
func (h *Handler) fetchExternalArtist(ctx context.Context, m *match.Matcher, mbid string) error {
	meta, err := m.ResolveExternalArtist(ctx, mbid)
	if err != nil {
		return err
	}
	return h.storeExternalArtist(ctx, mbid, meta)
}

// storeExternalArtist upserts an out-of-catalog artist's page data. A fetch that
// found no picture keeps one the image job already found.
func (h *Handler) storeExternalArtist(ctx context.Context, mbid string, meta *match.ExternalArtistMeta) error {
	rel, err := json.Marshal(meta.Releases)
	if err != nil {
		rel = []byte("[]")
	}
	_, err = h.db.ExecContext(ctx, `
INSERT INTO external_artists(mbid, name, bio, bio_source_url, image_url, releases_json, fetched_at)
VALUES(?,?,?,?,?,?,datetime('now'))
ON CONFLICT(mbid) DO UPDATE SET
  name=excluded.name, bio=excluded.bio, bio_source_url=excluded.bio_source_url,
  image_url=CASE WHEN excluded.image_url <> '' THEN excluded.image_url ELSE external_artists.image_url END, releases_json=excluded.releases_json, fetched_at=excluded.fetched_at`,
		mbid, meta.Name, meta.Bio, meta.BioSourceURL, meta.ImageURL, string(rel))
	return err
}
