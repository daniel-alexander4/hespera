' Run by logic.test.js. Prints "FAIL ..." per failed check and "checks N" at the end.
sub Main()
    m.checks = 0
    servers()
    playing()
    front()
    music()
    artistAndAlbum()
    search()
    lists()
    years()
    scrolling()
    small()
    icons()
    television()
    lyrics()
    equalizer()
    print "checks " + m.checks.ToStr()
end sub

sub eq(name as string, got as dynamic, want as dynamic)
    m.checks = m.checks + 1
    g = FormatJson(got)
    w = FormatJson(want)
    if g <> w then print "FAIL " + name + ": got " + g + ", want " + w
end sub

function sample(name as string) as object
    data = ParseJson(ReadAsciiFile("pkg:/test/data/" + name + ".json"))
    if data = invalid then print "FAIL no sample " + name
    return data
end function

sub servers()
    eq("bare ip", NormalizeServer(" 192.168.1.5 "), "http://192.168.1.5:8080")
    eq("full address", NormalizeServer("HTTP://192.168.1.5:9000/music"), "http://192.168.1.5:9000")
    eq("https keeps its own port", NormalizeServer("https://music.home.arpa/"), "https://music.home.arpa")
    eq("name", NormalizeServer("plex"), "http://plex:8080")
    eq("empty", NormalizeServer("  "), "")
    eq("scheme only", NormalizeServer("http://"), "")
    eq("not an address", NormalizeServer("my server"), "")

    eq("first install", ChooseServer("http://a", "", ""), "http://a")
    eq("typed address stays", ChooseServer("http://a", "http://a", "http://typed"), "http://typed")
    eq("new installer address wins", ChooseServer("http://b", "http://a", "http://typed"), "http://b")
    eq("installed without an address", ChooseServer("", "http://a", "http://typed"), "http://typed")

    eq("no answer", Left(ServerProblem("http://a", { code: -7, hespera: "" }), 7), "Nothing")
    eq("http error", Instr(1, ServerProblem("http://a", { code: 502, hespera: "" }), "502") > 0, true)
    eq("some other server", Instr(1, ServerProblem("http://a", { code: 200, hespera: "" }), "isn't Hespera") > 0, true)
    eq("hespera", ServerProblem("http://a", { code: 200, hespera: "0.95.0" }), "")
end sub

sub playing()
    eq("mp3", StreamFormat("audio/mpeg"), "mp3")
    eq("flac", StreamFormat("audio/flac"), "flac")
    eq("m4a", StreamFormat("audio/mp4"), "mp4")
    eq("unknown", StreamFormat("application/octet-stream"), "")
    eq("time", FormatTime(65.9), "1:05")
    eq("long time", FormatTime(3600), "60:00")
    eq("no time", FormatTime(-1), "0:00")
    eq("short play", ShouldReport(14999, false), false)
    eq("counted play", ShouldReport(15000, false), true)
    eq("short song to its end", ShouldReport(3000, true), true)
    eq("two failures", ShouldStopAfter(2), false)
    eq("three failures", ShouldStopAfter(3), true)

    eq("shuffle all", QueueFor("shuffle:all", "5"), { path: "/music/queue?source=all&shuffle=1&library=5&limit=500", start: 0, shuffle: false })
    eq("popular, no library", QueueFor("shuffle:popular", "").path, "/music/queue?source=popular&shuffle=1&limit=500")
    eq("song in its album", QueueFor("track:7:42", ""), { path: "/music/queue?album=7&limit=500", start: 42, shuffle: false })
    eq("album shuffle is ours", QueueFor("shufflealbum:7", "").shuffle, true)
    eq("artist", QueueFor("playartist:3", "5").path, "/music/queue?source=artist&artist=3&limit=500")
    eq("mix", QueueFor("mix:3", "").path, "/music/queue?source=mix&artist=3&limit=500")
    eq("years", QueueFor("era:0:1970:1979", "5").path, "/music/queue?source=era&from=1970&to=1979&library=5&limit=500")
    eq("years shuffled", QueueFor("era:1:1970:1979", "").path, "/music/queue?source=era&from=1970&to=1979&shuffle=1&limit=500")
    eq("mix from a song", QueueFor("mixtrack:42", "").path, "/music/queue?source=mix&track=42&limit=500")
    eq("playlist", QueueFor("playlist:9", "").path, "/music/queue?source=playlist&playlist=9&limit=500")
    eq("a page is not a queue", QueueFor("album:7", ""), invalid)

    q = sample("queue")
    eq("queue formats", [StreamFormat(q.tracks[0].mime), StreamFormat(q.tracks[1].mime)], ["mp3", "flac"])
    eq("start song", IndexOfTrack(q.tracks, q.tracks[1].id), 1)
    eq("missing song", IndexOfTrack(q.tracks, 999), 0)
    many = []
    for i = 1 to 40
        many.Push(i)
    end for
    mixed = Shuffled(many)
    eq("shuffle leaves the list alone", many[0], 1)
    eq("shuffle changes the order", FormatJson(mixed) <> FormatJson(many), true)
    mixed.Sort()
    eq("shuffle keeps every song", mixed, many)
