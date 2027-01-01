# Media Source of Truth (SoT)

> **Consult this document before doing any work that touches media data** —
> scanning, matching, pruning, playback state, artwork, or any new query/handler
> that reads or writes a media row. It describes *what owns each piece of data*,
> *how a file on disk maps to DB rows*, and *what survives vs. what is lost*
> across rescans, rematches, moves, and deletions. If you change any of this
> behavior, update this doc in the same commit (see "Keeping this in sync").

---

## 0. The one invariant

**The filesystem under `HESPERA_MEDIA_ROOT` is authoritative for which media
exists. The SQLite DB is a *derived index*, keyed by absolute path, that scans
reconcile toward the disk.**

- Delete the DB → a rescan rebuilds everything that is re-derivable from files.
- The DB is authoritative *only* for **derived/added state**: parsed tags,
  match decisions, probe/stream info, artwork pointers, and **user-generated
  state** (playback progress, play history, manual matches/skips).
- Identity of a file row is **`UNIQUE(library_id, abs_path)`** — the path *is*
  the reconciliation key. There is **no content-hash identity**; a moved file is
  a new row (see §5 for the move-relink mitigation).

Config: `internal/config/config.go` — `DataDir` (DB + all derived artifacts) and
`MediaRoot` (the media tree). Both must be absolute; scanners reject a library
`root_path` that is not under `MediaRoot`.

---

## 1. Quick-lookup table

| | **Music** | **TV** | **Movies** |
|---|---|---|---|
| File row (the SoT join to disk) | `music_tracks` | `tv_series_files` | `movie_files` |
| Path column / identity | `abs_path` / `UNIQUE(library_id, abs_path)` | same | same |
| Change signal | `file_size_bytes` + `mtime_unix` | same | same |
| Content signature | `checksum_sha256` (stored) | *(none)* | *(none)* |
| Match/identity lives in | `music_albums` / `music_artists` rows | `tv_series_identities` (1:1, PK `file_id`) | inline on `movie_files` |
| Match metadata cache | — (live MB/CAA) | `tv_series_metadata_cache` (JSON by `entity_key`) | `movie_metadata_cache` |
| Artwork rows | `art_path` on album/artist | `tv_series_art` | `movie_art` |
| Cast / people | — | `people` + `credits` (global TMDB cache; `credits.media_type` discriminates tv/movie) | reuses `people` + `credits` |
| Playback/resume | — | `tv_playback_progress` (PK `file_id`) | `movie_playback_progress` (PK `file_id`) |
| Other user state | `play_history`, `playlist_tracks` (FK `track_id`) | `tv_series_track_prefs` (PK `series_id`: the show's audio/subtitle choice) | `movie_track_prefs` (PK `file_id`: the film's audio/subtitle choice) |
| Scanner | `internal/scan` (`ScanMusic`) | `internal/tvscan` (`ScanTV`) | `internal/moviescan` (`ScanMovies`) |
| Matcher | `internal/match` (`RunMusicMatch`) | `internal/tmdb` (`RunTVMatch`) | `internal/tmdb` (`RunMovieMatch`) |
| Move-relink | `relinkMovedTracks` | `relinkMovedFiles` | `relinkMovedFiles` (moviescan) |

Schema for every table above is in `internal/db/migrate.go` (`schemaSQL` const;
column additions via `ensureColumn` in `Migrate()`).

---

## 2. The scan lifecycle (all media types)

Every scanner follows the same disk→DB reconciliation shape:

1. **Guard** — resolve the library `root_path` and `MediaRoot` **through symlinks**
   (`pathguard.ResolveLibraryRoot`), assert one is under the other. Rows store
   resolved paths, so walk, relink and prune all use the resolved root.
2. **Walk** — `filepath.WalkDir` over the tree, filtered by extension
   (`music.IsAudioExt` / `video.IsVideoExt`); dot-prefixed files are skipped
   (AppleDouble, a crash-orphaned `.hespera-repair-*` temp). An unreadable
   subfolder is logged and skipped (`pathguard.WalkErrSkip`) instead of
   aborting the scan; only an error on the root itself aborts. A folder that is
   **another library's root** is never walked (`internal/libroots`) — roots may
   nest (Free Resources inside a library at the media folder; the Classic film
   shorts library inside Classic films), and each file belongs to exactly one
   library: the innermost.
3. **Upsert per file** — `INSERT ... ON CONFLICT(library_id, abs_path) DO UPDATE`.
   New path → new row. Existing path → file facts refreshed.
   - **Change detection**: an unchanged file (same `file_size_bytes` *and*
     `mtime_unix`) skips expensive work — music skips the file **entirely** on
     a library walk (no tag read, no upsert; everything a music row carries
     derives from tags, which haven't changed — so tag-*normalization*
     improvements don't reconverge on unchanged files; the album Rescan button
     and tag editor use the always-full-read `ScanFile`/`ScanFiles` path
     precisely for that); TV skips the ffprobe but still refreshes the cheap,
     filename-derived identity.
4. **Move-relink** *(before prune — see §5)* — transfer irreplaceable per-file
   state from an orphaned old row to its moved-to new row.
5. **Prune** — for each row whose `abs_path` is under root and fails `os.Stat`,
   `DELETE`. Rows under a subfolder the walk could not read are never pruned
   or relinked — unknown, not missing. FK `ON DELETE CASCADE` removes dependent rows.
   - **Prune-safety guard** (all four scanners): when the walk ingested **0
     files** but the library still holds **>0 rows**, relink+prune are skipped
     with a warning and the scan finishes normally. A root that is present but
     empty is far more likely an unmounted mount point than a deliberately
     emptied library, and pruning it would delete every row (and the
     playback/match state only rows carry — see §9). A deliberately emptied
     library still cleans up via a rescan once the root has *some* content, or
     via library delete. (The boot job auto-resume has the same guard upstream —
     it skips enqueueing for a missing/empty root.)
