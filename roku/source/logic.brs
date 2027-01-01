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

' What to print about work that took this long, "" when it was quick enough.
function SlowLine(what as string, parts as object, ms as integer) as string
    if ms < 250 then return ""
    return "hespera: slow, " + what + " took " + ms.ToStr() + " ms: " + parts.Join(", ")
end function

' The server's pictures are asked for in a TV's size. An older server sends the
' full one. Some pictures live elsewhere: a film or an artist that isn't in the
' library.
function ArtUrl(art as string, server as string) as string
    if Left(art, 5) = "/art/"
        mark = "?"
        if Instr(1, art, "?") > 0 then mark = "&"
        art = art + mark + "size=tv"
    end if
    if Left(art, 1) = "/" then return server + art
    return art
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

' /search answers with links to the web pages; the ones that are music become
' actions, and the rest say they aren't ready. A song's link is /music/player?album=A&track=T.
function SearchAction(href as string) as string
    artist = CreateObject("roRegex", "^/music/artist/([0-9]+)$", "").Match(href)
    if artist.Count() = 2 then return "artist:" + artist[1]
    album = CreateObject("roRegex", "^/music/album/([0-9]+)$", "").Match(href)
    if album.Count() = 2 then return "album:" + album[1]
    song = CreateObject("roRegex", "^/music/player\?album=([0-9]+)&track=([0-9]+)$", "").Match(href)
    if song.Count() = 3 then return "track:" + song[1] + ":" + song[2]
    series = CreateObject("roRegex", "^/tv/series/([a-z0-9-]+)$", "").Match(href)
    if series.Count() = 2 then return "show:" + series[1]
    if Left(href, 6) = "/movie" then return "soon:movies"
    return "stub:That"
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
    else if kind = "era"
        query = "source=era&from=" + parts[2] + "&to=" + parts[3] + lib
        if parts[1] = "1" then query = query + "&shuffle=1"
    else if kind = "mixtrack"
        query = "source=mix&track=" + id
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
