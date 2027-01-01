' What the video player decides, free of SceneGraph like logic.brs.

' What this TV can play, as the server's ?can= wants it. The app asks the device
' about each (VideoView.brs) and passes the answers.
function CanList(answers as object) as string
    out = ""
    for each codec in ["hevc", "ac3", "eac3", "dts"]
        if answers[codec] = true
            if out <> "" then out = out + ","
            out = out + codec
        end if
    end for
    return out
end function

' aud and sub are 1-based, 0 leaves the choice to the server; sub -1 is off.
function SessionPath(file as integer, can as string, aud as integer, subtitle as integer, mode as string, boost as boolean) as string
    path = "/tv/playback-session?client=roku&file=" + file.ToStr() + "&can=" + can.Replace(",", "%2C")
    if aud > 0 then path = path + "&aud=" + aud.ToStr()
    if subtitle <> 0 then path = path + "&sub=" + subtitle.ToStr()
    if mode <> "" then path = path + "&mode=" + mode
    if boost then path = path + "&boost=1"
    return path
end function

function VideoFormat(session as object) as string
    if session.protocol = "hls" then return "hls"
    if session.container = "mkv" then return "mkv"
    return "mp4"
end function

' The server draws picture subtitles into the video, and that stream can't be
' moved about in: it is asked again without them.
function DrawnIn(session as object) as boolean
    if session.applied_subtitle < 1 or session.subtitle_tracks = invalid then return false
    for each t in session.subtitle_tracks
        if t.ordinal = session.applied_subtitle then return t.text <> true
    end for
    return false
end function

' The sound track to set on the Video node, or 0 when the file has only one or
' the server already picked it while converting.
function TrackToSet(session as object) as integer
    if session.protocol = "hls" or session.audio_tracks = invalid or session.audio_tracks.Count() < 2 then return 0
    if session.applied_audio > 0 then return session.applied_audio
    for each t in session.audio_tracks
        if t.default = true then return t.ordinal
    end for
    return 1
end function

' The one retry asks for a converted copy. Empty when it has been used.
function RetryMode(retried as boolean) as string
    if retried then return ""
    return "transcode"
end function

' --- The saved place ---

' The Video node can report 0 before it reaches the place it was told to open at.
function PlaceKnown(start as float, position as float) as boolean
    return position > 0 and position >= start - 30
end function

' Nothing is saved until the place is known and the opening has been left, so
' opening a file and leaving again never moves the saved place.
function WorthSaving(known as boolean, opened as float, position as float, last as float) as boolean
    if not known then return false
    if Abs(position - opened) < 1 and last < 0 then return false
    return Abs(position - last) >= 1
end function

function Watched(position as float, duration as float) as boolean
    return duration > 0 and position >= duration * 0.9
end function

' --- Scanning ---

function ScanSpeed(tier as integer) as integer
    return [2, 8, 32, 128][tier]
end function

' Near the edge it heads for, scanning slows: the seconds left, and the
' highest speed allowed there.
function ScanEase() as object
    return [[60, 0], [120, 1], [300, 2]]
end function

function ScanTier(tier as integer, position as float, by as integer, duration as float) as integer
    room = position
    if by > 0 then room = duration - position
    for each mark in ScanEase()
        if room <= mark[0] and tier > mark[1] then return mark[1]
    end for
    return tier
end function

' Where the playhead is after seconds of scanning. It stops on a mark rather than
' crossing it, so each stretch starts at its own speed.
function ScanMove(position as float, by as integer, tier as integer, seconds as float, duration as float) as float
    room = position
    if by > 0 then room = duration - position
    stepped = ScanSpeed(ScanTier(tier, position, by, duration)) * seconds
    for each mark in ScanEase()
        if room > mark[0] and room - stepped < mark[0] then stepped = room - mark[0]
    end for
    position = position + by * stepped
    if position > duration - 1 then position = duration - 1
    if position < 0 then position = 0
    return position
end function

' --- Intros, recaps and ads ---

' The stretch position is in, or -1. landed is the end of the last one skipped:
' a skip can land a little short of it, and must not be offered again.
function SegmentAt(segments as dynamic, position as float, landed as float) as integer
    if segments = invalid then return -1
    for i = 0 to segments.Count() - 1
        s = segments[i]
        if position >= s.start and position < s.end - 0.5
            if not (landed > 0 and s.end <= landed + 0.5 and position > landed - 15) then return i
        end if
    end for
    return -1
end function

function SkipName(segment as object) as string
    if segment.kind = "recap" then return "Skip recap"
    if segment.kind = "commercial" then return "Skip commercial"
    return "Skip " + LCase(segment.kind)
end function

function HasAds(segments as dynamic) as boolean
    if segments = invalid then return false
    for each s in segments
        if s.kind = "commercial" then return true
    end for
    return false
end function

' --- Subtitles ---

' WebVTT as { from, to, text } in the order it is shown. Styling is dropped.
function ParseVtt(text as string) as object
    cues = []
    tags = CreateObject("roRegex", "<[^>]*>|\{\\[^}]*\}", "")
    cue = invalid
    for each line in text.Split(Chr(10))
        arrow = Instr(1, line, "-->")
        if arrow > 0
            rest = Mid(line, arrow + 3).Trim().Split(" ")
            cue = { from: VttSeconds(Left(line, arrow - 1)), to: VttSeconds(rest[0]), text: "" }
        else if cue <> invalid
            if line.Trim() = ""
                if cue.text <> "" then cues.Push(cue)
                cue = invalid
            else
                line = tags.ReplaceAll(line, "").Replace("&lt;", "<").Replace("&gt;", ">").Replace("&nbsp;", " ").Replace("&amp;", "&").Trim()
                if line <> ""
                    if cue.text <> "" then cue.text = cue.text + Chr(10)
                    cue.text = cue.text + line
                end if
            end if
        end if
    end for
    if cue <> invalid and cue.text <> "" then cues.Push(cue)
    return cues
end function

' "01:02:03.456" or "02:03.456".
function VttSeconds(text as string) as float
    total = 0.0
    for each part in text.Trim().Split(":")
        total = total * 60 + Val(part)
    end for
    return total
end function

' The words on screen at a time, "" for none. cues are in order of from; a few
' may overlap.
function CueText(cues as object, at as float) as string
    low = 0
    high = cues.Count()
    while low < high
        middle = Int((low + high) / 2)
        if cues[middle].from <= at then low = middle + 1 else high = middle
    end while
    text = ""
    for i = low - 5 to low - 1
        if i >= 0
            if cues[i].to > at
                if text <> "" then text = text + Chr(10)
                text = text + cues[i].text
            end if
        end if
    end for
    return text
end function

' The look picked in Settings, in the app's own sizes.
function CaptionLook(picked as object) as object
    scale = { small: 0.85, normal: 1.0, large: 1.25, xlarge: 1.5 }[picked.size]
    if scale = invalid then scale = 1.0
    back = { none: "0x00000000", translucent: "0x00000099", solid: "0x000000E6" }[picked.background]
    if back = invalid then back = "0x00000099"
    raise = { normal: 0, raised: 52, high: 104 }[picked.position]
    if raise = invalid then raise = 0
    return { size: Int(33 * scale), back: back, raise: raise }
end function

' "4:05", "1:02:03".
function LongTime(seconds as float) as string
    total = Int(seconds)
    if total < 3600 then return FormatTime(total)
    rest = FormatTime(total mod 3600)
    if Len(rest) < 5 then rest = "0" + rest
    return Int(total / 3600).ToStr() + ":" + rest
end function