6. **Cleanup** *(music only)* — delete albums with zero tracks, then artists
   with zero albums/tracks (`cleanupEmptyAlbums`).

**Matching is a separate job from scanning.** Scanners never call external APIs;
they only parse filenames/tags and probe streams. Matchers
(`RunMusicMatch` / `RunTVMatch`) run later and write match decisions.

---

## 3. Music

### Path & ownership
- **File row**: `music_tracks`. Holds `abs_path`, `mime_type`,
  `file_size_bytes`, `mtime_unix`, `checksum_sha256`, plus tag-derived
  `title`/`track_no`/`disc_no` and FKs to album/artist.
- **Hierarchy**: `music_artists` → `music_albums` → `music_tracks`.
  Match identity (`musicbrainz_id`, `match_status`, `match_confidence`,
  `art_path`, `art_checked_at`) lives on the **album/artist** rows, **not** the
  track.

### Identity keys (what makes "the same" thing)
- Track: `UNIQUE(library_id, abs_path)`.
- Album: `UNIQUE(library_id, artist_id, title, year)` — **re-derived from tags**.
- Artist: `UNIQUE(library_id, name)` — **re-derived from tags**.
- `music_albums.year` is the **tag's** year and nothing else writes it. A matched
  release's first-release year lives in `release_year`, which readers use when
  `year` is 0 (`albumYearSQL` in `internal/web`); copying it into `year` would make
  the next read of an untagged file start a second album.

### Scan logic (`internal/scan/scanner.go`)
- `ScanMusic` → walk → `ScanFile` per file → `finalizeCompilations` →
  `relinkMovedTracks` → `pruneMissingTracks` → `cleanupEmptyAlbums`.
- `ScanFile` reads tags (`music.ReadTrackMeta`), `ensureArtist` /`ensureAlbum`
  (conflict-update touches only `album_artist_id`/`is_compilation` — it **never**
  overwrites curated album fields), then upserts the track.
- A file whose tags name **neither artist nor album** (an MP3 with no tag at all
  included; one with no MPEG audio in it is refused) is filed by its path
  (`fillFromPath`, `internal/scan/pathmeta.go`), after the walk's other files:
  the album most of its folder is on, else the folder as album and the folder
  above as artist. A folder holding 3+ acts' tagged music is nobody's name, and
  a lone folder is an artist only if the library has one of that name; what is
  not established stays Unknown Artist, which is never matched or tidied.
- An inferred compilation exists only in the DB, so re-reading one of its files
  splits it off. `rejoinCompilations` (`internal/scan/rejoin.go`) puts it back
  when title and year still agree, no one act then holds more than half, and
  neither the file nor the compilation's own tags say otherwise. Only the tag
  editors (`ScanRetagged`) skip this: an album artist typed there stands.
- Plays follow their track: `followPlays` re-points `play_history` before any
  empty album or artist row is deleted (both references are ON DELETE CASCADE).
