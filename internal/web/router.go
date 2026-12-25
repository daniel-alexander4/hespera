package web

import (
	"net/http"
)

func (h *Handler) Router() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", h.home)
	mux.HandleFunc("/healthz", h.healthz)
	mux.HandleFunc("/shutdown", h.shutdown)
	mux.HandleFunc("/poweroff", h.poweroff)
	mux.HandleFunc("/display/scale", h.displayScale)
	mux.HandleFunc("/display/screens", h.displayScreens)
	mux.HandleFunc("/display/modes", h.displayModes)
	mux.HandleFunc("/display/mode", h.displayModeApply)
	mux.HandleFunc("/display/mode/confirm", h.displayModeConfirm)
	mux.HandleFunc("/update/check", h.updateCheck)
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, h.staticFS, "hespera-favicon.ico")
	})

	// Global search (the "/" jump-to palette)
	mux.HandleFunc("/search", h.searchAPI)

	// Libraries
	mux.HandleFunc("/libraries", h.libraries)
	mux.HandleFunc("/libraries/new", h.librariesNew)
	mux.HandleFunc("/libraries/media-root", h.librariesMediaRoot)
	mux.HandleFunc("/libraries/scan", h.librariesScan)
	mux.HandleFunc("/libraries/integrity-deep", h.librariesIntegrityDeep)
	mux.HandleFunc("/libraries/integrity-report", h.librariesIntegrityReport)
	mux.HandleFunc("/libraries/jobs-status", h.librariesJobsStatus)
	mux.HandleFunc("/libraries/delete", h.librariesDelete)

	// Music browse
	mux.HandleFunc("/music", h.musicHome)
	mux.HandleFunc("/music/artist/", h.musicArtistAlbums)
	mux.HandleFunc("/music/artist/external", h.musicArtistExternal)
	mux.HandleFunc("/music/artist/disambiguate", h.musicArtistDisambiguate)
	mux.HandleFunc("/music/artist/art", h.musicArtistArt)
	mux.HandleFunc("/music/albums", h.musicAlbums)
	mux.HandleFunc("/music/album/", h.musicAlbumTracks)
	mux.HandleFunc("/music/album/edit", h.musicAlbumEdit)
	mux.HandleFunc("/music/track/edit", h.musicTrackEdit)
	mux.HandleFunc("/music/album/art", h.musicAlbumArtUpload)
	mux.HandleFunc("/music/album/art/clear", h.musicAlbumArtClear)
	mux.HandleFunc("/music/album/unmatch", h.musicAlbumUnmatch)
	mux.HandleFunc("/music/album/reassign", h.musicAlbumReassign)
	mux.HandleFunc("/music/album/rescan", h.musicAlbumRescan)
	mux.HandleFunc("/music/compilations", h.musicCompilations)
	mux.HandleFunc("/music/player", h.musicPlayer)
	mux.HandleFunc("/music/queue", h.musicQueue)
	mux.HandleFunc("/music/browse-artists", h.musicBrowseArtists)
	mux.HandleFunc("/music/playlists", h.musicPlaylists)
	mux.HandleFunc("/music/playlist", h.musicPlaylistDetail)
	mux.HandleFunc("/music/playlist/create", h.musicPlaylistCreate)
	mux.HandleFunc("/music/playlist/add-track", h.musicPlaylistAddTrack)
	mux.HandleFunc("/music/playlist/remove-track", h.musicPlaylistRemoveTrack)
	mux.HandleFunc("/music/playlist/move", h.musicPlaylistMove)
	mux.HandleFunc("/music/playlist/rename", h.musicPlaylistRename)
	mux.HandleFunc("/music/playlist/delete", h.musicPlaylistDelete)
	mux.HandleFunc("/music/play-event", h.musicPlayEvent)
	mux.HandleFunc("/music/lyrics/fetch", h.musicLyricsFetch)

	// Streaming
	mux.HandleFunc("/stream/track/", h.streamTrack)

	// Art
	mux.HandleFunc("/art/album/", h.albumArt)
	mux.HandleFunc("/art/artist/", h.artistArt)

	// Music matching
	mux.HandleFunc("/music/match", h.musicMatch)
	mux.HandleFunc("/music/match/review", h.musicMatchReview)
	mux.HandleFunc("/music/match/approve", h.musicMatchApprove)
	mux.HandleFunc("/music/match/approve-all", h.musicMatchApproveAll)
	mux.HandleFunc("/music/match/reject", h.musicMatchReject)
	mux.HandleFunc("/music/match/rematch", h.musicMatchRematch)
	mux.HandleFunc("/music/writeback", h.musicWriteback)
	mux.HandleFunc("/music/duplicates", h.musicDuplicates)
	mux.HandleFunc("/music/duplicates/merge", h.musicDuplicatesMerge)

	// TV browse
	mux.HandleFunc("/tv", h.tvSeriesList)
	mux.HandleFunc("/tv/series/scan", h.tvSeriesScan)
	mux.HandleFunc("/tv/series/delete", h.tvSeriesDelete)
	mux.HandleFunc("/tv/series/fix", h.tvSeriesFix)
	mux.HandleFunc("/tv/episode/delete", h.tvEpisodeDelete)
	mux.HandleFunc("/tv/series/detect-intros", h.tvSeriesDetectIntros)
	mux.HandleFunc("/tv/series/", h.tvSeriesDetail)
	mux.HandleFunc("/tv/season/", h.tvSeasonDetail)
	mux.HandleFunc("/tv/status", h.tvStatus)
	mux.HandleFunc("/tv/match", h.tvMatch)
	mux.HandleFunc("/tv/match/review", h.tvMatchReview)
	mux.HandleFunc("/tv/match/approve", h.tvMatchApprove)
	mux.HandleFunc("/tv/match/skip", h.tvMatchSkip)
	mux.HandleFunc("/tv/match/keep", h.tvMatchKeep)
	mux.HandleFunc("/tv/match/search", h.tvMatchSearch)
	mux.HandleFunc("/tv/player", h.tvPlayer)
	mux.HandleFunc("/person/", h.personDetail)
	mux.HandleFunc("/tv/playback-progress", h.tvPlaybackProgress)
	mux.HandleFunc("/tv/mark-watched", h.tvMarkWatched)
	mux.HandleFunc("/tv/playback-session", h.tvPlaybackSession)
	mux.HandleFunc("/tv/track-choice", h.tvTrackChoice)
	mux.HandleFunc("/movie/track-choice", h.movieTrackChoice)
	mux.HandleFunc("/tv/subtitles/search", h.tvSubtitlesSearch)
	mux.HandleFunc("/tv/subtitles/fetch", h.tvSubtitlesFetch)
	mux.HandleFunc("/tv/subtitles/get", h.subtitlesGet)

	// TV streaming
	mux.HandleFunc("/stream/tv/", h.streamTVEpisode)
	mux.HandleFunc("/stream/tv-remux/", h.streamTVRemux)
	mux.HandleFunc("/stream/tv-burnin/", h.streamTVBurnIn)
	mux.HandleFunc("/stream/tv-hls/", h.streamTVHLS)
	mux.HandleFunc("/stream/tv-subtitles/", h.streamTVSubtitles)
	mux.HandleFunc("/stream/tv-trickplay/", h.streamTrickplay("tv_series_files", "/stream/tv-trickplay/"))

	// Movie playback + streaming (reuses the playback/video layers; thin clones
	// of the TV stream handlers over movie_files + movie_playback_progress).
	mux.HandleFunc("/movie/playback-session", h.moviePlaybackSession)
	mux.HandleFunc("/movie/playback-progress", h.moviePlaybackProgress)
	mux.HandleFunc("/movie/mark-watched", h.movieMarkWatched)
	mux.HandleFunc("/movie/subtitles/search", h.movieSubtitlesSearch)
	mux.HandleFunc("/movie/subtitles/fetch", h.movieSubtitlesFetch)
	mux.HandleFunc("/movie/subtitles/get", h.subtitlesGet)
	mux.HandleFunc("/stream/movie/", h.streamMovieDirect)
	mux.HandleFunc("/stream/movie-remux/", h.streamMovieRemux)
	mux.HandleFunc("/stream/movie-burnin/", h.streamMovieBurnIn)
	mux.HandleFunc("/stream/movie-hls/", h.streamMovieHLS)
	mux.HandleFunc("/stream/movie-subtitles/", h.streamMovieSubtitles)
	mux.HandleFunc("/stream/movie-trickplay/", h.streamTrickplay("movie_files", "/stream/movie-trickplay/"))

	// TV art
	mux.HandleFunc("/art/tv/", h.tvArt)
	mux.HandleFunc("/art/episode/", h.episodeArt)

	// Cast / actor images
	mux.HandleFunc("/art/person/", h.personArt)

	// Photos browse / viewer / clip playback (the streaming set is the third
	// thin clone of the TV layer, over photos + photo_playback_progress).
	mux.HandleFunc("/photos", h.photosHome)
	mux.HandleFunc("/photos/view", h.photoView)
	mux.HandleFunc("/photos/slideshow", h.photoSlideshow)
	mux.HandleFunc("/photos/full/", h.photoFull)
	mux.HandleFunc("/art/photo/", h.photoArt)
	mux.HandleFunc("/photo/player", h.photoPlayer)
	mux.HandleFunc("/photo/playback-session", h.photoPlaybackSession)
	mux.HandleFunc("/photo/playback-progress", h.photoPlaybackProgress)
	mux.HandleFunc("/stream/photo/", h.streamPhotoDirect)
	mux.HandleFunc("/stream/photo-remux/", h.streamPhotoRemux)
	mux.HandleFunc("/stream/photo-burnin/", h.streamPhotoBurnIn)
	mux.HandleFunc("/stream/photo-hls/", h.streamPhotoHLS)
	mux.HandleFunc("/stream/photo-subtitles/", h.streamPhotoSubtitles)

	// Books browse / detail / reader. Reading is in-window (the app window is
	// a Chromium): EPUB spine docs + CBZ pages serve as zip entries by exact
	// name, PDFs stream whole into the native viewer.
	mux.HandleFunc("/books", h.booksHome)
	mux.HandleFunc("/books/view", h.bookView)
	mux.HandleFunc("/books/delete", h.booksDelete)
	mux.HandleFunc("/books/upload", h.booksUploadMine)
	mux.HandleFunc("/books/cover", h.bookCover)
	mux.HandleFunc("/books/free", h.booksFree)
	mux.HandleFunc("/books/free/setup", h.booksFreeSetup)
	mux.HandleFunc("/books/free/add", h.booksFreeAdd)
	mux.HandleFunc("/books/free/refresh", h.booksFreeRefresh)
	mux.HandleFunc("/books/free/status", h.booksFreeStatus)
	mux.HandleFunc("/books/sheet", h.booksSheet)
	mux.HandleFunc("/books/sheet/setup", h.booksSheetSetup)
	mux.HandleFunc("/books/sheet/add", h.booksSheetAdd)
	mux.HandleFunc("/books/sheet/upload", h.booksSheetUpload)
	mux.HandleFunc("/books/sheet/refresh", h.booksSheetRefresh)
	mux.HandleFunc("/books/sheet/status", h.booksSheetStatus)
	mux.HandleFunc("/books/sheet/imslp", h.booksSheetIMSLP)
	mux.HandleFunc("/books/comics", h.booksComics)
	mux.HandleFunc("/books/comics/setup", h.booksComicsSetup)
	mux.HandleFunc("/books/comics/add", h.booksComicsAdd)
	mux.HandleFunc("/books/comics/upload", h.booksComicsUpload)
	mux.HandleFunc("/books/comics/refresh", h.booksComicsRefresh)
	mux.HandleFunc("/books/textbooks", h.booksTextbooks)
	mux.HandleFunc("/books/textbooks/setup", h.booksTextbooksSetup)
	mux.HandleFunc("/books/textbooks/add", h.booksTextbooksAdd)
	mux.HandleFunc("/books/textbooks/upload", h.booksTextbooksUpload)
	mux.HandleFunc("/books/textbooks/refresh", h.booksTextbooksRefresh)
	mux.HandleFunc("/books/incoming", h.booksIncoming)
	mux.HandleFunc("/books/incoming/arm", h.booksIncomingArm)
	mux.HandleFunc("/book/reader", h.bookReader)
	mux.HandleFunc("/book/series", h.bookSeries)
	mux.HandleFunc("/book/asset/", h.bookAsset)
	mux.HandleFunc("/book/file/", h.bookFile)
	mux.HandleFunc("/book/reading-progress", h.bookReadingProgress)
	mux.HandleFunc("/book/save", h.bookSave)
	mux.HandleFunc("/book/epub", h.bookEPUBRoute)
	mux.HandleFunc("/art/book/", h.bookArt)

	// Audiobooks browse / player / streaming (the fourth thin clone of the
	// movie playback layer, audio-only: direct play or a progressive audio
	// remux — never HLS, there is no video to transcode).
	mux.HandleFunc("/audiobooks", h.audiobooksHome)
	mux.HandleFunc("/audiobooks/free", h.audiobooksFree)
	mux.HandleFunc("/audiobooks/free/setup", h.audiobooksFreeSetup)
	mux.HandleFunc("/audiobooks/free/add", h.audiobooksFreeAdd)
	mux.HandleFunc("/audiobooks/free/yale/add", h.audiobooksFreeYaleAdd)
	mux.HandleFunc("/audiobooks/free/yale/status", h.audiobooksFreeYaleStatus)
	mux.HandleFunc("/movies/free", h.moviesFree)
	mux.HandleFunc("/movies/free/setup", h.moviesFreeSetup)
	mux.HandleFunc("/movies/free/add", h.moviesFreeAdd)
	mux.HandleFunc("/movies/free/classic/add", h.moviesFreeClassicAdd)
	mux.HandleFunc("/photos/art", h.photosArt)
	mux.HandleFunc("/photos/art/setup", h.photosArtSetup)
	mux.HandleFunc("/photos/art/add", h.photosArtAdd)
	mux.HandleFunc("/photos/art/preview/", h.photosArtPreview)
	mux.HandleFunc("/tv/free", h.tvFree)
	mux.HandleFunc("/tv/free/setup", h.tvFreeSetup)
	mux.HandleFunc("/tv/free/course", h.tvFreeCourse)
	mux.HandleFunc("/tv/free/course/add", h.tvFreeCourseAdd)
	mux.HandleFunc("/tv/free/course/status", h.tvFreeCourseStatus)
	mux.HandleFunc("/tv/free/film/add", h.tvFreeFilmAdd)
	mux.HandleFunc("/audiobook/player", h.audiobookPlayer)
	mux.HandleFunc("/audiobook/delete", h.audiobookDelete)
	mux.HandleFunc("/photos/delete", h.photoDelete)
	mux.HandleFunc("/audiobook/playback-session", h.audiobookPlaybackSession)

	// Podcasts. No library routes and no scan endpoint — nothing here is a file
	// on disk, so there is nothing to scan.
	mux.HandleFunc(webcamsPath, h.webcamsPage)
	mux.HandleFunc(webcamsPath+"/view", h.webcamView)
	mux.HandleFunc("/free", h.freeResources)
	mux.HandleFunc("/free/", h.freeHome)
	mux.HandleFunc("/podcasts", h.podcastsHome)
	mux.HandleFunc("/podcasts/explore", h.podcastExplore)
	mux.HandleFunc("/podcasts/subscribe", h.podcastSubscribe)
	mux.HandleFunc("/podcasts/unsubscribe", h.podcastUnsubscribe)
	mux.HandleFunc("/podcasts/refresh", h.podcastRefresh)
	mux.HandleFunc("/podcasts/show", h.podcastShow)
	mux.HandleFunc("/podcasts/radio", h.podcastsRadio)
	mux.HandleFunc("/podcasts/radio/add", h.podcastsRadioAdd)
	mux.HandleFunc(concertsPath, h.concertsPage)
	mux.HandleFunc(concertsPath+"/add", h.concertsAdd)
	mux.HandleFunc("/podcast/player", h.podcastPlayer)
	mux.HandleFunc("/podcast/playback-session", h.podcastPlaybackSession)
	mux.HandleFunc("/podcast/playback-progress", h.podcastPlaybackProgress)
	mux.HandleFunc("/stream/episode/", h.streamPodcastEpisode)
	mux.HandleFunc("/audiobook/playback-progress", h.audiobookPlaybackProgress)
	mux.HandleFunc("/stream/audiobook/", h.streamAudiobookDirect)
	mux.HandleFunc("/stream/audiobook-remux/", h.streamAudiobookRemux)
	mux.HandleFunc("/art/audiobook/", h.audiobookArt)

	// Movie browse / detail / player / match
	mux.HandleFunc("/movies", h.moviesHome)
	mux.HandleFunc("/movie/player", h.moviePlayer)
	mux.HandleFunc("/movie/delete", h.movieDelete)
	mux.HandleFunc("/movie/", h.movieDetail)
	mux.HandleFunc("/movies/match", h.moviesMatch)
	mux.HandleFunc("/movies/match/review", h.movieMatchReview)
	mux.HandleFunc("/movies/match/approve", h.moviesMatchApprove)
	mux.HandleFunc("/movies/match/skip", h.moviesMatchSkip)
	mux.HandleFunc("/movies/match/search", h.moviesMatchSearch)
	mux.HandleFunc("/movie/unmatch", h.movieUnmatch)
	mux.HandleFunc("/movie/art", h.movieArtUpload)
	mux.HandleFunc("/movie/art/clear", h.movieArtClear)
	mux.HandleFunc("/art/movie/", h.movieArt)

	// Static files (served from the embedded asset tree)
	mux.Handle(
		"/static/",
		http.StripPrefix("/static/", http.FileServer(http.FS(h.staticFS))),
	)

	// Settings
	mux.HandleFunc("/settings", h.settings)
	mux.HandleFunc("/settings/jobs", h.settingsJobs)
	mux.HandleFunc("/settings/jobs.json", h.settingsJobsJSON)
	mux.HandleFunc("/settings/jobs/fragment", h.settingsJobsFragment)
	mux.HandleFunc("/settings/jobs/cancel", h.settingsJobsCancel)
	mux.HandleFunc("/settings/tags", h.settingsTagEditor)
	mux.HandleFunc("/settings/about", h.settingsAbout)
	mux.HandleFunc("/about/licenses", h.aboutLicenses)
	mux.HandleFunc("/about/health", h.aboutHealth)

	// Hespera has no authentication (a single-user media app). The CSRF guard —
	// which used to live in the auth middleware — wraps the mux unconditionally so
	// a cross-site page can't forge POSTs to the loopback/LAN port.
	handler := csrfGuard(mux)
	return withLogging(handler)
}