end sub

' Every action on a page, in the order the ring meets them.
function actions(page as object) as object
    out = []
    for each line in page.lines
        for each item in line.items
            if item.action <> invalid then out.Push(item.action)
        end for
    end for
    return out
end function

function titles(page as object) as object
    out = []
    for each line in page.lines
        if line.items[0].kind = "text" and line.items[0].size = 21 then out.Push(line.items[0].text)
    end for
    return out
end function

function has(list as object, want as string) as boolean
    for each x in list
        if x = want then return true
    end for
    return false
end function

sub front()
    page = HomePage(sample("front"), "0.96.0")
    eq("home order", actions(page), ["menu", "version", "settings", "search", "home", "fullscreen", "shuffle:popular", "shuffle:all", "engage", "era:0", "era:1", "artist:1", "album:1", "soon:movies"])
    eq("home titles", titles(page), ["Music Quick Play", "Recently Played", "Recently Added Albums", "Recently Added Movies"])
    eq("home plays its library", page.library, "1")
    eq("header place", [page.lines[0].y, page.lines[1].y, page.lines[2].y], [31, 121, 168])
    film = page.lines.Peek().items[0]
    eq("a film's card is tall", [film.w, film.picture, film.h], [192, 285, 331])

    empty = { library: 0, era: { min: 0, max: 0 }, rows: [] }
    eq("no library, no quick play", actions(HomePage(empty, "1")).Count(), 6)

    for each key in Sections()
        eq("section " + key + " has a way on", has(actions(SectionPage(key, sample("front"))), "music"), true)
    end for
    eq("section shows its own rows", titles(SectionPage("movies", sample("front"))).Peek(), "Recently Added Movies")
    eq("section before the home page arrived", SectionPage("movies", invalid).lines.Count() > 2, true)
    eq("menu", actions(MenuPage()), ["music", "tv", "section:movies", "section:photos", "section:books", "section:audiobooks", "section:podcasts", "section:noise", "section:free"])
    eq("many", SoonTitle("Movies"), "Movies aren't in the TV app yet")
    eq("one", SoonTitle("Fix artist match"), "Fix artist match isn't in the TV app yet")
end sub

sub music()
    home = sample("home")
    page = MusicPage(home, "recent")
    eq("music order", actions(page), ["tab:recent", "tab:artists", "tab:albums", "tab:compilations", "shuffle:all", "shuffle:popular", "engage", "era:0", "era:1", "playlist:1", "playlist:1", "artist:1", "album:1"])
    eq("tabs place", page.lines[1].y, 109)
    home.libraries.Push({ id: 5, name: "Christmas", active: false })
    home.unmatched = 325
    page = MusicPage(home, "recent")
    eq("two libraries are tabs", [page.lines[1].items[0].look, page.lines[1].items[1].action], ["on", "library:5"])
    eq("albums to match", page.lines[3].items[0].text, "325 albums need matching")
    eq("plays the library showing", page.library, "1")
    page = MusicPage(home, "artists", sample("artists"))
    eq("artists", [actions(page).Peek(), page.lines.Peek().items[0].subtitle], ["artist:1", "2 tracks"])
    page = MusicPage(home, "albums", sample("albums"))
    eq("albums", page.lines.Peek().items.Count(), 2)
    page = MusicPage(home, "compilations")
    eq("compilations", actions(page).Peek(), "album:2")
    page = MusicPage(home, "artists", { cards: [] })
    eq("an empty list says so", page.lines.Peek().items[0].text, "Nothing here yet.")
