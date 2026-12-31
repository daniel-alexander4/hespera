# Third-Party Licenses

Hespera itself is licensed under the GNU Affero General Public License v3.0
(see [`LICENSE`](LICENSE)). It uses the third-party software listed below, each
distributed under its own license, retained here as required. Every license
named here (MIT, BSD-2/3-Clause, Apache-2.0, ISC, CC BY 3.0 US, the SQLite
public-domain blessing) is compatible with redistribution under AGPLv3.

The **verbatim license text** of every module below is committed under
[`third_party/licenses/`](third_party/licenses/) (one directory per module
path), embedded into the binaries (`embed.go`) and served at
`/about/licenses`, and shipped in the `.deb` under
`/usr/share/doc/hespera/licenses`. `TestThirdPartyLicenseTexts` fails the
build when a go.mod module has no text there; regeneration instructions are
in that directory's README.

> This file is checked against `go.mod` by a test
> (`TestThirdPartyLicensesCurrent`): every module in `go.mod`'s `require`
> blocks — **direct and indirect** (i.e. everything that compiles into the
> binary) — must be listed here or the build fails, so the attribution can't
> silently drift. The check verifies *presence* of each module path, not the
> verbatim license text.

## Go modules — direct dependencies

- **github.com/bogem/id3v2/v2** — MIT License.
- **github.com/dhowden/tag** — BSD-2-Clause License.
- **github.com/fsnotify/fsnotify** — BSD-3-Clause License.
- **github.com/gcottom/audiometa/v3** — MIT License (Copyright © 2024 Gage Cottom). The published module omits the `LICENSE` file; the license is in the upstream repository: <https://github.com/gcottom/audiometa/blob/main/LICENSE.md>.
- **github.com/nwaples/rardecode/v2** — BSD-2-Clause License (Copyright © 2015 Nicholas Waples). Reads CBR (RAR) comics.
- **modernc.org/sqlite** — BSD-3-Clause License. The pure-Go translation of the SQLite amalgamation it bundles is itself in the public domain (the SQLite blessing; see the module's `SQLITE-LICENSE`).

## Go modules — indirect dependencies (compiled into the binary)

These transitive modules link into the `hespera` binary (the `CGO_ENABLED=0`
compile closure of `./cmd/hespera`); they are not in the binary by way of a
direct import in this repo, but their code ships with it.

- **github.com/abema/go-mp4** — MIT License.
- **github.com/aler9/writerseeker** — MIT License.
- **github.com/dustin/go-humanize** — MIT License.
- **github.com/gcottom/flacmeta** — MIT License. (Its `LICENSE.md` also reproduces the Apache License 2.0 covering a third-party component it embeds.)
- **github.com/gcottom/mp3meta** — MIT License.
- **github.com/gcottom/mp4meta** — MIT License.
- **github.com/gcottom/oggmeta** — MIT License.
- **github.com/google/uuid** — BSD-3-Clause License.
- **github.com/mattn/go-isatty** — MIT License.
- **github.com/ncruces/go-strftime** — MIT License.
- **github.com/remyoudompheng/bigfft** — BSD-3-Clause License.
- **github.com/sunfish-shogi/bufseekio** — MIT License.
- **golang.org/x/sys** — BSD-3-Clause License.
- **golang.org/x/text** — BSD-3-Clause License.
- **modernc.org/libc** — BSD-3-Clause License.
- **modernc.org/mathutil** — BSD-3-Clause License.
- **modernc.org/memory** — BSD-3-Clause License.

The full license text of each module lives in its source tree (in the module
cache under `$GOPATH/pkg/mod/<module>@<version>/`, and in each project's
repository). Verbatim per-module license **texts** are not yet bundled into
this distribution — they matter for a public *binary* release and are tracked
as a residual; source/peer-to-peer distribution carries each module's terms via
the modules themselves.

## Vendored web assets

- **Hotwire Turbo** (`web/static/turbo.umd.js`) — MIT License. © 37signals / Basecamp.
- **hls.js** (`web/static/hls.light.min.js`) — Apache License 2.0. © the hls.js authors (video-dev). The minified bundle carries no in-file header banner; its attribution is retained here.
- **pdf.js** (`web/static/vendor/pdfjs/`, version in its `VERSION`) — Apache License 2.0. © Mozilla Foundation and the pdf.js contributors. Copied from Nib's vendored copy, which patches `pdf_viewer.mjs` and `pdf.worker.min.mjs` (each change marked "Nib (ADR-…)"); `NOTICE.md` there lists every file and its state. The two image decoders in `wasm/` (OpenJPEG and JBIG2) carry their own licences beside them.
- **Catppuccin** palette (color values in `web/static/app.css`) — MIT License. © Catppuccin.
- **Noto Sans** (`roku/fonts/`, in the Roku app only) — SIL Open Font License 1.1. © Google. Full text in `roku/fonts/OFL.txt`.
- **Lucide** icons (inlined SVGs in `web/templates/partials_icons.html`, and as pictures in `roku/images/`) — ISC License. © Lucide Contributors.

## Bundled data (non-module)

- **OpenStreetMap freeway exits** (`internal/webcams/exits.csv`) — Open Data
  Commons Open Database License 1.0. © OpenStreetMap contributors. Source:
  <https://www.openstreetmap.org/copyright>; licence:
  <https://opendatacommons.org/licenses/odbl/1-0/>. A derivative database,
  offered under the same licence; see
  [`third_party/openstreetmap/NOTICE`](third_party/openstreetmap/NOTICE).
- **U.S. Census Bureau place boundaries** (`internal/webcams/places.bin.gz`) —
  public domain. 2024 cartographic boundary files, 1:500,000, repacked.
- **EFF Long Wordlist** (`cmd/hesplay/wordlist.go`) — Creative Commons
  Attribution 3.0 United States (CC BY 3.0 US). © Electronic Frontier
  Foundation. Source:
  <https://www.eff.org/deeplinks/2016/07/new-wordlists-random-passphrases>;
  licence: <https://creativecommons.org/licenses/by/3.0/us/>. **Modified** —
  EFF's four hyphenated entries were removed (7,772 of 7,776 words); see
  [`third_party/eff-wordlist/NOTICE`](third_party/eff-wordlist/NOTICE)
  for the modification notice CC BY requires and for why that file carries the
  licence URI rather than a transcribed legal text. The EFF does not endorse
  this project.

  > Note the scope difference from every entry above: this is a **data asset
  > compiled into `hesplay`**, not a Go module, so neither
  > `TestThirdPartyLicensesCurrent` nor `TestThirdPartyLicenseTexts` covers it —
  > both iterate `go.mod`. It also lives at `third_party/eff-wordlist/` rather
  > than under `third_party/licenses/`, deliberately: `ThirdPartyLicensesFS()`
  > is rooted at the latter and `/about/licenses` prints everything it finds
  > beneath the heading "license texts for every module compiled into Hespera"
  > — which this is not, on either count. The notice ships in the hesplay
  > `.deb` (`build/nfpm-hesplay.yaml`) because that is the binary it is in.