- `finalizeCompilations` infers a compilation only when **no single track-artist
  holds a strict majority** of the album's tracks (so a mis-tagged single-artist
  album with an outlier track is *not* promoted to "Various Artists"). It judges
  **clusters**, not single rows (v0.87.3): a compilation whose tracks each carry
  their own album-artist tag is one album row per artist, each holding one track
  artist, so every non-compilation row with the same title and year whose tracks
  share a folder (`albumDirKey`, disc folders folded) is judged together and the
  pieces are merged into one Various Artists album, `play_history.album_id`
  re-pointed first (it cascades on delete). A track's folder is the one it sat in
  **before Hespera's Tidy names moved it** (its first `organize_moves.old_path`),
  so a tidy that scattered the pieces does not keep them apart. "Unknown Album"
  never groups, and existing compilations never join a cluster. Merged-away rows
  lose their own match and art; the files are not moved. The step is
  **collision-safe**: when a `(Various Artists, title, year)` album already
  exists it merges into it (or drops it if it's an empty orphan, preserving the
  candidate's match/art) instead of a blind reparent that would hit the
  `UNIQUE(library_id, artist_id, title, year)` constraint and abort the scan.
- Per-track tag edits (`/music/track/edit`, the **Edit** button on each track
  row) write the file's tags via `WriteTrackTags` then `ScanFiles`, so a track
  whose Album/Album Artist/Year changed is re-derived onto a different album row
  and its old album is GC'd if it empties — same tag-is-truth path as a rescan.
- `resolveTrackChecksum` reuses the stored SHA-256 when size+mtime are unchanged;
  otherwise re-hashes file contents.

### Match logic (`internal/match`)
- `RunMusicMatch` = enrich artists → match `''`/`unmatched` albums →
  `refetchMissingArt` (cover-art-only third pass for already-`matched` albums
  lacking `art_path`, gated by a 30-day `art_checked_at` TTL). Between the last
  two, `fillReleaseYears` fills `release_year` for matched albums with neither
  year, 50 release groups to a request (`release_year_checked_at`, 30 days).
  Unmatch, rematch, reject and reassign clear it with the match.
- A match renames the album to MusicBrainz's title, except when the tagged title
  carries a disc marker (`[Disc 1]`) or another album of that artist and year
  already has the title: then the tagged title stays and the match is still
  recorded.
- Threshold `matchThreshold = 80`. Art writers are **empty-only-guarded**, so a
  manual cover survives rescan/rematch.

### Move/rename behavior
- A move = old row pruned + new row inserted. Tag-derived album/artist grouping
  **re-attaches automatically** (same tags → same album row, which is never
  emptied because the new track is inserted before cleanup).
- **Irreplaceable on move**: `play_history` (FK `track_id`, cascade-deleted).
- **Re-derivable**: `lyrics_cache` (FK `track_id`; re-fetched from LRCLIB on next
  request — only the saved round-trip / negative-cache is lost).
- **Mitigation** (`relinkMovedTracks`): on a 1:1 content-signature match
  `(file_size_bytes, checksum_sha256)`, re-points `play_history` + `lyrics_cache`
  + `playlist_tracks` (playlist membership survives a move)
  to the new track before prune. Empty checksum never matches.

### Derived artifacts
- Album/artist art under `DataDir/thumbs/music`, referenced by `art_path`.
  The small copies the Roku app is sent (`?size=tv`, every `/art/` picture) are
  under `DataDir/cache/tv-art`: made on demand, keyed by the original's path,
  date and size, capped at 512 MB, and safe to delete. The browser's rows and
  grids ask for `?size=card`, from `DataDir/cache/art-cards`: same key, made by
  the `art_cards` job for everything in `thumbs/{music,tv,movies}`, dropped by
  it when the original goes, and safe to delete.
  - Embedded art filename: `sha1("lib=<id> artist=<id> album=<id>")`.
  - Cover Art Archive filename: `sha1("caa-" + releaseGroupID)`.
  - Manual upload (`POST /music/album/art`): **album-id-keyed**, survives rescan.
- `lyrics_cache` (DB) keyed by `(track_id, provider_key)`; caches hits **and**
  misses.
- **Loudness measurements** (`music_tracks.loudness_lufs`, `loudness_tp`) —
  integrated loudness and true peak, both from the one `music_loudness` ffmpeg
  pass chained after a music scan. Derived purely from the bytes, so the scanner
  **resets both to 0 on a size/mtime change** and the job re-measures. `0` is the
  "not yet analyzed" sentinel in each (the analyzer nudges a real `0.0` reading to
  `-0.01`, which matters for the true peak — a brickwalled master genuinely
  measures `0.00` dBTP, and above it). A row carrying a loudness but **no** true
  peak is the one-shot backfill of rows measured before that column existed —
  but only if the track is **quieter than the leveling target**
  (`music.NeedsTruePeak`): the peak is read only to cap a *boost*, so a louder
  track, which is only ever attenuated, keeps `loudness_tp=0` **forever by
  design** and behaves identically (an unmeasured peak already means "attenuate,
  never boost"). Do not read a `0` peak on a loud track as missing data. Nothing
  here is user-editable and nothing is lost on a move (the relink carries the
  row); playback leveling reads both.

### Discovery caches (NOT a source of truth)
The **Top 100** card on the Playlists page (`/music/playlists`) owns no media
data — it surfaces chart facts and plays them from YouTube:
- **No tables.** The per-year "everything that charted that year" list is
  derived at view time from the runtime-fetched `internal/billboard` weekly grid
  (factual chart data, read-only) via `billboard.YearChart`. Nothing is
  persisted. (The retired week-by-week "Rediscover a Year" page and its
  `year_journeys`/`year_journey_items` build cache were dropped by a migration;
  the old `itunes_art` cover cache and `internal/itunes` package were removed
  with it — the orphaned `itunes_art` table is harmless leftover schema.)
- `youtube_lookups` (`query_key` PK) — caches song→YouTube videoId resolutions
  (hits and misses) for Top-100 playback (popout iframe + in-app). Pure cache.

These reconcile *onto* the library; the library never reads from or depends on
them.

---

## 4. TV

### Path & ownership
- **File row**: `tv_series_files`. Holds `abs_path`, `container`,
  `file_size_bytes`, `mtime_unix`, and probed `stream_info_json` (a marshaled
  `video.ProbeResult`). **No checksum column.**
- **Identity**: `tv_series_identities`, **1:1** with a file (PK `file_id`,
  `ON DELETE CASCADE`). Holds `status` (`matched`/`unmatched`/`skipped`),
  `provider` (`tmdb`, or `local` for a kept local show), `series_id` (TMDB id
  as text, or `local-<n>`), `season_number`,
  `episode_numbers_csv`, `match_confidence`, `match_method`, `guessed_title`,
  `air_date`, and `year` (release year taken from the show **folder**, e.g.
  `Doctor Who (2023)` — 0 if none; the matcher groups by `(title, year)` and
  prefers the candidate whose first-air year matches, disambiguating reboots).
- **No relational series/season/episode model** — show/season/episode metadata
  is JSON blobs in `tv_series_metadata_cache`, keyed by `entity_key` strings
  (e.g. `show:123:season:1:episode:4`), survives file churn.
- **`releases`** (home's Recently released row) is **derived and disposable**:
  every dated episode of an owned TMDB show and every dated film of an owned
  film's collection, copied from the two metadata caches and rebuilt per owner
  by the daily `release_sweep` (and by a show's schedule refresh). It holds no
  ownership — that is checked against the files when the row is read — so
  dropping the table loses nothing; the next sweep refills it.

### Scan logic (`internal/tvscan/scanner.go`)
- `ScanTV` → walk → `upsertTVFile` (+ `upsertIdentity`) per file →
  `relinkMovedFiles` → `pruneMissingFiles`.
- `IdentifyFile` (`identify.go`) is **pure filename/folder parsing** (no I/O):
  SxE / N×M / folder-authoritative title / air-date. It runs on every scan,
  including unchanged files, so improved parsing reconverges identities.
- `upsertIdentity` guard: `ON CONFLICT(file_id) DO UPDATE ... WHERE status NOT IN
  ('matched','skipped')` — a re-scan of the **same path** never clobbers a
  confirmed match or a user skip. (This guard does **not** help a move, which is
  a *different* path and thus a new row.)

### Match logic (`internal/tmdb/matcher.go`)
- `RunTVMatch` processes `status='unmatched'` rows with a non-empty
  `guessed_title`, derives the match from the **filename-parsed** title/season/
  episode, accepts at score ≥ 0.80, writes the result back to
  `tv_series_identities`, and caches TMDB JSON + downloads art.
- **Auto-matches are re-derivable**: a moved/renamed file whose new name still
  parses to the same title/SxE is **re-matched automatically on the next match
  run**, using cached TMDB metadata (cache survives — it is keyed by
  `entity_key`/`tmdb_series_id`, not `file_id`).

### Manual state (NOT re-derivable)
- `tvMatchApprove` → `status='matched', match_method='manual'` with a
  user-chosen TMDB id (`internal/web/handlers_tv.go`).
- `tvMatchSkip` → `status='skipped'`.
- `tvSeriesFixPOST` (Fix match on the show page) → every `matched` TMDB row of one
  `series_id` moved to the user-chosen id, `match_method='manual'`
  (`internal/web/handlers_tv_fix.go`); keyed on the series, never the guessed title.
- `tvMatchKeep` ("Keep as a local show", `tvscan.KeepLocal`) → `status='matched',
  provider='local', series_id='local-<n>'`, `guessed_title` = the show's name; files
  with no parsed episode get `match_method='local_order'` and are renumbered in
  file-name order on every later keep into the same show. Rescan and relink
  preserve it like any match. TV → Free shows makes
  the same rows without the review page: each downloaded lecture or film is
  `tvscan.ScanFile`d and kept under the course title or "Prelinger Archives"
  (`internal/web/handlers_tv_free.go`, `handlers_tv_courses.go`; the course
  sources are MIT OpenCourseWare and the fixed lists in
  `internal/opencourses`).
- These are one-time POSTs keyed on `lower(guessed_title)`, **not persisted as
  rules** — a brand-new post-move row does not inherit them.

### Move/rename behavior
- A move = old row pruned + new row inserted (fresh `unmatched`), cascade-
  deleting the old identity + progress.
- **Auto-recovers**: an auto-derived match (next `RunTVMatch`), *if* the new
  filename (and, for directory-derived titles, the surrounding `Show/Season NN/`
  structure) still parses identically.
- **Irreplaceable on move**: `tv_playback_progress` (resume/watched), **manual
  TMDB corrections**, **manual skips**.
- **Mitigation** (`relinkMovedFiles` → `transferFileState`): on a 1:1
  content-signature match `(file_size_bytes, mtime_unix)` — which a plain `mv`
  preserves — copies the `matched`/`skipped` identity + `tv_playback_progress`
  to the new row before prune. An `unmatched` identity is left to re-derive. An
  mtime-rewriting move (`cp`, some sync tools) falls back to prune-and-recreate.
- **Per-show audio/subtitle choice** (`tv_series_track_prefs`, v0.87.5) is keyed
  by **series id**, not by file, so it survives a move, a rescan and a file
  being replaced; the language and track name are copied from the probe when
  the viewer picks, and matched against each episode's own tracks when it
  starts. **Fix match moves it** with the files, in the same transaction (a
  show that already has its own choice keeps it). Deleting a show, or its last
  episode, in Hespera **removes it**; a file that vanishes from disk does not, so
  a re-downloaded or upgraded show starts with the choice again.

### Derived artifacts
- `tv_series_art` (`art_path`) keyed by
  `(art_type, tmdb_series_id, season_number, episode_number)`; files under
  `DataDir/thumbs/tv` with semantic names (`show_<id>_poster.jpg`,
  `show_<id>_season_<n>_poster.jpg`). Tied to files indirectly via
  `tv_series_identities.series_id`. A **free show's local show** (TV → Free
  shows) gets one `series_poster` row keyed by its text id (`local-<n>` in
  the integer column, kept as text, so it never equals a TMDB id): the archive
  item's picture (`iarchive.Client.Cover`, MIT and Yale courses; the
  `prelinger` collection's picture for the shared Prelinger show; CS50 and
  Stanford have none), fetched once at add, byte-sniffed jpeg/png/webp,
  `local-<n>_poster.<ext>` under `thumbs/tv`, **empty-only** — an existing
  row is never refetched or replaced. A hand-kept local show has no row and
  shows the placeholder. `KeepLocal` deletes any art rows for an id it
  mints new, since an id is reused once its last show is gone.
- Episode screen-capture thumbnails: `tv_series_files.thumb_path`
  (`''` pending — reset when the file's bytes change, `'unavailable'` = grab
  failed, else the path; a transient gate-acquire failure (`video.ErrBusy`)
  never writes the sentinel). Generated by the `tv_thumb` job (chained after
  `tv_probe`) as one frame grab per episode file — at 25% of the stored
  duration (else 120s), with a fingerprint-detected intro as a **floor**: the
  point is pushed to intro-end+30s only when it would land inside/near the
  intro (never anchored at the intro's end — the fingerprint end undershoots
  the visuals and anchoring put title cards in the thumbs), and a
  fall-toward-start ladder for short files. Files are
  id-keyed `ep_<fileid>.webp` under **`DataDir/thumbs/episodes`** —
  deliberately not `thumbs/tv`, which thumbgc sweeps against
  `tv_series_art`/`people` references. Deleted by the scanner's prune pass and
  by `librariesDelete` (no scan runs after a library delete); extras are
  excluded (`is_extra=0`). A lossless container repair does NOT reset the
  thumb — the remux preserves the video bits, so the grabbed frame is
  identical.
- HLS transcode cache under `DataDir/cache/tv-hls` — **not in the DB**; a
  content-addressed disk cache keyed by `sha256("<src>|<mtimeNano>|<size>|
  <maxHeight>")`, size/age-pruned independently. Editing the source orphans the
  old cache dir naturally.

---

## 5. Move/rename resilience (cross-cutting)

Because identity is path-only, a move/rename would otherwise prune-and-recreate
and drop per-file state the *file* itself doesn't carry. Each scanner runs a
**move-relink pass before prune**:

1. Partition the library's rows into **orphans** (path now missing on disk) and
   **survivors** (path present).
2. For each orphan, find survivors sharing its **content signature**.
3. Transfer the irreplaceable state **only when exactly one orphan and exactly
   one survivor share that signature** (strict 1:1 — ambiguous → no transfer, so
   duplicate-content files are never mis-linked).
4. Prune then deletes the orphan; the transferred state lives on the survivor.

| | Signature | Transfers |
|---|---|---|
| Music (`relinkMovedTracks`) | `(file_size_bytes, checksum_sha256)` | `play_history`, `lyrics_cache`, `playlist_tracks` |
| TV (`relinkMovedFiles` / `transferFileState`) | `(file_size_bytes, mtime_unix)` | `matched`/`skipped` `tv_series_identities`, `tv_playback_progress` |

**Moves between libraries** are outside every scanner's reach (relink pairs rows
within one library). The one that exists — the v0.68.0 boot move of the free
collections' old folders into Free Resources (`internal/web/open_media.go`,
`moveToOpenMedia`) — therefore renames each file itself and **updates its row in
place** (same id, new `library_id` + `abs_path`), so every per-file state keyed
by the row id stays: progress, identities and local shows, skip segments, a
book's chosen cover. It defers when a library folder is missing or empty, never
overwrites, and runs once (marker `open_media_moved`). Derived caches keyed by
path (HLS segments, trickplay sprites) regenerate under the new path; the old
ones age out through their usual sweeps.

