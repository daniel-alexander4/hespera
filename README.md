# Hespera

A local app for your **Music, TV, Movies, Photos, Books, Audiobooks and
Podcasts**, with automatic metadata matching. Written in Go: a single static binary that opens a chromeless app
window on your machine (loopback-only — a single-machine app, not a network
server). SQLite storage, server-rendered HTML, no external services required to
run. A headless server mode is also available if you want to reach it from
other devices.

Licensed under the [GNU AGPL v3](LICENSE); third-party attributions in
[`THIRD_PARTY_LICENSES.md`](THIRD_PARTY_LICENSES.md).

<p align="center">
  <img src="https://hespera.alexander4.io/img/screenshot-home.png" alt="Hespera's home screen" width="49%">
  <img src="https://hespera.alexander4.io/img/screenshot-player.png" alt="Now playing, with synced lyrics" width="49%">
  <img src="https://hespera.alexander4.io/img/screenshot-books.png" alt="The Books library" width="49%">
  <img src="https://hespera.alexander4.io/img/screenshot-reader.png" alt="An EPUB open in the reader, laid out as pages" width="49%">
  <img src="https://hespera.alexander4.io/img/screenshot-textbooks.png" alt="Open textbooks from OpenStax in the Textbooks tab" width="49%">
  <img src="https://hespera.alexander4.io/img/screenshot-comics.png" alt="Free comics in the Comics tab" width="49%">
</p>

More at [hespera.alexander4.io](https://hespera.alexander4.io).

## Features

- **Music** — MusicBrainz matching with Cover Art Archive covers, artist bios
  and images, synced karaoke-style lyrics (LRCLIB), persistent playlists and
  one-click instant mixes, shuffle by era or popularity, duplicate detection,
  a per-track tag editor that writes back to your files, and a ten-band
  equalizer with presets.
- **Tidy file names** — music, episodes and films renamed to the layout Plex
  and Jellyfin expect once matched, by hand or as new files arrive, with
  history kept and every run undoable.
- **TV & Movies** — TMDB matching (posters, backdrops, cast, collections,
  related titles), direct play when your browser can handle the file and
  **seekable on-demand HLS transcoding** when it can't, embedded +
  on-demand OpenSubtitles subtitles, **skip-intro detected by audio
  fingerprinting**, scrub-preview thumbnails, per-episode screen-capture
  thumbnails, Up Next auto-advance, watched/resume tracking, the cast in the
  player (press down past the controls: the video pauses while you look), status pills
  on shows, seasons and episodes (Returning, Ended or Canceled; New, Airing,
  Upcoming or TBA; Missing, Partial or Complete) that say what they mean
  when clicked, a show's
  coming episodes and seasons marked with the day they air (Continue
  watching and the end of an episode say when the next one does), a Recently
  released row on Home with new episodes of your shows and new films in the
  series of films you have, and Delete
  buttons for a film, a show or one episode that remove the files. **Free
  movies** adds the Blender Foundation's open movies and old feature films
  marked public domain on the Internet Archive in one press each, **Free
  shows** adds whole courses from MIT OpenCourseWare, Open Yale Courses,
  Harvard's CS50 and Stanford Engineering Everywhere, Prelinger Archives
  films and the 1940s Soundies music films, and
  video TMDB doesn't know (a lecture series, your own films) can be kept as a
  **local show**.
- **Photos** — a capture-date timeline built from EXIF (with a folders view
  and year filters), and a slideshow you can set up; home-video clips play
  through the same engine as TV, and **Delete** in the viewer removes a picture
  or clip's file.
- **Books** — EPUB, CBZ and CBR comics, and PDF in an in-app reader with covers,
  embedded metadata, page turns (arrows, a remote, or the wheel), per-book resume, a cover you can change, and a Delete button that removes the book's file (metadata comes from the files
  themselves). PDFs can be searched and marked up with highlights, drawings and
  typed notes, which are saved into the PDF itself. With Nib 2.65 or later
  installed, **Make EPUB** turns a PDF into an EPUB that reflows to the screen. **Free books** browses Project Gutenberg's 78,000 public-domain
  titles by category, author, subject or title and copies the ones you pick
  into your media folder's `Free Resources` folder with one press each. **Textbooks** adds OpenStax's
  open college textbooks the same way and searches the Open Textbook Library.
  **Sheet music** searches the
  Mutopia Project, IMSLP and CPDL at once; Mutopia scores are added the same
  way, and the other two open on their own sites. **Comics** searches
  Pepper&Carrot (added in one press), the Digital Comic Museum, Comic Book
  Plus and the Internet Archive. What you download from a site in your
  browser is added by itself. Each of these has its own page under Free
  Resources, and none of them shows up in Books.
- **Audiobooks** — chaptered m4b (and plain audio) with embedded covers,
  chapter skipping, variable speed, and resume to the second, played through
  the same transport as TV and movies, with a Delete button on the player that
  removes the file. LibriVox's free public-domain
  recordings can be searched page by page and added in one press, and so can
  the lectures of 42 Open Yale Courses.
- **Podcasts** — search Apple's directory or paste any RSS feed, then stream
  episodes with variable speed and resume to the second. The only part of
  Hespera that is not about files you own — nothing is downloaded and no audio
  is stored. **Old-time radio** follows the Internet Archive's radio series
  (Dragnet, Escape, The Lone Ranger and about 200 more) the same way, every
  episode in broadcast order, and **Concerts** follows live recordings from the
  Live Music Archive, every track in the order it was played.
