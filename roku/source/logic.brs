' Everything the app decides without touching the screen. It is kept free of
' SceneGraph so test/logic_test.brs can run it on a computer, against the sample
' answers the server's own tests write (test/data).

' The installer's address wins when it changed since last time, so a
' re-install can move the TV to another server; otherwise the address typed on
' the TV stays.
function ChooseServer(installed as string, lastInstalled as string, saved as string) as string
    if installed <> "" and installed <> lastInstalled then return installed
    if saved <> "" then return saved
    return installed
end function

' "192.168.1.5" and "http://192.168.1.5:8080/" both become
' "http://192.168.1.5:8080". Text that can't be an address becomes "".
function NormalizeServer(text as string) as string
    s = text.Trim()
    scheme = "http://"
    if LCase(Left(s, 8)) = "https://"
        scheme = "https://"
        s = Mid(s, 9)
    else if LCase(Left(s, 7)) = "http://"
        s = Mid(s, 8)
    end if
    slash = Instr(1, s, "/")
    if slash > 0 then s = Left(s, slash - 1)
    if s = "" or Instr(1, s, " ") > 0 then return ""
    if Instr(1, s, ":") = 0 and scheme = "http://" then s = s + ":8080"
    return scheme + s
end function

' The Audio node must be told a stream's format.
function StreamFormat(mime as string) as string
    if mime = "audio/mpeg" then return "mp3"
    if mime = "audio/flac" or mime = "audio/x-flac" then return "flac"
    if mime = "audio/mp4" or mime = "audio/x-m4a" then return "mp4"
    return ""
end function

function FormatTime(seconds as float) as string
    total = Int(seconds)
    if total < 0 then total = 0
    minutes = Int(total / 60)
    rest = (total mod 60).ToStr()
    if Len(rest) = 1 then rest = "0" + rest
    return minutes.ToStr() + ":" + rest
end function

' The server drops a play under 15 seconds, so it isn't sent.
function ShouldReport(playedMs as integer, completed as boolean) as boolean
    return completed or playedMs >= 15000
end function

' One bad file is skipped. Three in a row means the server or the network is
' gone, and skipping on would run through the whole queue in silence.
function ShouldStopAfter(failures as integer) as boolean
    return failures >= 3
end function

function Card(action as string, title as string, subtitle = "" as string, art = "" as string) as object
    return { action: action, title: title, subtitle: subtitle, art: art }
end function

function Row(title as string, cards as object) as object
    return { title: title, cards: cards }
end function

' The server's cards, each opening kind:id. An empty list adds no row.
sub AddRow(rows as object, title as string, items as object, kind as string)
    cards = []
    for each item in items
        cards.Push(Card(kind + ":" + item.id.ToStr(), item.title, item.subtitle, item.art))
    end for
    if cards.Count() > 0 then rows.Push(Row(title, cards))
end sub

function HomeRows(home as object) as object
    rows = []
    rows.Push(Row("Play", [
        Card("shuffle:popular", "Shuffle Most Popular")
        Card("shuffle:all", "Shuffle All")
        Card("artists", "Artists")
        Card("albums", "Albums")
        Card("search", "Search")
    ]))
    AddRow(rows, "Recently Played", home.recentArtists, "artist")
    AddRow(rows, "Recently Added", home.recentAlbums, "album")
    AddRow(rows, "Playlists", home.playlists, "playlist")
    AddRow(rows, "Compilations", home.compilations, "album")
    more = []
    if home.libraries.Count() > 1
        for each lib in home.libraries
            note = ""
            if lib.active then note = "Showing now"
            more.Push(Card("library:" + lib.id.ToStr(), lib.name, note))
        end for
    end if
    more.Push(Card("server", "Server Address"))
    rows.Push(Row("More", more))
    return rows
end function

function ArtistRows(artist as object) as object
    id = artist.id.ToStr()
    rows = [Row("Play", [
        Card("playartist:" + id, "Play All")
        Card("shuffleartist:" + id, "Shuffle")
        Card("mix:" + id, "Instant Mix")
    ])]
    AddRow(rows, "Albums", artist.albums, "album")
    AddRow(rows, "Compilations", artist.compilations, "album")
    return rows
end function