**Tidy names** (`internal/web/organize.go`, v0.86.0) is the second mover that
needs no relink: it renames a matched file (and its same-stem sidecars,
trickplay sprites re-keyed, and a folder's leftovers when all its media went to
one place) and **updates the row's `abs_path` in the same step**, putting the
file back if the update fails. Row ids never change, so nothing is
transferred. Every move is logged in `organize_moves` (batch = job id) for
`hescli organize undo`. The music fill writes a title/track tag only where the
file has none, then `ScanFiles` refreshes the same row (album identity —
title, album artist, year — is never written, so no album is re-parented).

**Known residual gap**: a TV move that rewrites `mtime` (`cp`, some sync tools)
is not detected → falls back to prune-and-recreate (auto-match re-derives, but
progress + manual state are lost). If mtime-rewriting reorganizes become common,
add a partial-hash (head+tail) signature column. See `pending.md`.

---

## 6. Movies

Movies are implemented end to end, mirroring TV with a flatter (no season/
episode) shape. Owners per concern:

- **File row** → `movie_files` (`UNIQUE(library_id, abs_path)`). Change signal =
  `(file_size_bytes, mtime_unix)` — **no content checksum** (no hashing of
  multi-GB video, like TV).
- **Match/identity** → stored **inline on `movie_files`** (`tmdb_id`,
  `match_status` ∈ `''`/`unmatched`/`matched`/`skipped`, `match_confidence`,
  `match_source`, `matched_at`), not a separate identities table. The scanner
  parses `guessed_title`/`year` from the path; the matcher owns the rest.
