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

' --- Lyrics ---

' "[1:02.50] words" per line, as the server hands them on. Lines without a time
' are left out.
function ParseLyrics(text as dynamic) as object
    out = []
    if text = invalid then return out
    mark = CreateObject("roRegex", "^\[([0-9]{1,2}):([0-9]{2})(\.[0-9]{1,3})?\](.*)$", "")
    for each raw in text.Split(Chr(10))
        found = mark.Match(raw.Trim())
        if found.Count() = 5
            at = found[1].ToInt() * 60 + found[2].ToInt()
            if found[3] <> "" then at = at + ("0" + found[3]).ToFloat()
            out.Push({ at: at, text: found[4].Trim() })
        end if
    end for
    ' Some have a chorus written once with several times, or a line out of place.
    for i = 1 to out.Count() - 1
        j = i
        while j > 0 and out[j].at < out[j - 1].at
            swap = out[j]
            out[j] = out[j - 1]
            out[j - 1] = swap
            j = j - 1
        end while
    end for
    return out
end function

' The line being sung, -1 before the first.
function LyricAt(lines as object, position as float) as integer
    at = -1
    for i = 0 to lines.Count() - 1
        if lines[i].at > position then exit for
        at = i
    end for
    return at
end function

' --- The equalizer: the full app's presets (player.js) ---

function EqPresets() as object
    return [
        { name: "flat", title: "Flat", bands: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0] }
        { name: "bass boost", title: "Bass Boost", bands: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0] }
        { name: "treble boost", title: "Treble Boost", bands: [0, 0, 0, 0, 0, 0, 2, 4, 5, 6] }
        { name: "vocal", title: "Vocal", bands: [-2, -3, -3, 0, 3, 4, 4, 3, 0, -2] }
        { name: "rock", title: "Rock", bands: [4, 3, 1, -1, -2, 0, 2, 3, 4, 4] }
        { name: "jazz", title: "Jazz", bands: [3, 2, 1, 2, -1, -1, 0, 1, 2, 3] }
        { name: "classical", title: "Classical", bands: [3, 2, 1, 0, 0, 0, -1, -1, -2, -3] }
        { name: "electronic", title: "Electronic", bands: [4, 3, 1, 0, -2, 1, 0, 1, 3, 4] }
        { name: "acoustic", title: "Acoustic", bands: [3, 3, 2, 0, 1, 1, 2, 2, 3, 2] }
        { name: "loudness", title: "Loudness", bands: [6, 4, 0, 0, -2, 0, -1, 2, 5, 6] }
    ]
end function

' What the TV remembered, or Flat. bands only counts for "custom".
function EqFrom(name as dynamic, bands as dynamic) as object
    for each p in EqPresets()
        if p.name = name then return { name: p.name, bands: p.bands }
    end for
    if name = "custom" and bands <> invalid
        out = []
        for each part in bands.Split(",")
            n = part.ToInt()
            if n < -12 then n = -12
            if n > 12 then n = 12
            out.Push(n)
        end for
        if out.Count() = 10 then return { name: "custom", bands: out }
    end if
    return { name: "flat", bands: EqPresets()[0].bands }
end function

' "4,3,1": Join only takes text, and makes nothing of numbers.
function BandsText(bands as object) as string
    parts = []
    for each n in bands
        parts.Push(n.ToStr())
    end for
    return parts.Join(",")
end function

' What the server is asked for: "" when nothing would change.
function EqText(bands as object) as string
    for each n in bands
        if n <> 0 then return BandsText(bands)
    end for
    return ""
end function

' One slider moved.
function EqMoved(bands as object, which as integer, value as integer) as object
    out = []
    out.Append(bands)
    out[which] = value
    return { name: "custom", bands: out }
end function

function EqTrouble() as string
    return "The equalizer couldn't be used for this song, so it plays without."
end function
