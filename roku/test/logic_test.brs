' Run by logic.test.js. Prints "FAIL ..." per failed check and "checks N" at the end.
sub Main()
    m.checks = 0
    servers()
    playing()
    pages()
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

sub pages()
    rows = HomeRows(sample("home"))
    titles = []
    for each r in rows
        titles.Push(r.title)
    end for
    eq("home rows", titles, ["Play", "Recently Played", "Recently Added", "Playlists", "Compilations", "More"])
    eq("artist card", rows[1].cards[0], { action: "artist:1", title: "Test Artist", subtitle: "", art: "" })
    eq("album card", rows[2].cards[0], { action: "album:1", title: "Test Album", subtitle: "Test Artist", art: "/art/album/1" })
    eq("playlist card", rows[3].cards[0].action, "playlist:1")
    eq("one library isn't offered", rows[5].cards.Count(), 1)
    home = sample("home")
    home.libraries.Push({ id: 5, name: "Christmas", active: false })
    home.playlists = []
    rows = HomeRows(home)
    eq("empty row left out", rows.Count(), 5)
    eq("two libraries offered", rows[4].cards[1].action, "library:5")
    eq("the one showing is marked", rows[4].cards[0].subtitle, "Showing now")

    rows = ArtistRows(sample("artist"))
    eq("artist albums", rows[1].cards[0].action, "album:1")
    eq("artist compilations", rows[2].cards[0].action, "album:2")

    page = sample("artists")
    eq("artists page", [page.page, page.totalPages, page.cards[0].id, page.cards[0].title], [1, 1, 1, "Test Artist"])
    page = sample("albums")
    eq("albums page", [page.page, page.totalPages, page.cards.Count()], [1, 1, 2])

    album = sample("album")
    lines = AlbumLines(album)
    eq("album list", [lines[0].action, lines[1].action, lines[2].title, lines[2].action], ["playalbum:1", "shufflealbum:1", "1.  Test Song", "track:1:1"])
    album.tracks[1].disc = 2
    album.tracks[1].artist = "Guest"
    lines = AlbumLines(album)
    eq("two discs", lines[2].title, "1-1.  Test Song")
    eq("guest named", lines[3].title, "2-2.  Track 2  (Guest)")

    rows = SearchRows(sample("search"))
    eq("search", [rows[0].cards[0].action, rows[1].cards[0].action, rows[2].cards[0].action], ["artist:1", "album:1", "track:1:1"])
    eq("search picture", rows[2].cards[0].art, "/art/album/1")
    eq("other media skipped", SearchAction("/movie/12"), "")
    eq("another player link skipped", SearchAction("/music/player?source=mix&track=1"), "")
end sub