- **Match cache** → `movie_metadata_cache` (key `movie:%d`, single-column PK).
  **Artwork** → `movie_art` (`UNIQUE(tmdb_movie_id, art_type)`, types
  `poster`/`backdrop`; files in `thumbs/movies`). **Cast** → shared
  `people`+`credits` (`credits.media_type='movie'`); actor profile images live in
  the shared `thumbs/tv` dir, not `thumbs/movies`. **Playback/resume** →
  `movie_playback_progress` (PK `file_id`). **Audio/subtitle choice** →
  `movie_track_prefs` (PK `file_id`, v0.88.6): the film's own pick, applied on
  its next unpinned start the way a show's is.
- **Scanner** = `internal/moviescan` (`ScanMovies`): a strict simplification of
  `tvscan` — same walk/probe/junk-skip (reuses `tvscan.IsJunkFile`/
  `IsJunkDirName`)/pathguard/relink/prune, minus the SxE cascade. Identity is a
  Title+Year parser (`ParseMovie`). Single-table upsert; the match columns are
  never written by the scanner.
- **Matcher** = `tmdb.RunMovieMatch` (`NewMovieMatcher`): groups unmatched files
  by `(title, year)`, `SearchMovie` → `pickBestMovie` (title similarity adjusted
  by release-**year** agreement — the disambiguator films need) → caches metadata,
  downloads poster+backdrop, `FetchMovieCast`, writes the inline match identity.
- **Move-relink** = built in from the start on the §5 pattern: signature
  `(file_size_bytes, mtime_unix)`, transfers the inline match columns +
  `movie_playback_progress` (only `matched`/`skipped`; `unmatched` re-derives from
  the new filename) + `movie_track_prefs` (a choice the new row already has is
  kept), strictly 1:1.