end sub

sub artistAndAlbum()
    artist = sample("artist")
    eq("artist", actions(ArtistPage(artist)), ["playartist:1", "shuffleartist:1", "mix:1", "stub:Fix artist match", "stub:Artist image", "album:1", "album:2"])
    artist.bio = "They play."
    artist.art = "/art/artist/1"
    artist.similar = [{ id: 0, title: "Elsewhere", subtitle: "", art: "https://x/y.jpg" }, { id: 4, title: "Here", subtitle: "In your library", art: "" }]
    page = ArtistPage(artist)
    eq("similar artists", [actions(page)[7], actions(page)[8]], ["stub:Elsewhere", "artist:4"])
    eq("the picture has room", titles(page)[0] = "Albums" and page.lines[2].y >= 109 + 192, true)
    artist.albums = []
    eq("nothing to play", actions(ArtistPage(artist))[0], "stub:Fix artist match")

    album = sample("album")
    page = AlbumPage(album)
    eq("album", [actions(page)[0], actions(page)[1], actions(page)[3], actions(page)[4], actions(page)[6]], ["playalbum:1", "shufflealbum:1", "artist:1", "track:1:1", "mixtrack:1"])
    song = page.lines[2].items[1]
    eq("a song's line", [song.number, song.text, song.context], ["1", "Test Song", ""])
    album.tracks[1].disc = 2
    album.tracks[1].artist = "Guest"
    page = AlbumPage(album)
    eq("discs are named", [page.lines[2].items[0].text, page.lines[4].items[0].text], ["Disc 1", "Disc 2"])
    eq("guest named", page.lines[5].items[1].context, "Guest")
end sub

sub search()
    page = SearchPage("test", sample("search"))
    eq("search", actions(page), ["typesearch", "back", "artist:1", "album:1", "track:1:1"])
    eq("before a search", actions(SearchPage("", invalid)), ["typesearch", "back"])
    eq("nothing found", SearchPage("zz", { sections: [] }).lines.Peek().items[0].text, "Nothing matches zz.")
    eq("a film found", SearchAction("/movie/12"), "soon:movies")
    eq("an episode found", SearchAction("/tv/series/local-3"), "show:local-3")
    eq("anything else found", SearchAction("/music/player?source=mix&track=1"), "stub:That")
end sub

sub lists()
    page = NewPage()
    cards = []
    for i = 1 to 10
        cards.Push(Card("album:" + i.ToStr(), "A", "b", "", "album", 160))
    end for
    AddGrid(page, cards)
    eq("seven across", [page.lines[0].items.Count(), page.lines[1].items.Count()], [7, 3])
    second = page.lines[1].y
    more = []
    for i = 11 to 20
        more.Push(Card("album:" + i.ToStr(), "A", "b", "", "album", 160))
    end for
    AddGrid(page, more)
    eq("more cards finish the short line", [page.lines[1].items.Count(), page.lines[2].items.Count(), page.lines[1].y], [7, 6, second])
    all = actions(page)
    eq("none lost, none twice", [all.Count(), all[9], all[10], all[19]], [20, "album:10", "album:11", "album:20"])

    q = QueuePage(sample("queue").tracks, 1)
    eq("queue", actions(q), ["back", "jump:0", "jump:1"])
    row = q.lines[1].items[0]
    eq("a song already played", [row.icon, row.text], ["check", "Test Artist - Test Song"])
    row = q.lines[2].items[0]
    eq("the song playing", [row.icon, row.start], ["play", true])
    loose = sample("queue").tracks
    loose[1].artist = ""
    row = QueuePage(loose, 0).lines[2].items[0]
    eq("a song to come, with no artist", [row.icon, row.text], ["", "Track 2"])
    many = []
    for i = 0 to 9
        many.Push({ title: i.ToStr(), artist: "" })
    end for
    ' The rows a song change marks, put over the old list, make the new one.
    for each move in [[2, 3], [7, 2], [0, 9], [4, 4]]
        old = QueuePage(many, move[0])
        change = QueueChange(many, move[0], move[1])
        for i = 0 to change.rows.Count() - 1
            old.lines[change.first + i].items = [change.rows[i]]
        end for
        eq("song list after a change", old.lines, QueuePage(many, move[1]).lines)
    end for
    eq("one step marks two rows", QueueChange(many, 2, 3).rows.Count(), 2)
    eq("a cover", ArtUrl("/art/album/7", "http://s"), "http://s/art/album/7?size=tv")
    eq("a backdrop", ArtUrl("/art/tv/backdrop/7?v=3", "http://s"), "http://s/art/tv/backdrop/7?v=3&size=tv")
    eq("a server picture that isn't art", ArtUrl("/static/x.webp", "http://s"), "http://s/static/x.webp")
    eq("a picture from elsewhere", ArtUrl("https://e/p.jpg", "http://s"), "https://e/p.jpg")
    eq("quick work says nothing", SlowLine("x", ["a 1"], 249), "")
    eq("slow work names its parts", SlowLine("song change", ["place 1", "page 299"], 300), "hespera: slow, song change took 300 ms: place 1, page 299")