' /search answers with links to the web pages; the ones that are music become
' actions. A song's link is /music/player?album=A&track=T.
function SearchAction(href as string) as string
    artist = CreateObject("roRegex", "^/music/artist/([0-9]+)$", "").Match(href)
    if artist.Count() = 2 then return "artist:" + artist[1]
    album = CreateObject("roRegex", "^/music/album/([0-9]+)$", "").Match(href)
    if album.Count() = 2 then return "album:" + album[1]
    song = CreateObject("roRegex", "^/music/player\?album=([0-9]+)&track=([0-9]+)$", "").Match(href)
    if song.Count() = 3 then return "track:" + song[1] + ":" + song[2]
    return ""
end function

function SearchRows(found as object) as object
    rows = []
    for each section in found.sections
        cards = []
        for each hit in section.rows
            action = SearchAction(hit.href)
            subtitle = ""
            if hit.context <> invalid then subtitle = hit.context
            if action <> "" then cards.Push(Card(action, hit.text, subtitle, SearchArt(action)))
        end for
        if cards.Count() > 0 then rows.Push(Row(section.label, cards))
    end for
    return rows
end function

' Search results carry no picture, but the server has one address per artist
' and album (and a stand-in where there is none).
function SearchArt(action as string) as string
    parts = action.Split(":")
    if parts[0] = "artist" then return "/art/artist/" + parts[1]
    return "/art/album/" + parts[1]
end function

' An album page's list: two actions, then the songs.
function AlbumLines(album as object) as object
    id = album.id.ToStr()
    lines = [
        { title: "Play", action: "playalbum:" + id }
        { title: "Shuffle", action: "shufflealbum:" + id }
    ]
    discs = false
    for each t in album.tracks
        if t.disc > 1 then discs = true
    end for
    for each t in album.tracks
        number = ""
        if t.track > 0 then number = t.track.ToStr() + ".  "
        if discs and t.track > 0
            disc = t.disc
            if disc < 1 then disc = 1
            number = disc.ToStr() + "-" + number
        end if
        title = number + t.title
        if t.artist <> album.artist then title = title + "  (" + t.artist + ")"
        lines.Push({ title: title, action: "track:" + id + ":" + t.id.ToStr() })
    end for
    return lines
end function

' The queue an action plays: the server's query, and the song to start at (0
' for the first). Invalid when the action isn't something to play. library is
' "" or the chosen library's id.
function QueueFor(action as string, library as string) as object
    parts = action.Split(":")
    kind = parts[0]
    id = ""
    if parts.Count() > 1 then id = parts[1]
    lib = ""
    if library <> "" then lib = "&library=" + library
    query = ""
    start = 0
    if kind = "shuffle"
        query = "source=" + id + "&shuffle=1" + lib
    else if kind = "playlist"
        query = "source=playlist&playlist=" + id
    else if kind = "playartist"
        query = "source=artist&artist=" + id
    else if kind = "shuffleartist"
        query = "source=artist&shuffle=1&artist=" + id
    else if kind = "mix"
        query = "source=mix&artist=" + id
    else if kind = "playalbum" or kind = "shufflealbum"
        query = "album=" + id
    else if kind = "track"
        query = "album=" + id
        start = parts[2].ToInt()
    else
        return invalid
    end if
    return { path: "/music/queue?" + query + "&limit=500", start: start, shuffle: kind = "shufflealbum" }
end function

' Where in tracks the song with this id is; the first song when it isn't there.
function IndexOfTrack(tracks as object, id as integer) as integer
    for i = 0 to tracks.Count() - 1
        if tracks[i].id = id then return i
    end for
    return 0
end function

' The server shuffles a library or an artist itself, never an album.
function Shuffled(tracks as object) as object
    out = []
    out.Append(tracks)
    for i = out.Count() - 1 to 1 step -1
        j = Rnd(i + 1) - 1
        swap = out[i]
        out[i] = out[j]
        out[j] = swap
    end for
    return out
end function

' Why the server can't be used, or "" when it answered as Hespera.
function ServerProblem(server as string, answer as object) as string
    if answer.code <= 0 then return "Nothing answered at " + server + ". Is the server on, and is the address right?"
    if answer.code <> 200 then return server + " answered with an error (" + answer.code.ToStr() + ")."
    if answer.hespera = "" then return server + " answered, but it isn't Hespera."
    return ""
end function
