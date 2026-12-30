# Plan: USGS volcano cameras and state DOT traffic cameras

Two more sources for Free Resources → Webcams (`internal/webcams`, shipped v0.76.0 with the National
Park Service). Written 2026-12-09; the FAA, USGS, Caltrans, WSDOT and Oregon sources are built
(see Build order); the keyed 511 states are not. Facts are dated and marked **(checked)** where this
session fetched them itself, **(probed)** where a research pass hit the endpoint and the result was not
re-checked, **(unverified)** otherwise.

## What every source must give

The NPS build fixes the shape, and both new sources fit it without a new mechanism:

- **A list fetched from a fixed host, kept on disk, refreshed weekly** (`webcamFile`), one file per
  source (`webcams-<source>.json`).
- **A still the browser loads from the camera's own host**, reloaded on a timer by `webcam.js`,
  never fetched by the server. Every address goes through `webcams.ImageURL`.
- **No live video in the app.** A camera that is only a stream is listed with a still and a link
  off the TV, as NPS's are. (Caltrans also offers HLS for 2,307 cameras; playing it would be the
  first live stream through `media_player.js` and is out of scope here.)

## The change to the package

`webcams.Cam` gains `Source` (`nps`, `usgs`, `caltrans`, …) and an optional `Image` (a live still
known from the list itself, which USGS and Caltrans give, so their camera page needs no page read)
and `Refresh` seconds. The handler keeps one `webcamState` per source; `/webcams` gains a **source
row** (`?src=nps|volcanoes|traffic`, the Movies/Course source-row pattern), state and word filters
stay. Ids are namespaced by source in URLs (`usgs:akunIsland-N`) and validated per source.

## USGS volcano cameras

- **List: the USGS mirror of the Ashcam API**, `https://avo-volcview.wr.usgs.gov/ashcam-api/webcamApi/webcams`,
  no key, JSON. 466 cameras, 270 with images **(checked)**. Fresh ones: Alaska ~167, Hawaii ~29
  (Kīlauea 15), Cascades ~23 **(probed)**. Yellowstone and California have no fresh cameras on
  either list **(probed)**.
- **Fields**: `webcamCode`, `webcamName`, `vName` (the volcano), `latitude`/`longitude`,
  `hasImages`, `lastImageTimestamp`, `currentImageUrl` **(checked)**. No refresh field, no active
  flag: Hespera lists a camera only with `hasImages` and a `lastImageTimestamp` inside the last 7
  days, and refreshes at 60 s.
- **Picture**: `…/ashcam-api/images/webcams/<code>/current.jpg`, one stable address refreshed in place
  **(checked for the URL shape; refresh-in-place probed)**.
- **Credit**: the mirror's `organization` is empty for every camera **(checked)**, while AVO's own
  list (`avo.alaska.edu/ashcam-api/webcamApi/webcams`, 400 cameras) names FAA for 242, AVO 65, HVO 2,
  YVO 2 **(checked)**. Many Alaska cameras are FAA weather cameras, not USGS's. So: take the list
  from the mirror, take `organization` from AVO's list by `webcamCode` (one more request a week),
  credit "U.S. Geological Survey" only where neither names someone else, and **keep FAA cameras out
  of the volcano source**: they become their own source, below. Drop `isPublic = N` (5 on AVO's list).
- **Terms**: the API page says "freely available but designed to support USGS applications. No
  guarantee of continuing support" **(probed)**. USGS's copyright page timed out twice; the
  public-domain status of USGS images is **unverified** and has to be read before this ships.
- **State filter** becomes a **volcano/region** filter for this source (Alaska, Hawaii, Cascades).

## Alaska weather cameras (the FAA's) — built, v0.77.0

Dan, 2026-12-10: a separate source, not mixed into the volcanoes, **built treating the FAA's
pictures as public domain** while the FAA is asked in writing. Steps 1 (sources) and 5 of the build
order are done; rules now live in `internal/webcams/CLAUDE.md`.

- **What they are**: the FAA's WeatherCams at Alaska airports and passes, for pilots. AVO's list names
  FAA for 242 cameras; 123 had a picture in the last 7 days and 119 in the last day, and 35 are tied
  to a volcano **(measured 2026-12-10)**. Names are places and directions ("Anchor Point - N").
- **List and picture**: AVO's list (`avo.alaska.edu/ashcam-api/webcamApi/webcams`, already fetched
  for the volcano credit) filtered to `organization = FAA`; the picture is AVO's copy at
  `avo.alaska.edu/ashcam-api/images/<code>/current.jpg` **(checked: `anchorPoint-N` answered 200,
  `image/jpeg`)**. Same freshness rule and `isPublic = N` drop as the volcanoes; one host, pinned.
- **Filter**: by place (the name before " - "), so a site's four directions sit together.
- **Credit**: "FAA WeatherCams", with a link to `weathercams.faa.gov`.
- **Terms — the blocker**: none found. `weathercams.faa.gov` is a script-only page with no text;
  faa.gov's Web Policies, Disclaimer and Linking pages say nothing about reusing images (read
  2026-12-10; the Linking page says only that the FAA "cannot authorize the use of copyrighted
  materials contained in linked websites"). Work by FAA staff would be public domain under 17 U.S.C.
  § 105, but whether these cameras are FAA-run or contractor-run is **unverified**. Before this
  ships: a written answer from the FAA WeatherCams office, or the program's own statement found.

## State DOT traffic cameras

There is no national list. Each state is its own client, and the first build takes the states that
need no key and publish a stable list.