end sub

sub years()
    eq("starts on the last ten", EraStart(1968, 2021), { begin: 2012, last: 2021 })
    eq("a short library", EraStart(2018, 2021), { begin: 2018, last: 2021 })
    span = { begin: 2012, last: 2021 }
    eq("can't slide past the end", EraSlide(span, 1, 1968, 2021), span)
    eq("slides", EraSlide(span, -1, 1968, 2021), { begin: 2011, last: 2020 })
    eq("can't slide past the start", EraSlide({ begin: 1968, last: 1977 }, -1, 1968, 2021), { begin: 1968, last: 1977 })
    eq("grows, inside the library", EraResize(span, 1, 1968, 2021), { begin: 2011, last: 2021 })
    eq("shrinks", EraResize(span, -1, 1968, 2021), { begin: 2013, last: 2020 })
    eq("never under a year", EraResize({ begin: 2000, last: 2001 }, -1, 1968, 2021), { begin: 2000, last: 2000 })
    marks = EraMarks(1967, 2021, 550)
    eq("even years on a long tape", [marks[0].x, marks.Count()], [10, 27])
    eq("decades are numbered", [marks[1].label, marks[16].label, marks[2].label], ["70", "2000", ""])
end sub

sub scrolling()
    line = { y: 1000, h: 236, lead: 80 }
    eq("down just far enough", ScrollFor(line, 0, false, 5000), 540)
    eq("already in sight", ScrollFor(line, 700, false, 5000), 700)
    eq("up to the heading", ScrollFor(line, 1100, false, 5000), 920)
    eq("the first line shows the top", ScrollFor(line, 500, true, 5000), 0)
    eq("not past the end", ScrollFor(line, 0, false, 1240), 520)
    eq("a short page stays", ScrollFor({ y: 300, h: 40, lead: 0 }, 0, false, 400), 0)
end sub

sub small()
    eq("clock", [ClockText(0, 5, false), ClockText(12, 30, false), ClockText(15, 7, false), ClockText(15, 7, true)], ["12:05 AM", "12:30 PM", "3:07 PM", "15:07"])
    eq("sky", [GradientAt(0), GradientAt(720), GradientAt(-40)], ["0x312E81FF", "0x0B1026FF", "0x312E81FF"])
    eq("our letters", InOurFont("Motörhead – Ace"), true)
    eq("the TV's letters", InOurFont("初音ミク"), false)
end sub

' Prints every icon the pages ask for; logic.test.js looks for the files.
sub icons()
    home = sample("home")
    home.unmatched = 1
    for each page in [HomePage(sample("front"), "1"), MusicPage(home, "recent"), ArtistPage(sample("artist")), AlbumPage(sample("album")), SearchPage("", invalid), SettingsPage(""), SectionPage("movies", sample("front")), TvPage(sample("tv"), "recent"), ShowPage(sample("show")), SeasonPage(sample("season")), VideoControls(playerState()), TracksPage("sub", sample("session").subtitle_tracks, 1), UpNextPage(""), CantPlayPage("", ""), MenuPage(), ControlsPage(), PlaylistMenuPage(), EqPage(EqFrom("rock", invalid)), QueuePage(sample("queue").tracks, 1)]
        for each line in page.lines
            for each item in line.items
                prefix = "i_"
                if item.kind = "card" or item.kind = "picture" or item.kind = "transport" then prefix = "b_"
                if item.icon <> invalid and item.icon <> "" then print "icon " + prefix + item.icon
                if item.after <> invalid then print "icon i_" + item.after
            end for
        end for
    end for
    for each shape in ["tv", "movies", "books", "audiobooks", "album"]
        print "icon b_" + Card("", "", "", "", shape, 192).icon
    end for