What survives rescan/rematch/move/delete follows the §7 rules: the match columns,
`movie_playback_progress` and `movie_track_prefs` are `file_id`-keyed and lost
on prune (and on a Hespera delete, by cascade) **unless** the relink transfers
them, so a replaced copy of a film starts from the Settings defaults; `movie_art` is the thumbgc reference set for `thumbs/movies`.

---

## 6a. Media integrity / auto-repair (the one writer into MEDIA_ROOT)

`internal/integrity` is the **single exception** to "Hespera reconciles *toward*
disk, it does not mutate it." It detects and (for the losslessly-fixable kind)
repairs corrupt **video (TV + movies) and music** files in place:

- **Detection is a separate job, never in the scanner.** Scanners stay
  read-only (§0). A cheap check (`integrity_check`) is *chained after* a
  tv/movie scan and only visits files whose `integrity_status=''`; it examines
  **container** integrity (`-c copy -f null`, no decode → auto-repaired) **and
  audio** integrity (an `AudioGaps` packet scan → missing audio flagged). So new
  media is examined for both automatically on scan; only the expensive video
  full-decode is left to the opt-in deep tier. A deep check (`integrity_deep`, opt-in
  "Check integrity" button) examines **both streams** — a full decode for
  **video bitstream** corruption plus an **audio packet-gap scan** for **missing
  audio** — and flags either (data loss is unrepairable; the transcode
  silence-fills audio gaps for playback but the file stays damaged).
- **Repair = remux → verify → atomic replace.** A container-corrupt file is
  stream-copy remuxed (`ffmpeg -c copy`, lossless) to a same-directory hidden
  temp, verified (same stream count + duration within ±2s + a clean re-check),
  then **atomically renamed over the original**. A good original is never lost:
  the overwrite only happens for a verified-strictly-better remux; any failure
  discards the temp. If the original's size, mtime or inode changed during
  the remux (a downloader replaced it), the temp is discarded and the file is
  `flagged` rather than overwritten; the temp and its directory are fsynced
  before the rename. Gated by the `integrity_autorepair` app-setting
  (default on) — off = detect/flag only, zero media writes.
- **After a repair, the file's derived facts are updated on the row** in the
  same step (`refreshAfterReplace`), so the scanner's change-detection fast-path
  (§2) doesn't see a spurious change and the DB stays consistent with disk —
  **table-aware**: video updates `(size, mtime, stream_info_json)`; **music
  recomputes `checksum_sha256`** (+ size, mtime), since the remux changed the
  bytes and a stale checksum would break a later move's relink (§5). Music also
  runs the full **decode** in the cheap scan-time tier (cheap for small audio
  files), so MP3 bitstream corruption — which never shows in the container — is
  flagged automatically on scan. The path
  is unchanged, so identity (`UNIQUE(library_id, abs_path)`) and all `file_id`-
  keyed state survive — no move-relink involved.
- **Per-file status** lives on `{tv_series_files, movie_files}.integrity_status`
  (`''` unchecked / `ok` / `repaired` / `flagged`), reset to `''` by the scanner
  upsert when size or mtime change (so a changed file is re-examined).
  `flagged` = unrepairable **bitstream** damage (data loss) or a remux that
  couldn't be safely applied.

## 6b. Local extras (bonus content)

Files inside a title's nested extras directory (`Extras`, `Featurettes`,
`Trailers`, `Behind The Scenes`, `Deleted Scenes`, `Interviews`, `Shorts` —
`tvscan.extrasDirs`; `Sample`/`Samples` stay junk-skipped) are ingested as
**playable extras**, not episodes/movies:

- **Ownership of the classification**: the **scanner** (`tvscan.ClassifyExtra`,
  shared by moviescan). Rows live in the normal file tables with `is_extra=1`,
  a filename-derived `extra_title`, and a dir-derived `extra_category`. Same
  nesting rule as junk dirs: only a *nested* extras dir counts — a top-level
  `Extras/` under the library root is a real title. On a per-series scoped scan
  the walked root IS the show folder, so a first-level `Extras/` counts there.
- **No metadata identity, ever.** TV extras keep the blank placeholder
  `tv_series_identities` row (`guessed_title=''` keeps them out of the matcher,
  review backlog, and needs-matching banner); movie extras keep
  `guessed_title=''`/`match_status=''`. Post-walk passes
  (`resetExtraIdentities`/`resetExtraMatches`) blank any stale identity/match on
  rows that predate their dir being recognized as extras. Because every browse/
  count/CW/search/stats query gates on `matched`, extras are invisible to all of
  them by construction.
- **Owning title is path-derived at render time** (`tvscan.ExtrasOwnerDir` — the
  folder containing the extras dir, season dirs roll up to the show folder), not
  stored — nothing goes stale on rematch/unmatch/move. The series/movie detail
  pages list extras under the title's folder(s); the players resolve the owner
  the same way for the heading + back link.
- **Participation**: probe + playback progress/resume **in** (both `file_id`-
  keyed, no changes needed); trickplay + integrity **out** (`is_extra=0` in
  their candidate queries — extras aren't title content for the corrupt pills,
  and sprites aren't worth ~15s/file); relink transfers progress like any file.

## 7. Rules for anyone touching media data

- **Never treat the DB as authoritative for existence.** If you need "what media
  exists," it derives from disk; the DB row may be stale until the next scan.
- **Route reads through the file row's identity** (`library_id, abs_path` for the
  file; the album/artist/identity rows for match data). Do not invent a parallel
  lookup that can drift from the canonical tables.