1. **Caltrans (California) first.** `https://cwwp2.dot.ca.gov/data/d<N>/cctv/cctvStatusD<NN>.json`,
   N = 1–12, no key. District 4 alone: 779 cameras, 776 in service, each with
   `imageData.static.currentImageURL` (a stable `.jpg`) and `currentImageUpdateFrequency` in minutes
   **(checked)**. All twelve: 3,624 cameras **(probed)**. Twelve requests a week. The refresh uses
   the camera's own frequency.
2. **WSDOT (Washington) second.** The keyless KML/RSS feeds (`…/HighwayCameras/kml.aspx`) list 1,635
   cameras with image URLs on `images.wsdot.wa.gov` **(probed)**. The REST JSON needs an access code
   given for an email address — Dan's to request, not the app's.
3. **AZ511, FL511 and 511GA** share one platform and one list shape. Their documented API needs a
   per-state developer key from a registered account, throttled to 10 calls a minute **(probed)**.
   The keyless list endpoints the sites' own maps use are undocumented and are **not** to be used.
   A free key per state is Dan's to request; until then these three are out.
4. **Oregon** needs a key from ODOT's portal; its static terms say only "All Rights Reserved"
   **(probed)**. Out until the terms are read.
5. **New York, Minnesota, Texas, Virginia**: no documented public list found **(probed)**. Out.

Thousands of cameras change the list page: Traffic lists by **state, then route** (Caltrans gives
`route`, `county`, `nearbyPlace`), never one flat grid of 3,600. *Since v0.90.0: by state, then town,
then route, placed from each camera's position (`internal/webcams/CLAUDE.md`). A new state also
needs its boundaries and exits: add it to `internal/webcams/gen/gen.py`.*

**Terms**: none of the DOT pages read forbids display in a third-party app, but few were readable
**(unverified)**. Each state's terms are read before its client ships, and each picture carries
its agency's credit.

## Decisions

Dan, 2026-12-10:

1. **FAA's weather cameras are not volcano cameras.** The volcano source shows only cameras AVO's
   list credits to USGS observatories (or that neither list credits to anyone else); the FAA's
   become their own "Alaska weather cameras" source, once their terms are settled.
2. **Dan requests the per-state 511 keys (AZ, FL, GA) and a WSDOT access code.** Each key is entered
   by the user, like the Park Service key; whether one key may ship inside releases is read from
   each state's terms before its client is built, never assumed (api.data.gov's manual forbids it
   for the Park Service key).
3. Open: whether Caltrans's HLS streams should play in the app later (a separate, larger change).

### The sign-ups (checked 2026-12-10)

AZ511, FL511 and 511GA run the same 511 platform (identical `/my511/register` forms and
`/api/v2/get/cameras`), so one client covers all three once keys exist.

| Source | How the key is had | Limit |
|---|---|---|
| Arizona | Account at `az511.com/my511/register` (name, email, password, a required Terms box), then request the key at `az511.com/developers/doc` once logged in | "Ten calls every 60 seconds" |
| Georgia | Same, at `511ga.org/my511/register` then `511ga.org/developers/doc` | Same |
| Florida | **No self-serve key**: `fl511.com/developers/doc` is 404, though the API answers "Invalid Key". A key would have to be asked of FDOT directly | Not published |
| Washington | Email only at `wsdot.wa.gov/traffic/api/`; the Access Code is mailed | None stated; the camera feed is labelled "low volume", revocable |

**Terms:** the Terms box on the three 511 sites points at a `/terms` page whose content is empty
(checked: `<div id="Home_Terms">` with nothing in it). WSDOT's site policy asks for permission
before reusing its content. So none of the four says whether a key may ship inside a release:
each key stays user-entered unless the agency agrees in writing.

## Build order

1. ~~`Cam.Source`, `Image`, `Refresh`; per-source state; the source row.~~ Done in v0.77.0 with the FAA source.
2. ~~USGS volcano cameras.~~ Done 2026-12-10: the mirror's list only (its `faaInd` marks the FAA's
   cameras, so AVO's list isn't needed for the credit); USGS's copyrights page read the same day —
   "USGS-authored or produced data and information are considered to be in the U.S. Public Domain".
   93 cameras. A camera with no volcano (nine village cameras, owner unnamed) is left out.
3. ~~Caltrans.~~ Done 2026-12-10, terms not read (Dan: proceed). 3,449 in service.
4. ~~WSDOT through KML.~~ Done 2026-12-10 (Dan: proceed despite the site policy); only pictures on
   `images.wsdot.wa.gov` (1,627 of ~1,640). The keyed states still wait for keys.
6. ~~Oregon.~~ Done 2026-12-10. Dan: "assume Oregon's list is a public service". The list is the
   one TripCheck's own map loads (`tripcheck.com/Scripts/map/data/cctvinventory.js`, no key, 1,174
   cameras incl. 410 city/county partner cameras); the documented API on `api.odot.state.or.us`
   needs a subscription key.

Each state is its own tab (`?src=ca|or|wa`), grouped by road, not one "Traffic" tab: a state's
list fails or refreshes on its own, and the group picker stays a road list a person can scroll.
5. ~~Alaska weather cameras (FAA).~~ Done in v0.77.0, treated as public domain (Dan); the FAA was asked.

Each step: fixtures from a dated real response in `internal/webcams/testdata`, a fake fetcher in
the handler tests, a live check on a throwaway instance in Chrome (pictures load and refresh), the
`ImageURL` guard run over every address in the real list before it ships.