end sub

sub lyrics()
    text = "[ar:Someone]" + Chr(13) + Chr(10) + "[00:10.50] First line" + Chr(13) + Chr(10) + "no time" + Chr(10) + "[00:20]Second" + Chr(10) + "[01:02.125]" + Chr(10) + "[00:15.00] Out of place"
    lines = ParseLyrics(text)
    eq("timed lines only, in order", lines, [{ at: 10.5, text: "First line" }, { at: 15, text: "Out of place" }, { at: 20, text: "Second" }, { at: 62.125, text: "" }])
    eq("before the first", LyricAt(lines, 10.4), -1)
    eq("on the dot", LyricAt(lines, 10.5), 0)
    eq("between", LyricAt(lines, 19.9), 1)
    eq("to the end", LyricAt(lines, 500), 3)
    eq("words without times are no lyrics", ParseLyrics("just words" + Chr(10) + "more words"), [])
    eq("none", [ParseLyrics(""), ParseLyrics(invalid)], [[], []])
end sub

sub equalizer()
    eq("ten presets of ten bands", EqPresets().Count(), 10)
    for each p in EqPresets()
        eq(p.name, p.bands.Count(), 10)
        ' logic.test.js compares these with the full app's.
        print "preset "; p.name; "="; BandsText(p.bands)
    end for
    flat = EqFrom("flat", invalid)
    eq("flat asks for nothing", EqText(flat.bands), "")
    eq("rock", EqText(EqFrom("rock", invalid).bands), "4,3,1,-1,-2,0,2,3,4,4")
    eq("nothing remembered", EqFrom("", ""), flat)
    eq("a preset that is gone", EqFrom("disco", ""), flat)
    eq("custom", EqFrom("custom", "1,2,3,4,5,6,7,8,99,-99"), { name: "custom", bands: [1, 2, 3, 4, 5, 6, 7, 8, 12, -12] })
    eq("custom, cut short", EqFrom("custom", "1,2"), flat)
    eq("saved and read back", EqFrom("custom", BandsText([0, -3, 0, 0, 0, 0, 0, 0, 0, 12])).bands, [0, -3, 0, 0, 0, 0, 0, 0, 0, 12])
    moved = EqMoved(flat.bands, 3, -5)
    eq("a slider makes it custom", moved, { name: "custom", bands: [0, 0, 0, -5, 0, 0, 0, 0, 0, 0] })
    eq("the preset itself stays", EqPresets()[0].bands[3], 0)

    page = EqPage(EqFrom("rock", invalid))
    eq("presets then sliders", [page.lines.Count(), actions(page).Count(), actions(page)[4], actions(page)[19]], [3, 20, "eqpick:rock", "engage"])
    eq("the preset in use", [page.lines[0].items[4].look, page.lines[0].items[4].start, page.lines[0].items[0].look], ["on", true, "player"])
    eq("its sliders", [page.lines[2].items[0].value, page.lines[2].items[4].value, page.lines[2].items[9].text], [4, -2, "16k"])
    last = page.lines[2].items[9]
    eq("all inside the panel", [last.x + last.w <= page.panel.x + page.panel.w, page.lines[2].y + last.h <= page.panel.y + page.panel.h], [true, true])
    eq("custom lights no preset", EqPage(moved).lines[0].items[0].look, "player")

    bar = ControlsPage({ lyrics: true, eq: false, icon: "play" }).lines[2].items
    eq("what is on in the bar", [bar[0].action, bar[0].look, bar[2].action, bar[2].look, bar[5].icon], ["lyrics", "on", "eq", "player", "play"])
end sub