- **Music in every room (`hesplay`)** — a separate small client that turns any
  box with speakers (a headless Raspberry Pi, say) into a player for your
  library: playlists, albums, artists, instant mixes and the popular/all
  shuffles, with the same volume leveling, driven from the shell or from a
  **phone remote** (an installable web app behind a three-word passphrase).
  The same box is an **ambient-noise machine**: seven noise colours, layered
  ocean surf, eight nature scenes fitted to real field recordings, and
  entrainment-pulse presets, with a sleep timer and a nightly schedule. See
  [Remote speakers](#remote-speakers-playing-music-on-another-box-hesplay).
- **On a Roku TV** — an app you install from this repository that looks like
  Hespera does on a TV and plays your music and TV shows, with lyrics, the
  equalizer, dialogue boost, subtitles and your saved places. See
  [On a Roku TV](#on-a-roku-tv).
- **Library care** — a filesystem watcher auto-scans new media, corruption
  detection with lossless container auto-repair, loudness leveling, and jobs
  interrupted by a shutdown resume automatically on the next launch.
- **Couch-friendly** — the whole UI drives with arrow keys or a TV remote,
  scales itself to the physical display size, and honors hardware media keys.
  The menu slides in from the left of almost every page, when the mouse reaches
  that edge or the remote's Left has nowhere further to go.
  Back (Escape, or the remote's Back button) from a book, film, show, picture
  or anything playing goes up to the page it is listed on: a textbook goes back
  to Textbooks, a classic film to Classic films, and nothing from Free
  Resources lands among your own media. On a TV the breadcrumb trail is hidden
  and Back goes up one level from every page.
- **Local-first** — one binary, SQLite, your files stay yours: no accounts,
  no telemetry, and external services are used only to *fetch* metadata.

## Install

Download the build for your platform from the
[releases page](https://github.com/daniel-alexander4/hespera/releases/latest).
Hespera is one self-contained binary — the web UI is embedded, so there is
nothing to deploy alongside it. Release builds come with TMDB, fanart.tv and
OpenSubtitles keys bundled, so TV and movie matching work with no setup.

You will also need:

- **ffmpeg 7 or newer** for TV, movie and video playback (music and metadata
  work without it). Older ffmpeg mostly works, but iPhone HEIC photos need 7.
  Settings → About → System shows which version Hespera found.
- **A Chromium-family browser** (Chrome, Chromium, Edge or Brave) for the app
  window. On Linux one of these must be installed; Hespera won't use Firefox
  for the app window.

### Debian / Ubuntu (recommended)

Download `hespera_<version>_amd64.deb` (or `_arm64.deb` for a Raspberry Pi or
other ARM box) and install it:

```sh
sudo apt install ./hespera_<version>_amd64.deb
```

This puts `hespera` and `hescli` in `/usr/bin`, adds an app-menu entry, and
pulls in ffmpeg. Nothing runs in the background unless you ask for it (a
headless server unit ships disabled — see
[Serving your household](#serving-your-household)). Launch **Hespera** from
your app menu, or run `hespera`.

> **Check your ffmpeg version.** Debian 13 ships ffmpeg 7; Ubuntu 24.04 ships
> 6.1 and 22.04 ships 4.4. On those, everything except iPhone HEIC photos
> works. For HEIC, install ffmpeg 7 from a PPA or a static build.

The `hesplay` music-player client is a separate package
(`hesplay_<version>_<arch>.deb`) — you only need it on a box with speakers you
want to play music on. See
[Remote speakers](#remote-speakers-playing-music-on-another-box-hesplay).

### macOS

Download `hespera-<version>-darwin-arm64` (Apple Silicon) or `-darwin-amd64`
(Intel), then:

```sh
brew install ffmpeg
chmod +x hespera-<version>-darwin-arm64
xattr -d com.apple.quarantine hespera-<version>-darwin-arm64
./hespera-<version>-darwin-arm64
```

The binary isn't signed by Apple, so without the `xattr` step macOS refuses to
open it as coming from an unidentified developer.

### Windows

Download `hespera-<version>-windows-amd64.exe` (or `-arm64.exe`), install
ffmpeg with `winget install ffmpeg` (or `choco install ffmpeg`), and run the
`.exe`. The binary isn't signed, so SmartScreen may warn on first launch —
choose **More info → Run anyway**.

### Other Linux

Download `hespera-<version>-linux-amd64` (or `-arm64`), install ffmpeg with
your package manager, `chmod +x` it and run it.

## Build from source

Requires Go 1.25+. Binaries you build yourself carry **no bundled provider
keys**, so TV and movie matching stays off until you add your own TMDB key in
Settings → Integrations (or `HESPERA_TMDB_API_KEY`) — see
[Configuration](#configuration). On Debian/Ubuntu, `./build.sh && ./install.sh`
builds the `.deb`s and installs them on this machine; `./install.sh remote
[host]` deploys the server `.deb` to another machine over ssh, and
`./install.sh client [host]` deploys just the hesplay `.deb`.

```sh
make build        # local ./bin/hespera + ./bin/hescli + ./bin/hesplay (quick dev build)
make dist         # cross-compile all platforms + .deb packages into dist/
make install      # build, package, and install on this Debian/Ubuntu machine
make test         # go test ./...
make release      # build + publish dist/ as GitHub release v<VERSION> (needs gh + nfpm)
```

`build.sh` produces one cgo-free static `hespera` binary and one `hesplay`
client binary per OS/arch in `dist/`, plus `.deb` packages for Linux
amd64/arm64 — `hespera_<ver>_<arch>.deb` (server + hescli) and the standalone
`hesplay_<ver>_<arch>.deb` (needs
[`nfpm`](https://github.com/goreleaser/nfpm): `go install
github.com/goreleaser/nfpm/v2/cmd/nfpm@latest`).

## Run

```sh
hespera
```

That's it — Hespera opens an app window automatically, bound to a random
loopback port (so it never collides with anything else). The window is a
Chromium-family app-mode window (Chrome, Chromium, Edge, or Brave — on Linux
one of these must be installed; Hespera deliberately won't hand the app
window to a non-Chromium default browser). On first run, the
window walks you through pointing it at your media folder and adding a library;
you can also set the media folder under **Libraries** or with
`HESPERA_MEDIA_ROOT`. You can add several libraries of one kind, each with its
own name and folder inside the media folder; with two or more, the media page
shows one tab per library (Music, TV, Movies, Books, Audiobooks and Home Media,
the last five with an **All** tab first). It stores its database, caches, and downloaded artwork in
a per-user data directory (`~/.config/hespera` on Linux, the equivalent on
macOS/Windows).

`HESPERA_NO_BROWSER=1` runs **server mode** instead: no window, binds
`HESPERA_LISTEN` (default `127.0.0.1:8080` — loopback only). To reach it from
other devices, opt in explicitly with `HESPERA_LISTEN=:8080`.

**Focus-follows-mouse desktops.** If your window manager focuses whatever the
pointer hovers (Cinnamon's `focus-mode='mouse'`, and the sloppy-focus variants),
a newly opened window on *another* monitor never gets the keyboard — the WM
hands focus to whatever sits under the pointer. Install `xdotool` and Hespera
will move the pointer onto its own window at launch so the window manager gives
it focus (it does nothing when the pointer is already over the window, and
nothing at all on click-to-focus desktops). `HESPERA_NO_FOCUS_STEAL=1` turns it
off.

### Serving your household

To let other devices in the house use Hespera (phones, laptops, a TV
browser), run server mode on the machine that holds the media. The `.deb`
ships a systemd unit for exactly this — it is inert until you enable it:

```sh
echo 'HESPERA_LISTEN=:8080' | sudo tee /etc/default/hespera   # serve the LAN, not just loopback
sudo systemctl enable --now hespera@$USER                     # start now, and at every boot
sudo ufw allow from 192.168.1.0/24 to any port 8080 proto tcp # your LAN subnet
```

The instance name is the account Hespera runs as (`hespera@dan`), so it uses
that user's library, database, and artwork — no root, no linger, and no
`XDG_RUNTIME_DIR` incantation when you come back over SSH. `/etc/default/hespera`
takes any of the environment variables below (`HESPERA_MEDIA_ROOT`,
`HESPERA_DATA_DIR`, …); `sudo systemctl restart hespera@$USER` applies changes,
and `journalctl -u hespera@$USER -f` is the log. Upgrading the package replaces
the unit file, so run `sudo systemctl daemon-reload` before restarting. Not
installing from the `.deb`? Copy `build/hespera@.service` to
`/etc/systemd/system/` yourself — it's the same file.

Devices then browse `http://<hostname>:8080`. Each browser picks its own
layout (Desktop, Large or TV), text size and color under **Settings → This screen**,
and remembers it. A kiosk browser that forgets its settings when it restarts
can carry them in its start address instead, as in `?scale=tv&size=120&accent=mint`.
White marks what is selected, and the color marks what is on.
The Large and TV layouts are drawn for a 1080p screen and keep the same
proportions on any other, so a 4K or 720p set shows the same page at its own
resolution.
The text of an EPUB follows the layout and size too.
On the server's own screen,
**just launch Hespera from the app menu as usual** — when a running instance
is detected (the service), the launcher *attaches*: it opens the same
chromeless app window onto it instead of starting a second copy, and exits.
Stop the service and the icon goes back to launching a standalone app.

Notes for shared use: Hespera has one household-wide state — watched marks,
resume positions, and playlists are shared by everyone (there are no user
profiles); the security posture below applies (trusted network only); and
there is no shutdown control in the UI, so a phone can't stop the family
server (quitting is closing the app window, or stopping the service).

### Remote speakers: playing music on another box (`hesplay`)

`hesplay` turns any box with speakers — a headless Raspberry Pi in another
room — into a music player for a LAN Hespera. It installs **on its own,
without the full Hespera**: grab the `hesplay_<version>_<arch>.deb` (or the
raw `hesplay-<version>-<os>-<arch>` binary) from the
[releases page](https://github.com/daniel-alexander4/hespera/releases), or
`go build ./cmd/hesplay`. From a repo checkout, `./install.sh client [host]`
pushes the built .deb to a box over ssh and installs it there. It fetches the
same queue the web player uses (so playlists, ordering, and per-track volume
leveling all apply) and plays it through **mpv** (recommended:
`apt install mpv`) or **ffplay** (part of ffmpeg) — the .deb pulls mpv in
when neither is present.

```sh
hesplay server http://plex.local:8080   # save the default server once
                                        # (--server or $HESPERA_SERVER override per call;
                                        #  hesplay server shows it, hesplay server clear forgets it)

hesplay playlists                   # list playlists
hesplay playlist road trip          # play one (names need no quoting)
hesplay album abbey road            # play an album, in track order
hesplay song bohemian rhapsody      # play a single song
hesplay artist queen                # an artist's whole catalog, shuffled
hesplay mix queen                   # a radio mix: that artist + similar artists
hesplay popular                     # the catalog's most popular songs, shuffled
hesplay all                         # the whole catalog, shuffled
hesplay --shuffle album abbey road  # force a shuffle
hesplay --ordered playlist workout  # play a playlist in its curated order
```

An album plays in track order and a song is one track; artist, mix, and playlist
queues shuffle by default (`--ordered` plays them as listed).

**Tab completion.** The .deb wires up bash automatically; otherwise add
`source <(hesplay completion bash)` to your shell rc (`zsh` works too). Verbs
and flags complete offline, and `album`, `artist`, `song`, `mix` and `playlist`
complete **live names from the server** — so `hesplay artist Black<Tab>` lists
the matching artists and fills one in:

```sh
$ hesplay artist Black<Tab>
Black Sabbath   Blackfield   The Black Keys
```

Names complete once two characters are typed (the server's search minimum);
playlists need none, so `hesplay playlist <Tab>` lists them all. Completion
takes one short-timeout request, so a server that's off or unreachable simply
offers nothing rather than hanging the shell. Multi-word names complete a word
at a time and need no quoting.

**Transport keys.** While a queue is playing, single keys move it:

| key | does |
|-----|------|
| `n` | next track (also `.` / `>`) |
| `p` | previous track, or restart the current one once you're more than 10 seconds in — the same idiom as the web players' `\|<` button (also `,` / `<`) |
| `q` | stop and quit |

Ctrl+C still stops as before. Keys need a terminal, so a queue started from a
systemd unit, a cron job, or with redirected input just plays through — there,
stdin is left to the player engine and mpv's own keybindings apply. Linux only
(the terminal handling is per-platform); elsewhere hesplay behaves as it did.

**Phone remote.** `hesplay --listen :8090` serves a small installable web app
from the player itself — open `http://<that-box>:8090` on your phone and Add to
Home Screen. It gives you playlist buttons (play or shuffle), the two quick-play
queues, an A-Z browse through your artists (play or shuffle an artist, open it
for its albums, open an album to pick a song), and once something is playing, a
dozen rows of the queue — the playing song sits among them as a card with its
artwork, a progress bar, and its own previous / pause / next / stop, and any
other row is a tap away from playing.

Pause needs mpv (it goes through the same JSON IPC socket the stall guard uses);
on an ffplay box the control hides itself rather than offering something that
can only fail.

Browsing is done by the player, not the server: Hespera's artist and album pages
are HTML, so hesplay reads the catalog once and indexes it itself. That keeps the
feature working against whatever Hespera version you already run, and the phone
only ever receives the slice it asked for. Artists file under their name with a
leading "The" ignored, so The Rolling Stones sits under R.

```sh
hesplay --listen :8090                     # serve the remote and wait
hesplay --listen :8090 playlist road trip  # …and start playing right away
```

**Leaving it running.** The .deb ships a systemd **template** unit, disabled — so
installing hesplay opens no port until you ask:

```sh
sudo systemctl enable --now hesplay@$USER   # serve the remote on :8090, now and at boot
hesplay passphrase                          # the three words this box asks for
```

⚠️ Run `hesplay passphrase` **as the instance account** — the file lives in that
account's config directory, and under `sudo` you would read a different one.
Under the unit the words are never printed to the log on purpose (the journal is
persistent and readable by the `adm` group), so this command is how you learn
them.

The instance name is the account to run as, and that account needs access to the
sound card (usually: membership of the `audio` group). Override the port in
`/etc/default/hesplay` (`HESPLAY_LISTEN=:9000`); the upstream Hespera comes from
the default that account saved with `hesplay server <url>`.

Enabling it is also what gives the box a **noise schedule** — the reconciler
lives inside the `--listen` process, so a box with no long-running hesplay has
presets but no windows.

One remote per port: a second copy started on a port that is already taken
exits at once with status 3, before it contacts the server or the speakers, and
the unit leaves it failed rather than retrying. `systemctl --failed` shows it.

**A box running Hespera gets hesplay too.** The hespera package *recommends* it,
which apt installs by default, because hesplay is what plays or generates audio
on that machine's own speakers — and it is what Hespera's home-screen **Noise**
card points at. It is only a recommendation: Hespera is a media server and works
fully without it, and installing it starts nothing.

The music comes out of **that box's** speakers, not the phone's — the phone only
sends the buttons, so locking it, switching apps, or walking out of range stops
nothing. The app's one setting is which Hespera to stream from, and saving it
there is the same as running `hesplay server <url>` on the box.

This is why the remote is an HTTP surface rather than an ssh session to the box:
hesplay traps only SIGINT and SIGTERM, so the SIGHUP that follows a dropped ssh
session would kill playback mid-song — and detaching it to survive that removes
the terminal, which switches the transport keys off entirely. Over a shell,
surviving disconnection and having controls are mutually exclusive.

`--listen` is off unless you pass it, and it is gated by a **three-word
passphrase**. Each box generates its own on first use and stores it at
`~/.config/hespera/hesplay-passphrase` (mode 0600). To learn it, run
`hesplay passphrase` as the account the remote runs as. Starting the remote by
hand in a terminal also prints it; started as a **service** it deliberately does
not, because that would put the words in the journal.

Changing it (`hesplay passphrase set`, or `rotate` for three fresh random words)
signs every phone out and takes effect within a second — no restart.
`hesplay passphrase logout` signs everyone out while keeping the same words. Type the three words
once per phone; the session is remembered, survives restarts, and changing the
words signs every phone out.

Two honest limits. The remote speaks **plain HTTP**, so the passphrase and the
session cookie cross the wire readable by anything on the wire — this keeps a
houseguest or a stray device off your speakers, not a network adversary. And
Hespera itself is unauthenticated, so a LAN-exposed server is still open even
when the remote is not. Bind both on a network you would already trust with the
speakers, and put a reverse proxy with real auth in front for anything more.

A shuffled catalog sweep — `artist`, `popular`, `all`, and any mix — plays **one
recording per song**: if a track also exists as a live take, a greatest-hits
copy or a remaster, only one of them joins the queue, picked at random, so a
shuffle can't serve you the same song twice in a handful of tracks. Deliberate
orderings keep everything: an album, a playlist, and `--ordered` are untouched.

`popular` takes each artist's ten most played songs worldwide. It also takes every
song by an artist you have four or fewer of, and every song from an album you have
four or fewer of: if you kept only a few, you like them. Mixes choose the same way.

Names resolve against the server's search — the closest match plays and is
printed. Finished tracks are reported back, so Recently Played and listen
counts include what played upstairs. Ctrl+C stops. The security posture below
applies: `hesplay` talks to the same unauthenticated LAN port as any browser.

**A wedged player can't freeze the queue.** `hesplay` runs one engine process
per track and waits for it, so an engine that neither plays nor exits would
otherwise stall playback indefinitely with no error and no skip — which mpv
does if it hangs probing an audio output the box doesn't actually run. So mpv
is started with a JSON IPC socket and polled: if its playback position stops
advancing (or never starts) for 20 seconds, the process is killed — SIGKILL,
since a wedged mpv ignores SIGTERM — and the track is skipped with a warning.
A skipped track is never reported as played, so listen counts stay honest.
ffplay has no IPC and plays unguarded.

**Ambient noise.** `hesplay noise` generates ambient noise on that box's
speakers — a sleep aid for a bedroom Pi, and a replacement for the SoX one-liner
people usually wrap in a systemd unit. Seven colours ship: **brown, pink, white,
tpdf, blue, violet, velvet**. It needs the **`sox`** package, and the last three
additionally need **`ffmpeg`** (see below); `hesplay noise` names whichever is
missing rather than failing obscurely.

```sh
hesplay noise                     # the default preset, until Ctrl+C
hesplay noise pink                # a named preset
hesplay noise --for 45 brown      # a sleep timer, in minutes
hesplay noise list                # the presets and their tuning
hesplay noise --print             # the exact SoX command, without playing it
```

The sound is not flat hiss: the noise is band-passed and then modulated very
slowly, so it swells and fades like surf rather than sitting at one level. Each
preset carries its own colour, band centre and width, swell rate and depth,
reverb, gain and fade-in. A preset's internal buffer length is derived from the
swell rate rather than configured, so the loop is always a whole number of
swells and never jumps mid-swell.

**A second, slower swell — real surf.** A single seamless swell is metronomic;
a preset can layer a much slower, deeper one under it — a small wave receding as
a larger wave comes in. The **ocean brown** preset chains both swells on the one
brown stream (the envelopes multiply, so the slow one is the tide the fast waves
ride). The slow swell's depth is deliberately capped short of silence: the big
wave recedes most of the way but never completely away. The editor's "2nd swell"
fields tune rate, depth, layer colour and layer gain; the buffer derivation
extends to a whole number of *both* periods, so the loop still never jumps
mid-swell. The layer colour must be one SoX synthesizes itself (brown, pink,
white, tpdf) — the ffmpeg-generated colours arrive by pipe and cannot be a
mid-chain layer.

**Layers — waves that keep their own rhythm.** A preset can also carry extra
*layers*, each a wave of its own: its own colour, band, swell, level and phase
offset, rendered by its own SoX process, with one final `play -m` summing them
onto the device at unity. That process boundary is what buys the independence —
anything mixed mid-chain shares every effect after the mix, so a mid-chain layer
can have neither its own band-pass nor an envelope the body's swell doesn't
modulate. The mixer reads its inputs sample-synchronously, which keeps the waves
in exact sample lockstep. Any colour works in a layer, including the
ffmpeg-generated ones (a layer with its own process can have its own generator),
and layers are capped at four so a config cannot ask for a process fleet.

**ocean pink** is the shipped example: three waves of different sizes — a large
brown one every 50 seconds, a medium brown every 25, and the small pink bed every
12.5, at swell depths 45/40/37 shrinking with the wave. **ocean brown brown
brown** starts as the same three waves with the small one brown as well, then
diverges as it was tuned by ear: the bands step about a third of an octave apart
so tone tracks size (large 1420 Hz, medium 1786, small 2250), the small wave
swells to depth 85 so it leaves and returns between breaks rather than sitting
under everything, and the rates deliberately stop following the tone ladder — the
bright wave drawn out to 16 s, the dark one tightened to 40 s — so tone no longer
predicts rhythm. Every one of those moves was level-compensated by measurement, so
the two presets mix to within a decibel of each other and switching between them
is a fair comparison. `hesplay noise --print "ocean pink"` shows the whole
paste-able pipeline. The earlier *floor* — a
barely-audible velvet bed banded bright at 4.5 kHz, 30 dB under the sea — is just
a layer with a bright band and a big negative gain; a config written before
layers existed is migrated on read, so a saved floor keeps playing exactly as it
did.

**Events — rain, not a sea.** Every other layer is continuous, so the engine could
only ever make something that *breathes*: a sea, a wind, a bed. Rain drops, crackle
and drips are discrete events at irregular times, and neither SoX nor ffmpeg can
schedule one — so hesplay generates them itself, as Poisson-timed noise bursts with
an exponential decay, piped into the same per-stage shaping every other layer uses.
An event layer takes a rate and a decay, and the level contract has two regimes
divided by `rate x decay`: above 1, each event is scaled by the expected overlap so
**rate is a texture knob, not a volume one** (denser rain is not louder rain); below
1 — where most sparse layers live, a cave drip is 0.036 — a per-event ceiling takes
over instead, so level rises with density and the peak stays put. That ceiling is
what makes the sparse end safe, and it is the reason for the suite's two
calibration rules: **the bed carries the level, the events carry the transients**
(nine fire crackles a second measure 45 dB down while peaking 20 dB *above* the bed
— aiming their average instead asks for an +11 dB lift and clips), and **an event
layer is never given a positive gain** (a capped, randomly-peaking source clips
occasionally rather than reproducibly — one thunder stage measured peak −32.6 dBFS
and the next clipped, 14 dB apart, which is what proved a measured peak useless as
a calibration target). The generator runs as a hidden `noise-events` verb, which is
what keeps `hesplay noise --print` paste-able: the printed pipeline is the one that
plays.

**The nature card, fitted to real recordings.** Eight places — **rain**,
**downpour**, **distant storm**, **stream**, **waterfall**, **wind**,
**campfire**, **cave** — and every number in them is fitted to field recordings
of the weather they are named after rather than turned by ear. The references are
34 openly-licensed recordings (Wikimedia Commons and archive.org, including radio
aporee's field-recording map), two to seven per place, and the target is the
per-band *median* across them, so one microphone's rolloff or one roof's
resonance is outvoted and what gets copied is what the place has in common. Every
candidate was rendered through the preset's own `hesplay noise --print` pipeline
and measured — about 5,500 renders — so the chain's own quirks are inside the
loop. Mean third-octave error against the recordings fell from **8.2 dB to
2.5 dB**; the worst preset, the cave, went from 24.6 to 2.2 once the recordings
showed that a cave's continuous tone is broad and bright rather than a low hum.
No audio is redistributed: the recordings were analysed locally and the presets
remain synthesis.

The fit changes a few things you can hear. Rain's drops now sit *under* its
sheet rather than over it, and there are far fewer of them, because real rain's
drops are dense enough to *be* the sheet. The waterfall moved from brown noise to
pink, since brown falls about 6 dB an octave and no filter can flatten that into
the plateau three real falls agree on. Levels are matched on the P95 of
short-time RMS, which is the honest yardstick for sound this transient — the
card sits at −29 to −34 dBFS on that measure, so switching presets is still not a
volume change.

**A pulse, for a state rather than a place.** A preset can also carry an
*entrainment pulse* — an amplitude modulation of the whole mix, fast enough to be
a rhythm the brain can follow rather than a wave you hear arrive. The entrainment
presets are **named for the state they aim at, with the rate in parentheses** —
`drowsy (6 Hz)`, `relaxed alert (10 Hz)`, `deep sleep (2 Hz)`, `sharp focus
(40 Hz)`, `body asleep, mind awake (4+10 Hz)`, `deep hypnagogia (3.5+10 Hz)` and
`sleep onset (10→4 Hz)` — because the rate is what the engine does and the state is
what you are choosing between at midnight. Names resolve by prefix and ignore the
parenthetical, so `hesplay noise deep sleep` needs no quoting. **drowsy**
ships a 6 Hz pulse, mid-theta, the hypnagogic band, at depth 10 &mdash; it shipped at 20 for
one evening and was heard as "a train chugging along", which is what a periodic
modulation of noise becomes once it crosses into conscious perception; halved, it
sits near the threshold, followable rather than countable; its sea is deliberately duller
than the coast presets (a lower ladder, since high frequencies are the alerting
part of a noise; a small wave that no longer vanishes and returns; a 12 s fade for
someone already lying down). The pulse is applied *after* the loop — past `repeat`
on a single stage, past every input at the mixer — which is what frees its rate
from the loop-seam arithmetic and lets it ride every wave at once while each keeps
its own swell. Measured in the delivered audio, 6 Hz carries 4.7 % modulation
against no more than 1.2 % at any neighbouring rate, and 0.4 % with the pulse off.
Applying the pulse to a recording of the same sea and subtracting isolates it
exactly: 0.91 dB peak to peak, against the 0.92 dB depth 10 predicts.

Two honest caveats. The modulation is sinusoidal, not an on/off *isochronic*
pulse: isochronic entrains more strongly but is a beep, and a startling stimulus
is the opposite of what a body-asleep state needs. And **binaural beats are not
what this is** — those need one carrier per ear and therefore headphones; over
room speakers each ear hears both channels and the effect is ordinary acoustic
beating, not the binaural phenomenon. Entrainment of EEG by amplitude modulation
is real but modest, and no out-of-body outcome is established science; this is a
tool for a practice, tuned honestly.

**The swells are deliberately out of step.** With every envelope starting at
its peak, the tide crest always lands on a wave crest and every layer breathes in
unison with the sea. Each preset can offset its rhythms: the "2nd swell offset"
shifts the fast waves against the tide, and a layer's "Swell offset" shifts that
wave against the body (ocean brown ships half a wave period of the former; ocean
pink's two brown waves each ship a quarter of their own period, so no two crests
land together). SoX's tremolo has no phase argument, so the offset is a `trim`
placed between envelopes — it discards the stream's head, shifting everything
upstream of it relative to everything downstream, and the synth runs
offset-seconds long so the loop is still cut from a whole-period remainder and
never seams.

**Where the colours come from.** SoX synthesizes brown, pink, white and tpdf
itself. Blue, violet and velvet do not exist in SoX at any version, so those are
generated by ffmpeg's `anoisesrc` and **piped into the same SoX effect chain** —
`hesplay noise --print blue` shows the pipeline. This is not a contradiction of
using SoX in the first place: that choice turned on the 0.08 Hz swell, which
ffmpeg's `tremolo` filter cannot go below 0.1 Hz to reach, and in the hybrid the
tremolo still runs in SoX. ffmpeg only supplies raw noise, for colours SoX
cannot make at all.

**The presets are level-matched, by measurement.** Run through the same
band-pass the colours land up to 20 dB apart — violet is 20.6 dB quieter than
brown — so shipping them all at unity would make switching to violet sound like
the noise had stopped. Each preset carries a gain bringing it to brown's
measured level, with brown itself at unity so it stays exactly the original
command. Note that equal RMS is not equal *loudness*: the ear is most sensitive
around 2–4 kHz, so blue and violet still read as somewhat louder than brown
despite matching on paper. Trim by ear with the gain knob.

One consequence worth knowing if you hand-edit a config: SoX's band-pass carries
about 11 dB of power gain and saturates when fed full-scale noise, so a level set
*before* the band is not the same level set *after* it — measured 15 dB apart on
the same brown wave. A layer therefore applies its gain last, exactly where the
body does, so a number means the same thing everywhere; the one exception is an
ffmpeg-fed layer, which pre-attenuates because its near-full-scale input makes the
band clip, and which measurement shows costs nothing in level.

**A schedule, reconciled rather than triggered.** Windows live in the same
config and are checked every 30 seconds — "should noise be playing right now?" —
instead of being armed as timers. That is the whole reason to prefer this over
systemd timers: a box rebooted at 23:00, inside a 20:00–10:00 window, starts
making noise again on the next check rather than staying silent until the
following evening. Windows may name days, and a window whose end is earlier than
its start runs overnight; days name the day it *starts* on.

Noise and music take turns rather than mixing — the box has one sound card, and
on a board with no audio server the second thing to open it simply fails. So
starting music stops the noise, and when the music ends the noise comes back on
its own if the window is still open. Starting noise likewise stops the music.
Pressing **stop** during a scheduled window is treated as "not tonight" and
suppresses the rest of that window, so the schedule does not immediately undo
you; the next window starts normally.

Everything is edited from the phone remote's **Noise** screen: preset tuning,
the weekly schedule, and one tap per preset to start it now. While noise plays,
the remote shows it in the same bottom now-playing bar a song gets — on every
screen, home included — with **pause/resume** and **stop**. SoX has no control
socket, so pause is the kernel's: the player process is frozen with SIGSTOP and
thawed with SIGCONT, which resumes the sound exactly where it left off. Setting **Noise
remote** in Hespera's Settings → Features to `http://<that-box>:8090` adds a
**Noise** card to Hespera's menu that links there. Hespera never contacts
that address itself — the card is a plain link your browser follows — so pointing
it somewhere is not a way to make the server fetch anything.

> One limitation worth knowing: SoX exposes no control socket, so noise gets no
> equivalent of the stall guard above. A noise process that *exits* is noticed
> and restarted on the next check; one that hangs while still running is not.

### On a Roku TV

Hespera has a Roku app that looks like Hespera does on a TV, with the same home
page, menu and players. Music and TV shows work in it. Shows resume where you left
them in any Hespera, remember the audio and subtitles you picked, skip intros and
go on to the next episode. An episode your TV can't play is converted while you
watch. Lyrics, the equalizer and dialogue boost are there too. The other sections are there and say they aren't ready yet. It isn't in the Roku
store, so you install it from this repository over your network.

1. On the Roku remote press **Home three times, Up twice, Right, Left, Right,
   Left, Right**. Turn on the installer, pick a password, and let the TV restart.
2. Make sure your Hespera answers on the network (`HESPERA_LISTEN=:8080`, see
   [Serving your household](#serving-your-household)).
3. Write `~/.config/hespera/roku.env`, readable only by you (`chmod 600`):

   ```
   ROKU_HOST=192.168.1.50
   ROKU_PASSWORD='the password you picked'
   HESPERA_SERVER=http://192.168.1.20:8080
   ```
4. Run `./roku/install.sh`. It needs `zip` and `curl`. The app opens on the TV.

On the remote, **\*** opens the player from any page, Play/Pause works anywhere,
and Rewind/Fast Forward move 15 seconds. The server's address can be changed on
the TV under **Settings**. A Roku gives an app no control over the sound, so the
server does that part. With the equalizer on, Hespera makes a copy of each song with
it, which takes a few seconds the first time, and keeps up to 2 GB of copies. Songs
play at their own volume when the equalizer is Flat. Dialogue boost is on until you
switch it off. It converts every episode while you watch, in stereo and at most 720
lines, so switch it off to get surround sound or to spare a small server. Shuffle plays up to 500 songs.
Subtitles stored as pictures, which most DVD and Blu-ray copies have, aren't
offered on the TV. Converting a 1080p HEVC episode is hard work for a small server;
`HESPERA_HLS_ENCODER=vaapi` hands it to an Intel or AMD graphics chip.
Leaving the app stops the music.

### Podcasts

Every other part of Hespera serves files you own. Podcasts do not: a show is a
remote RSS feed and an episode is a URL somebody else hosts. That difference
drives everything about how this works.

Open **Podcasts** from the menu. Search Apple's directory by name,
host or topic and press Follow — or paste a feed address directly, which works
for anything the directory does not list. Episodes play through the same
transport as audiobooks, so variable speed and resume-to-the-second come with
them, and your place in an episode survives a refresh of the feed.

**Nothing is downloaded.** There is no offline listening and no cache — an
episode is streamed while you listen and nothing is written to disk. That is why
podcasts need no library, no `MEDIA_ROOT` entry and no scan.

**Audio is proxied through Hespera, not fetched by your browser.** It costs a
little household bandwidth and buys three things: podcast hosts never see your
device or your IP, there is no mixed-content or cross-origin problem when a show
is served over plain http, and every outbound request stays behind one guard.

That guard matters more here than anywhere else in Hespera. Everywhere else the
server only ever contacts a fixed list of services compiled into the binary
(TMDB, MusicBrainz, and so on) — a podcast subscription is the one case where it
must reach a host *you* chose. So the address is checked at the moment the
connection is made, on the address it actually resolved to rather than on the
name: a feed cannot point Hespera at your router, at another machine on your
network, at the server itself, or at a cloud metadata endpoint, and a feed that
redirects toward one of those is refused at the hop that turns. Feed bodies are
size-capped and time-limited, and the episode-streaming URL takes an episode
number rather than an address, so nothing can steer it.

Feeds are refreshed when you press **Check for new episodes**; a failure is
recorded on the show rather than buried in a log. Cover art is displayed
straight from the show's own host and never copied, so there is nothing to clean
up when you unfollow — which also removes every episode and your place in them.

#### Old-time radio

**Old-time radio** (a tile under Free Resources) lists the Old Time Radio Researchers Group's single-episode
collections on the Internet Archive: about 210 radio series from the 1930s to
the 1960s, most listened to first, searchable by name. **Follow** makes the
series a show, listed on Old-time radio's own page, with every episode, oldest first (The Lone Ranger has
2,221), each dated by its broadcast. Episodes stream from the Internet Archive
through Hespera like any podcast episode, so nothing is downloaded, and in the
player `|<`, `>|` and Up Next step to the previous and next broadcast. **Check
for new episodes** re-reads the series from the archive. The show's **On the
Internet Archive** button opens the collection's page there, which names its
licence (mostly Creative Commons, non-commercial).

#### Concerts

**Concerts** (a tile under Free Resources) is the Live Music Archive on the
Internet Archive: almost 300,000 live recordings shared by bands that allow
taping and the people who taped them. It lists the most listened to first, and
you can search by band, venue, city or date. **Follow** makes the concert a
show on the Concerts page, the band as its artist, every track in the order it
was played and dated the night of the show. Tracks stream from the Internet
Archive through Hespera, so nothing is downloaded, and in the player `|<`, `>|`
and Up Next step through the set. Some bands allow only streaming, and those
play here as they do on the archive.

### Reading and marking up PDFs

PDFs open in Hespera's own reader, built on the same pdf.js that
[Nib](https://github.com/daniel-alexander4/nib) uses, instead of the browser's
PDF viewer. It shows one page at a time (or the full width, with **Fit to
screen** off), turns pages with the arrow keys or a remote, and opens where you
stopped reading. **Pages** shows a thumbnail of every page down the side, as Nib
does; click one to go there. **Search** finds words anywhere in the book, and
**Contents** lists the book's own chapters when it has them.

On a computer or phone, **Highlight**, **Draw** and **Text** mark up the page.
Press **Save** to write the marks into the PDF file itself, where any PDF reader
will show them. Leaving the book saves first. If the file changed after you
opened it, for instance because you marked it up on another device, Hespera
says so and saves only when you press **Save anyway**. Only the new marks are
sent to the server, so saving a 476 MB textbook takes about a second. The
markup tools are hidden on a TV.

If [Nib](https://github.com/daniel-alexander4/nib) 2.65 or later is installed,
a PDF's reader bar also has **Make EPUB**. Nib reads the PDF's text and pictures
into an EPUB, and Hespera saves it next to the PDF under the same name and puts
it on the shelf with the PDF's title, author, chosen cover and your place. The
PDF stays where it is. The work happens in the background, and a 750-page
textbook took about ten seconds; the bar changes to **Open EPUB** when it's
done. A scanned PDF has no text to reflow, and the bar says so. Tables come out
as plain lines, and maths comes out as pictures when Nib finds `pdftocairo`.
Sheet music and comics don't get the button.

### Free Resources

The **Free Resources** card, last in the menu, gathers every free collection
Hespera can add from, in three groups. **Education** has textbooks (OpenStax and
the Open Textbook Library), college courses (MIT OpenCourseWare, Open Yale Courses, Harvard's CS50 and
Stanford Engineering Everywhere), sheet music
(Mutopia, IMSLP and CPDL) and archive films (the Prelinger Archives). **Read and
listen** has Project Gutenberg's books, LibriVox's audiobooks, Open Yale's
lectures as audio, free comics, old-time radio and live concerts from the
Live Music Archive.
**Watch** has the Blender Foundation's open movies, classic films from the
Internet Archive, Soundies, museum art from the Art Institute of Chicago and The Met, and
webcams from the national parks, Alaska's airports, the volcano observatories and the
roads of California, Oregon and Washington. Each collection has its own page with three tabs: **Recent**
(what you watched, read or added lately), **Added** (everything you have added
from it) and **Browse** (the catalog, where you add more). Old-time radio and
Concerts have **Following** instead of the first two, since they stream and
keep nothing. Webcams has only its list.

What you add is saved in a folder named `Free Resources` inside your media folder,
one folder per collection (`Free Resources/Free Books`, `Free Resources/College
Courses`, `Free Resources/Classic Films` and so on), and Hespera makes each one the
first time you add something. Free items are listed only on their collection's
page, so Books, TV, Movies, Audiobooks, Home Media and Podcasts show only your own things
and don't link to the free collections: those are reached from the Free Resources card on
the home screen. Search
still finds both, and home's Continue watching includes a free lecture or film
you are part way through. If you used an earlier version, the free folders it
made inside your Books, TV, Movies and Audiobooks folders are moved into
`Free Resources` the first time the new version starts, keeping your place in
everything, your matches and your covers. A folder named `Open Media` from versions before 0.85 is renamed to
`Free Resources` the same way, with nothing to rescan.

Every collection's tab bar holds all the Free Resources collections, so you can
move from Textbooks to College courses in one press.

Every collection can be shown as **Cards** (covers) or as a **List**, one line
per title with its author, year and the other details the catalog has, such as
length, size or licence. Click a column heading to sort the whole collection by
it; click it again to reverse. The last column is the same Add, Read, Watch or
Listen button the card has. Each device remembers its own choice, so a desk can
use lists while the TV keeps covers.

Below a long list, the page bar shows the first and last page and the pages
near the one you're on, and a box where you type a page number and press Go.
A jump keeps your search, filter and sort.

### Free books from Project Gutenberg

**Free books** (a tile under Free Resources) is Project
Gutenberg, the archive of books whose copyright has run out (Conan, Sherlock
Holmes, Austen, the pulp science-fiction magazines and about 78,000 more).

The first visit shows a single **Set up** button. Pressing it downloads
Gutenberg's catalog, about 6 MB, which takes a few seconds. Nothing contacts gutenberg.org before
you press it. From then on you can browse the catalog's categories, search by
author, title or subject, filter by language, and open any author, subject or
category as a list of books with their covers.

Each book has an **Add** button. Pressing it downloads that book's EPUB from
gutenberg.org into
`Free Resources/Free Books/<Author>/<Title> (pg<number>).epub`, adds it to the
Free books page, and turns the button into **Read**. A short list also offers **Add
all**, which adds the books one after another.

Books, Textbooks, Sheet music and Comics each have a form for adding your
own files (on the last three they go into that collection's folder). It takes several at
once, or a zip of them, and the button shows a spinner while they go up. A PDF
has no cover of its own that Hespera can read, so after you add PDFs a page
shows the first five pages of each one and you pick the page to use as its
cover. Leave it and the book keeps the plain cover. The reader's bar has a
**Cover** button for every book: a comic offers its first five pages, an EPUB the
pictures inside it, a PDF its first five pages, and any book takes a picture
you upload. **Remove the chosen cover** puts the book's own cover back.

Searching and browsing use the local copy of the catalog, so they work at the
speed of your own machine and send nothing to Gutenberg. The catalog refreshes
itself when it is more than a month old, or when you press **Update catalog**.
It lives in its own file in the data directory (`gutenberg-catalog.sqlite`,
around 45 MB), separate from Hespera's database; deleting it only means
pressing Set up again. Requests to gutenberg.org go only to that one host over
https, identify Hespera by name as Gutenberg asks automated clients to, and are
size-capped. A download is checked to be an EPUB before it is moved into your
library, so a failed or half-finished one never appears there.

### Textbooks

The third Books tab, **Textbooks**, has open college textbooks from two
catalogs.

**OpenStax**, from Rice University, publishes about 85 textbooks anyone may
read and share (CC BY, a few CC BY-NC-SA): calculus, physics, biology,
chemistry, economics, history, nursing and more, some in Spanish. **Set up**
downloads OpenStax's list of books (about 1 MB). After that you can browse by subject or search by title,
subject or author. **Add** builds the book as an EPUB from OpenStax's online
edition into `Free Resources/Textbooks/<Title>.epub`, with the equations as real
math markup rather than pictures of them, every figure, the chapters as the
contents, and a title page that credits OpenStax and names the licence. When
OpenStax has no online edition of a book, or the build fails, Add downloads its
PDF instead, as `<Title>.pdf`. Either way the book is listed under OpenStax's
own title and authors. A textbook runs to 20–120 MB and takes from about 20
seconds to a minute; it carries on if you leave the page, and the card shows it
as downloading until it's in.

The **Open Textbook Library**, from the University of Minnesota, lists about
2,000 open textbooks from many publishers, reviewed by faculty. It is a
catalog, not a host: each book lives on its publisher's site, so a search here
looks it up live (only when you search) and each result opens on the Open
Textbook Library in your browser. A PDF or EPUB you download from there is
added to `Free Resources/Textbooks` by itself when your browser is on the machine Hespera
runs on; from another device, use **Add a textbook you downloaded**.

### Sheet music

The fourth Books tab, **Sheet music**, searches three free sheet-music libraries
at once.

The **Mutopia Project** (about 2,100 pieces, every one public domain or
Creative Commons) works like Free books. The first visit shows **Set up**,
which downloads Mutopia's catalog (about 1 MB). After that you can browse by style, search by composer,
title, opus or instrument, and open any composer, instrumentation or style as a
list. **Add** downloads the piece's Letter-size PDF into
`Free Resources/Sheet Music/<Composer>/<Title> (mutopia-<number>).pdf`. A piece
published as separate parts comes as a folder of PDFs, and its **Read** button
opens the full score.

**IMSLP** and **CPDL** are much bigger, but both block downloads by apps: IMSLP
asks for a human check before each file, and CPDL puts its whole site behind a
browser check. So Hespera only shows what they have. A search lists IMSLP's
matching works (looked up live, only when you search), and opening one lists
its PDF scores with IMSLP's own copyright label for each. Every score opens on
IMSLP in your browser, where you download it yourself. CPDL is a button that
opens CPDL's own search for the same words. When the browser is on the machine
Hespera runs on, the PDF you download is added to `Free Resources/Sheet Music`
by itself (see [Downloads you make in your
browser](#downloads-you-make-in-your-browser)). From any other device, **Add a
PDF you downloaded** at the bottom of the page does the same.

IMSLP's copyright labels are judged for Canada, where IMSLP is based. A score
marked public domain there may not be public domain where you live.

### Comics

The fifth Books tab, **Comics**, searches four free comic libraries at once.
CBZ and CBR comics both open in the reader, page by page. Comics kept in one
folder read as a series: Books shows the folder as one card, which opens
at the episode you read last (or episode 1), and turning past the last page
of an episode opens the next one. The reader's bar zooms a comic or PDF:
**Fit page** shows the whole page with nothing to scroll, **Fit width** fills
the width, and the zoom buttons (or Ctrl and + / −, or Ctrl and the scroll
wheel) set any size, with the percentage button going back to 100%. Fit page
or Fit width is remembered on each device.

**Pepper&Carrot**, David Revoy's webcomic, is published under Creative Commons
(CC BY 4.0). **Set up** downloads its episode list (a few KB). **Add** downloads an episode's pages and saves
them as `Free Resources/Comics/Pepper&Carrot/Episode NN - Title.cbz`, with the
author and licence written inside the file.

The **Digital Comic Museum** and **Comic Book Plus** hold thousands of
public-domain Golden Age comics. Both sit behind a browser check and need a free
account to download, so Hespera never contacts them. A search gives you a
button that runs the same search on each site in your browser, where you sign
in and download.

The **Internet Archive**'s comics collection is searched live when you search.
Anyone can upload there, and the copyright label on each item is the
uploader's own claim, so each result opens on archive.org and nothing is added
in one press.

A comic you download from any of these is added to `Free Resources/Comics` by itself when
your browser is on the machine Hespera runs on. From another device, use
**Add a comic you downloaded** (CBZ, CBR or PDF). Hespera checks what the file
really is, so a RAR named `.zip` is filed as a CBR and an archive with no page
images is refused.

### Free audiobooks from LibriVox and Open Yale

**Free audiobooks** (a tile under Free Resources) lists LibriVox's recordings, most listened to first, and searches
them by title and author. LibriVox volunteers read public-domain books aloud,
and the recordings are public domain in the USA (not necessarily in other
countries). Hespera reads the catalog from the Internet Archive, where LibriVox
keeps every recording, and only ever adds items LibriVox itself uploaded there.

**Set up** makes the `Free Resources/Free Audiobooks` folder. **Add** downloads
the book's chaptered m4b, joins a long book's two or three parts into one file,
and writes the title, author and cover into it, saving it as
`Free Resources/Free Audiobooks/LibriVox/<Author> - <Title> [<id>].m4b`. Every chapter is kept, so
`|<` and `>|` step through them as with any audiobook. The add carries on if you
leave the page, and the book shows **Listen** once it is in your library.

The tab's second source, **Open Yale lectures**, lists the 42 Open Yale Courses
the Internet Archive holds only as audio (Game Theory, Financial Theory, Death,
Listening to Music and the rest), each 20 to 38 lectures and 1 to 2 GB. The list
is built into Hespera, so the page contacts no one. **Add** downloads every
lecture, checks each against the exact copy Hespera's list names, and joins them
into one book with a chapter per lecture, saved as
`Free Resources/Free Audiobooks/Open Yale Courses/<Course> [<id>].m4b`. It runs in the background,
and the card counts the lectures as they arrive. A course needs about twice its
size free while it is put together, and the add says so before it starts if the
disk is short. The lectures are Creative Commons BY-NC-SA 3.0.

### Free movies from the Blender Foundation

**Open movies** (a tile under Free Resources) lists the
short films the Blender Foundation made with its free 3D software and released
under Creative Commons Attribution: Elephants Dream, Big Buck Bunny, Sintel,
Tears of Steel and Cosmos Laundromat. Each card shows the film's credit and
licence.

**Set up** makes the `Free Resources/Open Movies` folder. **Add** downloads the
film from the Internet Archive, checks it against the exact copy Hespera's list
names (its size and SHA-1), and saves it as
`Free Resources/Open Movies/<Title> (<Year>).<ext>`. With a TMDB key it is matched to the
film straight away, so it appears on the Open movies page with its poster and details;
without one it waits in the review list like any other unmatched film. The add
carries on if you leave the page.

### Classic films from the Internet Archive

Free movies has a second source, **Classic films**: the feature films in the
Internet Archive's Feature Films collection that are marked public domain, about
7,700 of them, from silent films to 1960s B-movies. The list starts with the most
watched; you can search by title, sort by title, year or downloads, and switch
between cards and a list. The public-domain mark is the uploader's, not
Hespera's, and each film's page on the archive says where it came from.

**Add** downloads the film's one playable copy (the archive's H.264 MP4, or its
smaller 512 kb copy when that is all there is), checks its size and SHA-1 against
the archive's, and saves it as `Free Resources/Classic Films/<Title> (<Year>).mp4`.
The library scan then matches it to TMDB like any film you copied in yourself.
When an item holds several copies of the same film, the largest is taken, and a
film that comes with its extras is added without them. An item of several shorts,
or a film split into reels, becomes a show instead, with one episode per part in the
order the archive names them, kept in `Free Resources/Classic Films/Shorts`.
An item it can't sort out says so on its card and stops offering Add. A feature is
usually 400–850 MB, so an add takes a few minutes; it carries on if you leave the
page.

### Museum art from the Art Institute of Chicago and The Met

**Museum art** searches the public-domain works of two museums that give their
pictures away for any use (CC0): the Art Institute of Chicago, about 62,000
works, and The Metropolitan Museum of Art. A row at the top switches between
them. With no search the Art Institute shows its own order and The Met its
highlights (about 2,000 works). A search finds works with all of its words.
**More options** narrows it further: look only in the artist or the title, pick a
kind of work (paintings, drawings and watercolors, prints, photographs,
sculpture, textiles, ceramics), and give the years it was made between (a minus
sign for BCE). The Art Institute can also list oldest or newest first. The Met answers one work at a time, so its first
page takes a few seconds; going back to it is quick.

**Add** downloads one picture of the work, 1686 pixels wide from the Art
Institute (about 1 MB) and The Met's full-size original (usually 2–4 MB), and
saves it as `Free Resources/Museum Art/<Museum>/<Artist> - <Title> (<Date>) [<id>].jpg`.
It is listed on the collection's own page, never among your photos in Home
Media, and the viewer shows the credit line each museum asks for (artist, title,
date, museum). **Add all** adds every work on the page you're looking at, one
after another (a page of the Art Institute's 60 took about half a minute).
**Delete** in the viewer removes a work you added, and its card on the museum's
page offers Add again. Nothing reaches either museum until you press Set up.

### Webcams

**Webcams** opens on a button for each state and territory that has a camera.
A state opens on a button for each kind of camera it has: **National parks**,
**FAA weather**, **Volcanoes** and **Roads**. Parks go straight to their cameras;
the others open on a button for each place, volcano or town first. Inside one, the state's buttons stay at the top, the one you're in lit: press it to go back to the state, or another to switch. Only a camera
shows a picture. A search looks in whatever you're inside: every camera, one
state, or one kind in one state. A camera's page shows its picture and fetches a
new one while you watch, straight from the camera's own server; nothing is
downloaded or kept. Opening Webcams for the first time asks every source for its
list at once.

**National parks** is the National Park Service's live cameras, about 240 of
them. A park that spans two states is in both, and cameras the Park Service gives
no state are under Other. A picture updates every minute. About thirty-five
cameras are live video, which plays only on the Park Service's site, so their
page shows a still and a link (not on the TV). The list is refreshed once a week.
Without a key of your own Hespera uses the Park Service's shared demo key, which
runs out when many people use it from one address; a free key from api.data.gov,
entered in Settings → Integrations, avoids that.

**FAA weather**, under Alaska, is the FAA's weather cameras at Alaska's airports
and mountain passes, about 120 of them in 34 places, most with four cameras
looking different ways. Hespera reads the list from the Alaska Volcano
Observatory, which keeps a copy of each camera's picture, once a day. The
pictures are not for flight planning.

**Volcanoes** is the U.S. Geological Survey's volcano cameras, about ninety of
them, under Alaska, Washington, Oregon, California and Hawaii by the observatory
that runs them. The list is read once a day and lists only cameras that sent a
picture in the last week.

**Roads**, under California, Oregon and Washington, is each state's traffic
cameras: Caltrans's (about 3,400 in service), the ones on Oregon's TripCheck,
including the cameras cities and counties share there (about 1,200), and WSDOT's
(about 1,600). They open on the towns, A to Z: pick a town, then the road, and the
cameras are listed under their exits in number order ("Exit 164"), those near no
exit last. A town with one road goes straight to its cameras. **By road** lists
the state's roads instead, each end to end, interstates first. A search finds a
town or an exit too ("oakland exit 21"). A camera is filed under the city it
stands in or one within five miles, else the nearest named place; about half have
an exit, since many roads have no numbered ones. Hespera works both out from the
camera's position, with city boundaries from the U.S. Census Bureau and exit
numbers from OpenStreetMap that come inside it, so neither is ever contacted. A
state's list is read once a week.

The FAA, volcano and road pictures reload every two minutes while you watch. None
of them needs a key.

### Slideshow

**Slideshow** on Home Media plays the pictures of the list you're looking at
(a folder, a year, newest or oldest first) over the whole screen, one after
another; clips are skipped. **Slideshow from here** in the photo viewer starts
at that picture, and Museum art has its own. The bar at the bottom sets how long
each picture stays (3 seconds to 5 minutes), the order (as listed or shuffled),
the effect (fade, a slow pan and zoom that moves each picture its own way, or none), whether a picture shows whole
or fills the screen, captions (the name and date, or a museum's credit line), and
whether it starts over or stops at the end. The choices are kept on each device.
On a remote, left and right step, OK pauses, down goes to the bar and Back
leaves. A shuffled show started from the toolbar begins on a random picture,
and the counter shows each picture's number in the list, so you can see it
jumping about.
The bar hides 3 seconds after the last key press or mouse move, playing or
paused, and the screen is kept awake while the slideshow plays.

### Fix a show matched to the wrong one

When TV has matched a show to the wrong one on TMDB (the BBC's Ghosts matched to
the American one), press **Fix match** on the show's page. It lists TMDB's shows
of that name with their year, country and a line about each, and searches for
another name if you type one. **Use this** moves every episode of the show onto
the one you picked, with what you've watched and where you stopped, and fills in
its poster, seasons and cast. A later scan keeps your choice. File names don't
change; **Tidy file names** (below) renames them to the right show.

### Local shows: video TMDB doesn't know

TV lists the shows it has matched to TMDB. Anything it couldn't match waits on
the review page (**N shows need matching →** on the TV page): titles TMDB
doesn't have, and folders whose files have no episode numbers at all, such as
`My Course/Lecture 1.mp4`. **Keep as a local show** puts either in TV as a show
of its own. A folder becomes a show named after the folder, its files episodes
in name order (Lecture 2 before Lecture 10). A title keeps the season and
episode numbers its files carry. A local show has a plain poster (a course or film
added from Free shows uses the Internet Archive's picture) and no cast or
details, and otherwise works like any other: it resumes, appears in Continue
Watching, and Up Next plays the next episode. Files added to the folder later
appear on the review page again; keeping them adds them to the same show.

### Tidy file names

Hespera can rename your music, TV episodes and films to the layout Plex and
Jellyfin expect, once they are matched:

    Doctor Who (2005)/Season 03/Doctor Who (2005) - S03E01 - Smith and Jones.mkv
    The Banshees of Inisherin (2022)/The Banshees of Inisherin (2022).mkv
    The Temptations/The Ultimate Collection (2002)/02 - My Girl.mp3

A film inside a folder you made that holds several films (`Monty Python/`)
stays in that folder, in a folder of its own. Subtitles and `.edl` files
named after a video move with it, and when everything in a folder went to one
place, its cover art, `.nfo` files and Extras folder go too. Each file's
history in Hespera stays with it (plays, places, matches, playlists), because
Hespera updates its own record of the file as it moves it, and the scrub
previews are kept. A music track whose title came from its file name
(`09 Shake A Leg`) gets the title without the number, and the track number if
it had none, written into its tags; a title or number the file already has is
never changed. Files that aren't matched, extras, local shows and Free
Resources keep their names, and so does a show whose files are numbered
in a way TMDB doesn't list (a season TMDB doesn't have). A film or show whose
own name gives a year more than one away from its match keeps its name too,
because the match is probably wrong; pick the right title yourself and it is
renamed. Nothing is ever moved over a file already there.

To tidy a whole library from a terminal on the server:

    hescli organize <library-id>            # lists what would move, moves nothing
    hescli organize <library-id> --skipped  # also lists what stays, and why
    hescli organize <library-id> --apply    # does it, as a job
    hescli organize undo <job-id>           # puts that run back

`--keep <file>` takes a file listing absolute paths, one per line, that keep
their names. If you also run Plex, it keeps a renamed file's watch history
when it has matched the file to its own catalog, and starts the file over
when it hasn't, so list the files Plex shows as unmatched that you have
watched.

To do it as new files arrive, turn on **Settings → Features → Tidy the names of
new files** (or `hescli config set organize_enabled 1`). From then on, each
scan renames the files it added once they are matched; the files already in
your libraries are left as they are. Hespera needs write access to the
folders. Another program that knows your files by name (a torrent client
seeding them, a copy job that compares names) will see them as gone.

### Free shows: college courses, the Prelinger Archives and Soundies

Three tiles under Free Resources hold free shows: **College courses**, from
four schools, **Archive films** from the Prelinger Archives, and **Soundies**.

**MIT OpenCourseWare** is read from the Internet Archive and searched by title
page by page. It lists the course videos MIT itself uploaded there (under
Creative Commons BY-NC-SA), most watched first. A course opens a page listing
its lectures and how big they are before anything is downloaded. **Add course**
downloads the lectures one at a time into
`Free Resources/College Courses/MIT OpenCourseWare/<Course> [<id>]/`, checks each against the
archive's SHA-1, and adds it to a local show named after the course as it
lands, so the first lecture can be watched while the rest download. Lectures
are numbered in course order. Where MIT publishes a lecture's captions only as
a separate `.srt`, they are added to the video as a subtitle track. If a
lecture fails, the rest still land and **Add the rest** fetches only what is
missing. Some older courses MIT uploaded only as RealMedia or QuickTime; those
are added from the archive's own MP4 copies, which are low resolution, and the
course page says so. A course is a few gigabytes, so the course page shows how far the add
has got.

**Open Yale Courses**, **Harvard CS50** and **Stanford Engineering Everywhere**
are fixed lists built into Hespera, so their pages show every course without
contacting anyone. All three publish under Creative Commons BY-NC-SA. Yale's
lectures come from the Internet Archive, each checked against the size and
SHA-1 the list recorded; four courses are there as video (Death, Financial
Markets, Introduction to Political Philosophy and The American Revolution).
CS50's twelve courses download at 720p from CS50's own server, with CS50's
English captions added to every lecture as a subtitle track; a CS50 course is
5 to 35 GB. Stanford's nine engineering courses (Programming Methodology through
Convex Optimization II, including Machine Learning) download from
see.stanford.edu. Each course goes in
`<library>/<School>/<Course>/` and adds the same way as an MIT course: lecture
by lecture, watchable as each one lands. The course page shows the total size
first.

**Prelinger Archives** lists the public-domain films in Rick Prelinger's
collection: advertising, educational, industrial and amateur films. **Add**
downloads the film's H.264 copy, checks it the same way and saves it as
`Free Resources/Archive Films/<Year> - <Title> [<id>].mp4`. Every film joins one
show, Prelinger Archives, where they list by year.

**Soundies** were three-minute music films made for jukeboxes in the 1940s,
and Snader Telescriptions the ones made for television after them. The page
lists the 41 the Internet Archive holds marked public domain (most of them
labelled by the Prelinger Archives). **Add** downloads the film's playable copy,
checks it, and saves it as `Free Resources/Soundies/<Year> - <Title> [<id>].mp4`.
Every film joins one show, Soundies, where they list by year.

**Set up** makes the collection's folder under `Free Resources`. An add carries on
if you leave the page.

### Downloads you make in your browser

Some sources only let a person download: IMSLP asks for a human check, and
CPDL, the Digital Comic Museum and Comic Book Plus put a browser check (and,
for the comic sites, a sign-in) in front of every file. Hespera does not try to
get past those. You do, in your own browser, and the browser saves the file to
your Downloads folder as usual.

When you follow one of those links from Textbooks, Sheet music or Comics,
Hespera watches your Downloads folder for the next 30 minutes. A finished file
of a type that tab takes (a PDF or EPUB for Textbooks; a PDF for Sheet music;
a CBZ, CBR or PDF for Comics) is copied into
the library, checked, scanned, and then removed from Downloads. It shows up in
a **Just added** list at the top of the tab. Files that were already in
Downloads before you clicked are never touched, a file still being written is
left alone, and a file that turns out not to be what the tab takes stays in
Downloads with the reason shown.

This only works for a browser on the machine Hespera runs on, since that is
the only Downloads folder Hespera can see. Set `HESPERA_DOWNLOADS_DIR` to point
it somewhere else, or to `off` to turn it off.

On a TV (the `tv` display scale) none of this is offered. A remote has no way
back from another website, so links that open another site are left out of
the remote's path and do nothing when pressed, and the sections for sources
that only work in a browser are replaced by a note. The same goes for links
to TMDB, Wikipedia, MusicBrainz and podcast websites elsewhere in the app.

### Security posture

Hespera has **no authentication layer, by design** — it is a single-machine
media app, and in app mode it is only reachable from your own computer.
That means anyone who can reach the port in server mode has *full* access:
not just playback, but the tag editor (writes into your music files), the
integrity auto-repair (the one path that rewrites media files), every Books
tab (download or upload new files into your media folder, several at a time
or as a zip),
settings, and shutdown. Watching the Downloads folder can only be switched on
from the machine Hespera runs on. The built-in CSRF guard and Host check stop hostile web pages,
not direct network peers. The Host check refuses any request addressed to a
name that could belong to someone else's website (a DNS-rebinding attack): IP
addresses, single-word names like `plex`, and names ending in `.local`, `.lan`,
`.home.arpa`, `.internal` or `.localhost` always work. If you reach Hespera by
a full domain name, for example through a reverse proxy, list it in
`HESPERA_ALLOWED_HOSTS`. Hence the loopback default: exposing Hespera to a network is
an explicit choice, and should only be made on a network you trust end to
end. For anything beyond that (shared LAN, remote access), put a reverse
proxy with authentication in front (Caddy `basic_auth`, nginx `auth_basic`,
Tailscale, etc.) — that is the supported pattern, not an app-level login.

### Power button: shutting down an appliance box

On a TV box with no keyboard, the only way to stop the machine is usually to
pull the plug — which is how filesystems end up replaying journals and
external drives collect unclean power cycles. Hespera can show a power button
on the home screen instead, which shuts the machine down through systemd:
the service stops, the database is flushed, and your library filesystem is
unmounted cleanly.

It is **off by default**, and deliberately awkward to turn on, because the
same binary runs household servers and desktop app windows where halting the
host would be destructive. To enable it:

1. Turn on **Settings → Features → "Show a power button on the home screen"**
   (or `hescli config set power_button_enabled 1`).
2. Grant the user Hespera runs as permission to power off the machine, by
   creating `/etc/polkit-1/rules.d/50-hespera-poweroff.rules`:

   ```javascript
   polkit.addRule(function (action, subject) {
     if ((action.id == "org.freedesktop.login1.power-off" ||
          action.id == "org.freedesktop.login1.power-off-multiple-sessions") &&
         subject.user == "YOUR_USERNAME") {
       return polkit.Result.YES;
     }
   });
   ```

   Both action ids are needed, not just the first: logind escalates to the
   `-multiple-sessions` variant whenever another session is open, and on an
   appliance box — a kiosk on tty1, plus any SSH login — that is the normal
   state rather than the exception. Note also that the service runs with no
   active login session, so the rule has to return `YES` outright; a rule
   relying on polkit's "active session" path will never match it.

That polkit rule is **not** shipped in the package on purpose: installing a
rule that lets a web UI halt its host would be a silent privilege escalation
on every machine Hespera is installed on. Granting it is your decision, per
machine. Without it the button still appears, but reports an error instead of
powering off.

Two safeguards apply regardless of the setting: the button is shown and
accepted **only in a browser on the machine itself** (other devices on your
network never see it, and their requests are refused), and it always asks for
confirmation first — a remote's arrow keys pass through the home screen's
utility row, and a single stray press should not end playback for everyone.

### Screen mode: when a TV shows nothing, or the wrong size

A computer and a TV agree on a video mode when they're plugged together. If
the TV was switched off, or on another input, at the moment the machine
booted, they never had that conversation — so you get no picture at all, or a
picture at some resolution the TV would rather not use. Until now the only
cure was editing the kernel command line on the boot partition and rebooting.

Hespera can pick the mode instead, from **Settings → Features → "Let Hespera
set this machine's screen mode"** (off by default). Choose a resolution and
refresh rate, and it applies at once — then asks whether you can still see
anything. If you don't confirm within fifteen seconds it puts the old mode
back on its own, so a mode your TV can't display fixes itself rather than
leaving you with a black screen and no way to undo it. A mode you *do*
confirm is remembered and re-applied every time Hespera starts, so it
survives reboots.

Requirements and limits, in one place:

- **Linux running X11 only.** It uses `xrandr`, from the `x11-xserver-utils`
  package. On macOS and Windows the desktop owns display configuration and
  the setting doesn't appear.
- **If Hespera runs as a background service**, it has no display session of
  its own, so it can't reach the screen until you tell it which one:
  add `DISPLAY=:0` to `/etc/default/hespera` and restart the service. (If
  your X session keeps its authority file somewhere unusual, add
  `XAUTHORITY=/path/to/.Xauthority` too.) Until you do, the setting says so
  rather than offering a control that quietly does nothing.
- Like the power button, it is shown and accepted **only in a browser on the
  machine itself** — other devices on your network never see it.
- `hescli config set display_mode "HDMI-1 1920x1080 60.00"` sets it from an
  SSH session, which is the way in when there's nothing on the screen to look
  at. That takes effect at the next restart.
- It can only choose among modes the screen tells the computer it supports.
  If the connector reports **nothing attached** — a TV that was off at boot,
  showing no EDID at all — there is no list to choose from, and the fix is
  still a forced mode on the kernel command line (`video=HDMI-A-1:1920x1080@60D`
  in `/boot/firmware/cmdline.txt` on a Raspberry Pi) or a saved EDID file.
  Kill switch: `HESPERA_NO_DISPLAY_CONTROL=1`.

### Performance: sharing a disk with another media server

Hespera runs all of its background work — library scans, integrity checks,
loudness analysis, thumbnail and preview generation — at **idle I/O priority**
(and nice 19), so a long scan yields the disk to anything that needs it right
now, like Plex or Jellyfin streaming a movie from the same drive.

One catch: the kernel only enforces I/O priorities when the disk's scheduler
supports them, and the default on most distros (`mq-deadline`) ignores them.
Check yours (replace `sdb` with your media disk):

```sh
cat /sys/block/sdb/queue/scheduler   # [mq-deadline] → priorities are ignored
```

For a spinning disk (external USB drives especially), switch it to `bfq`:

```sh
# apply now
sudo modprobe bfq
echo bfq | sudo tee /sys/block/sdb/queue/scheduler

# make it stick across reboots
echo bfq | sudo tee /etc/modules-load.d/bfq.conf
echo 'ACTION=="add|change", KERNEL=="sdb", ATTR{queue/scheduler}="bfq"' \
  | sudo tee /etc/udev/rules.d/60-media-disk.rules
```

With `bfq`, Hespera's background jobs still use the disk's full speed when it
is otherwise idle — they only step aside under contention. On NVMe/SSD media
disks this tuning rarely matters; it is for rotational disks shared with
playback.

### Remote control: your desktop may be eating fast-forward and rewind

Hespera honors the hardware media keys a TV remote sends through an IR receiver
(a Flirc, say): play/pause, fast-forward, rewind, next, previous. On a Linux
desktop, though, **fast-forward and rewind may never reach it** — and the cause
is upstream of Hespera.

Cinnamon and GNOME grab the media keysyms globally, then re-dispatch them to the
browser over MPRIS. That works for play/pause, next and previous, which have
MPRIS verbs. **MPRIS has no fast-forward or rewind verb**, so the desktop grabs
those two keys, finds nothing to forward them to, and the press dies there: the
browser never sees it, as a media action *or* a keystroke. The symptom is
distinctive — play/pause works, FF/RW do nothing at all.

The fix is to release the two keys so they fall through to the focused window,
which is all Hespera needs (it already handles them):

```sh
# Cinnamon
gsettings set org.cinnamon.desktop.keybindings.media-keys audio-forward "[]"
gsettings set org.cinnamon.desktop.keybindings.media-keys audio-rewind  "[]"

# GNOME
gsettings set org.gnome.settings-daemon.plugins.media-keys seek-forward  "[]"
gsettings set org.gnome.settings-daemon.plugins.media-keys seek-backward "[]"
```

This only gives up a desktop-wide FF/RW shortcut that, for MPRIS players like a
browser, was doing nothing in the first place. Leave the play/pause binding
alone — that one is *how* play/pause reaches Hespera.

### Configuration

Day-to-day settings (media folder, API keys, feature toggles, subtitle
defaults) live in the in-app **Settings** page. Environment variables cover
the rest — all `HESPERA_`-prefixed:

> **Bundled provider keys.** Official release binaries ship with bundled keys
> for TMDB, fanart.tv, and OpenSubtitles, so a fresh download matches TV/Movies
> and searches subtitles with no setup. A key you enter in Settings (or via the
> env vars below) always overrides the bundled one. Binaries you build from
> source carry no bundled keys — supply your own to enable those features.

| Variable | Default | Purpose |
|----------|---------|---------|
| `HESPERA_NO_BROWSER` | (unset) | Set → **server mode**: no app window, honors `HESPERA_LISTEN`. Unset → app mode (chromeless window on a random loopback port) |
| `HESPERA_LISTEN` | `127.0.0.1:8080` | Server-mode listen address — loopback by default; LAN exposure is an explicit opt-in (`:8080`) |
| `HESPERA_ALLOWED_HOSTS` | (unset) | Comma-separated extra host names Hespera answers to, e.g. a reverse proxy's public name. IP addresses, single-word names and `.local`/`.lan`/`.home.arpa`/`.internal`/`.localhost` names never need listing; any other name gets 421 |
| `HESPERA_DATA_DIR` | per-user config dir | Database, caches, artwork |
| `HESPERA_DB_PATH` | `<data dir>/hespera.sqlite` | Database path |
| `HESPERA_MEDIA_ROOT` | home dir | Media root (the path-containment boundary; also settable in Settings → Libraries) |
| `HESPERA_TMDB_API_KEY` | bundled | TMDB key for TV/movie matching. Official releases ship a bundled key — set your own only for a dedicated key (also settable in Settings) |
| `HESPERA_FANARTTV_API_KEY` | bundled | fanart.tv key — artist image backfill. Releases ship a shared project key; set your own **personal** key for faster new-artwork access |
| `HESPERA_THEAUDIODB_API_KEY` | | Optional TheAudioDB key — artist bio/image backfill (user-supplied) |
| `HESPERA_LASTFM_API_KEY` | | Optional Last.fm key — popularity blend for shuffles (user-supplied) |
| `HESPERA_NPS_API_KEY` | | Optional api.data.gov key for Webcams (user-supplied; without one Hespera uses the shared demo key) |
| `HESPERA_OPENSUBTITLES_API_KEY` | bundled | OpenSubtitles consumer key — on-demand subtitle search. Releases ship a bundled consumer key (5 downloads/day per IP without an account) |
| `HESPERA_OPENSUBTITLES_USER_AGENT` | `Hespera v1.0` | OpenSubtitles consumer UA, formatted `AppName vX.Y` |
| `HESPERA_OPENSUBTITLES_USERNAME` / `HESPERA_OPENSUBTITLES_PASSWORD` | | Optional opensubtitles.com account; subtitle downloads then use its daily allowance (also Settings → Integrations) |
| `HESPERA_LOG_LEVEL` | `info` | Log level (`debug`/`info`/`warn`/`error`). Per-request access logs are emitted at `debug`; the default `info` keeps request serving off the log path. Set `debug` to see per-request logs |
| `HESPERA_FFMPEG_CONCURRENCY` | 4 | Max concurrent ffmpeg/ffprobe processes |
| `HESPERA_HLS_ENCODER` | `software` | HLS video encoder: `software` (libx264) or `vaapi` (opt-in hardware encode) |
| `HESPERA_HLS_SEGMENT_CONCURRENCY` | 1 | Max concurrent HLS segment transcodes (keeps prefetch bursts off every core) |
| `HESPERA_FFMPEG_ACQUIRE_TIMEOUT` | 2s | How long foreground ffmpeg work waits for a slot |
| `HESPERA_TV_HLS_CACHE_MAX_BYTES` | 20GiB | HLS transcode cache budget |
| `HESPERA_TV_CACHE_MAX_AGE` | 72h | HLS cache entry max age |
| `HESPERA_TRICKPLAY_CACHE_MAX_BYTES` | 10GiB | Scrub-preview sprite cache budget |
| `HESPERA_DOWNLOADS_DIR` | your Downloads folder | Where Books → Textbooks, Sheet music and Comics pick up files you download in your browser (`XDG_DOWNLOAD_DIR`, else `~/Downloads`). Must be absolute; `off` turns pickup off |