- **Preserve the empty-only-guard on art writers** — manual art (`art_path` set
  by album upload, or by the artist image picker `POST /music/artist/art` —
  provider pick or upload) must survive rescan/rematch; those writers set
  `art_path` unconditionally so the user's choice sticks.
- **Respect the `upsertIdentity` status guard** — a rescan must not clobber a
  `matched` or `skipped` TV identity.
- **Anything keyed by `file_id` / `track_id` is lost on prune** unless the
  move-relink pass transfers it. If you add new per-file user state, decide
  whether it belongs in the relink transfer (§5) and add it there.
- **Matchers may call external APIs and write match decisions; scanners may not.**
  Keep that separation — scanners are filename/tag/probe only.
- **Derived artifacts live under `DataDir`, never in `MediaRoot`.** Key them so
  they can be regenerated and so a source change orphans the stale artifact.

---

## Keeping this in sync

This doc is the human-facing companion to the code; the code is the ground truth.
When you change scan/match/prune/relink logic, the schema of any table in §1, or
the move/derived-artifact behavior, **update this doc in the same commit**.
Citations here use file + function names (stable) rather than line numbers
(which drift) — keep them that way.

## 7. Photos

### Path & ownership
- One row per file in `photos` (`UNIQUE(library_id, abs_path)`), `kind` = `photo` | `video`. **No matching and no external metadata** — a photos row carries only facts derived from the file itself, so *everything* re-derives on rescan except playback progress.
- `taken_at` + `taken_source`: capture timestamp cascade — JPEG/TIFF EXIF `DateTimeOriginal`/`Digitized`/`DateTime` (`exif`) → clip container `creation_time` (`probe`) → file mtime (`mtime`). Naive local wall-clock; a video's UTC creation_time converts to local so one clock orders the By Date view.
- `dir_rel` (parent dir relative to the library root) drives the Folders grouping — path-derived at scan, never stored ownership that can go stale.
- `orientation` (EXIF 1-8) feeds thumbnail/rendition transposes; ffmpeg does not auto-apply EXIF orientation to still images. A HEIC keeps `orientation` 0: its turn is the file's own `irot`/`imir`, read when the thumbnail is made (`video/heif.go`).
- **Free Resources → Museum art** is a `home_media` library with `libraries.collection='art'` (`Free Resources/Museum Art`). Every Photos loader filters on `libraries.collection` through `photoFilters.Coll` (`''` = the household's own), so its rows never appear on `/photos` and the viewer/clip player take `Coll` from the row's own library — prev/next never cross between the two. A work's file name ends in ` [aic-<id>]`/` [met-<id>]`; the credit line (title/artist/date) lives in **`art_works`** keyed `(source, source_id)`, written by the add and joined to a row through that tag (`museums.KeyInName`). Losing the row loses only the caption; rescan re-derives everything else. The add ingests its file through `photoscan.ScanFile` (one file, same facts as the walk), then queues the library scan for the thumbnail.

### Scan logic (`internal/photoscan/scanner.go`)
- Walk skips dot-dirs, dot-files (AppleDouble `._*`), and `@eaDir`. Ext whitelist: images per `IsImageExt`, clips per `video.IsVideoExt` + `.mts`/`.mpg`/`.mpeg`/`.3gp`.
- Unchanged (size+mtime) = pure skip (taken_at/orientation derive from bytes that didn't change). Changed bytes reset `thumb_path` to `''` so the chained `photo_thumb` job regenerates.
- Clips probe at scan (`stream_info_json`); `photo_probe` (chained) backfills failures and can late-recover `taken_at` from creation_time when the scan fell back to mtime.

### Manual state (NOT re-derivable)
- `photo_playback_progress` (clip resume) — the only user state. Move-relink transfers it on the `(file_size_bytes, mtime_unix)` signature, strictly 1:1, before prune.

### Derived artifacts
- Grid thumbnails: `DataDir/thumbs/photos/photo_<id>.webp` (480px, `photo_thumb` job, missing-only). `thumb_path` states: `''` pending, `unavailable` = generation failed (e.g. HEIC on ffmpeg <7 — grid placeholder, retried when bytes change **or the installed ffmpeg does**: `app_settings` `photo_thumbs:<library id>` = `<thumbMaker> <ffmpeg version>` they were made with, checked by the thumb job; raising `thumbMaker` redoes every HEIC and every turned picture once), else the file path. A transient ffmpeg-gate acquire failure (`video.ErrBusy`) is **not** a generation failure — the row stays `''` and the next `photo_thumb` run retries it.
- Display renditions: `photo_<id>_full.webp` (2048px) for formats a browser can't decode (HEIC/TIFF) — **pre-generated by the `photo_thumb` job** so the viewer's first look is a cache hit, with a lazy on-first-view backfill (`EnsureRendition`, singleflighted per id so concurrent viewers share one encode); browser-displayable formats serve the original. When a file's bytes change in place the scanner deletes the cached rendition (the thumb regenerates via `thumb_path=''`; the rendition has no column to reset).
- Both are id-keyed and deleted by the prune pass when their row goes; a moved file's thumbs regenerate under the surviving row's id rather than transfer. **Deleting a photos library** reaps every row's thumb + rendition files in the same request (`librariesDelete`) — no scan can run afterward to prune them, and thumbgc doesn't cover `thumbs/photos`.

---

## 8. Books

### Path & ownership
- One row per file in `books` (`UNIQUE(library_id, abs_path)`), `format` = `epub` | `cbz` | `cbr` | `pdf` (readable; a comic's zip-or-RAR is read from its bytes, not its extension) | `mobi`/`azw`/`azw3`/`fb2` (Tier 2: listed, not readable) | `''` (recognized extension but unparseable — corrupt Tier-1). **No matching and no external metadata** — everything on the row is embedded (EPUB OPF title/creator, PDF Info dict) or filename-derived (underscores read as spaces), so *everything* re-derives on rescan except reading progress.
- Books → Free books, Sheet music and Comics only **write files** into a Books library (`Project Gutenberg/…`, `Sheet Music/…`, `Comics/…`) and scan them with `bookscan.ScanFile` — including files the user downloaded in their own browser, picked up from the Downloads folder (`internal/incoming`) or uploaded; the rows they produce are ordinary `books` rows with nothing on them about where the file came from. A sheet-music PDF's title is LilyPond's UTF-16 Info string, read through PDF octal escapes.
- `page_count` = spine items (EPUB) / image pages (CBZ/CBR) / the page tree's `/Count` (PDF, read by following the file's own xref chain — `bookscan.PDFMeta`, which finds the Info dict the same way); 0 = unknown (Tier 2, or a PDF whose structure can't be followed).
- The reader re-parses the archive on open (spine/page list is **not** stored) — books are small and a zip central-directory read is milliseconds, so there is no stored reading-order blob to go stale.

### Scan logic (`internal/bookscan/scanner.go`)
- Walk skips dot-dirs, dot-files, and `@eaDir`. Unchanged (size+mtime) = pure skip — except a PDF row with `page_count=0` (stored before the count was read), which re-probes **only** the count and writes only `page_count` (title/author/thumb untouched, so a title set after the scan survives); changed bytes re-parse and reset `thumb_path` to `''` so the chained `book_thumb` job regenerates the cover.
- A corrupt Tier-1 file degrades to `format=''` (listed with a generic cover, no Read button) and **never fails the scan**.
- Scan chain: `book_scan` → `book_thumb`. No probe/match/integrity/loudness — books never touch ffmpeg outside the cover thumb.

### Manual state (NOT re-derivable)
- `book_reading_progress` (PK `book_id`): `spine_index` + `scroll_fraction` + earn-only `completed` (upsert `MAX(completed, excluded.completed)` — the reader reports completion only when a session actually reached the end). Move-relink transfers it on the `(file_size_bytes, mtime_unix)` signature, strictly 1:1, before prune.
- Caveat: `spine_index` is positional — if a *changed* EPUB reorders its spine, the stored index points at a different chapter (accepted; the byte-change also resets the cover, and progress positions are only meaningful against the bytes they were read from).

### Derived artifacts
- Cover thumbnails: `DataDir/thumbs/books/book_<id>.webp` (480px, `book_thumb` job, missing-only) — the EPUB cover entry / CBZ or CBR first page extracted to a temp file and encoded via `video.PhotoThumb`. `thumb_path` states mirror photos: `''` pending, `unavailable` = no extractable cover (PDF/Tier-2 — no pure-Go rasterizer) or a real decode failure, else the path; `video.ErrBusy` leaves `''` for retry.
- Id-keyed and deleted by prune when the row goes; a moved file's cover regenerates under the surviving row's id. **Deleting a books library** reaps every cover in the same request (`librariesDelete`); thumbgc doesn't cover `thumbs/books`.
- **Deleting one book** (`POST /books/delete`) removes the FILE from the library folder, its row (reading progress cascades) and its cover in the same request, and folders the file left empty up to the library root. It is the one place Hespera deletes a media file the user put there; a refused delete (path outside the row's library root, not a regular file, permissions) changes nothing.

---

## 9. Audiobooks

### Path & ownership
- One row per file in `audiobooks` (`UNIQUE(library_id, abs_path)`). **No matching and no external metadata** — identity comes from container tags (m4b convention: `album` = book title — the `title` tag often names a chapter — and `artist` = author), falling back to the filename (underscores read as spaces). Everything re-derives on rescan except playback progress.
- `stream_info_json` (the full `video.Probe` result) is the playback session's input, exactly as for `tv_series_files`/`movie_files`: codecs decide direct-play vs audio remux, `chapters` become the session's chapter marks, `duration_seconds`/`chapter_count` are denormalized for the grid.
- Any audio file in an audiobooks library is an audiobook (the library type marks intent); multi-file folder grouping (a directory of per-chapter mp3s = one book) is Tier 2 — each file lists as its own row until then.

### Scan logic (`internal/audiobookscan/scanner.go`)
- Walk skips dot-dirs/dot-files + `@eaDir`. Unchanged (size+mtime) = pure skip; changed bytes re-probe/re-tag and reset `thumb_path` to `''`.
- A probe failure stores `'{}'` and never fails the scan — the chained `audiobook_probe` (reprobe twin) backfills `stream_info_json` + duration + chapters.
- Chain: `audiobook_scan` → `audiobook_probe` → `audiobook_thumb`.

### Manual state (NOT re-derivable)
- `audiobook_playback_progress` (PK `file_id`): position/duration/earn-only `completed` — the tv/movie/photo playback-progress twin (same client beacons, same `MAX(completed)` upsert, same `resumePosition` end-guard). Move-relink transfers it on `(file_size_bytes, mtime_unix)`, strictly 1:1, before prune.

### Derived artifacts
- Cover thumbnails: `DataDir/thumbs/audiobooks/audiobook_<id>.webp` (480px, `audiobook_thumb`, missing-only) — the attached-pic stream via `video.ExtractCoverArt` → `video.PhotoThumb`. `thumb_path` tri-state as photos (`''` pending / `unavailable` no-cover-or-failed / path); `video.ErrBusy` leaves `''` for retry.
- Id-keyed; prune and `librariesDelete` reap them; thumbgc doesn't cover `thumbs/audiobooks`.
