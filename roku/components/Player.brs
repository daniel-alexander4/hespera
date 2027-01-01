sub init()
    m.audio = m.top.findNode("audio")
    m.audio.observeField("state", "onState")
    m.audio.observeField("position", "onPosition")
    m.audio.observeField("duration", "onDuration")
    m.tracks = []
    m.failures = 0
    m.heard = 0
    m.last = 0
    m.playing = false
    ' A song picked with Next or Previous that isn't asked for yet.
    m.settling = false
    m.settle = m.top.findNode("settle")
    m.settle.observeField("fire", "onSettled")
    ' The equalizer as the server is asked for it, "" for Flat.
    m.eqText = ""
    m.top.eq = EqFrom("flat", invalid)
    m.top.lyricsPicks = {}
    m.top.findNode("eqWait").observeField("fire", "onEqSettled")
    ' What the song playing was opened with.
    m.opened = ""
    ' Copies the server has ready, and the requests for those it is making.
    m.copies = {}
    m.making = {}
    ' The copy this song waits for; the one it was refused; the one made ahead.
    m.waiting = ""
    m.refused = ""
    m.ahead = ""
    ' Where a song that was opened again has to get back to, -1 for none.
    m.landing = -1.0
    m.tries = 0
end sub

sub onPlay()
    report(false)
    ' Read once: each read of a field copies the whole queue.
    play = m.top.play
    m.tracks = play.tracks
    m.top.count = m.tracks.Count()
    m.failures = 0
    m.top.notice = ""
    startTrack(play.index)
end sub

' soon: the song shows at once and is asked for a moment later, so that pressing
' Next five times opens one song, not five.
sub startTrack(index as integer, soon = false as boolean)
    m.steps = StartSteps("song change")
    m.settle.control = "stop"
    m.settling = false
    m.heard = 0
    m.last = 0
    m.waiting = ""
    m.refused = ""
    landed()
    m.top.position = 0
    m.top.duration = 0
    Took(m.steps, "clock")
    if index < 0 or index >= m.tracks.Count()
        finish()
        return
    end if
    m.playing = true
    m.top.index = index
    Took(m.steps, "place")
    m.top.track = m.tracks[index]
    Took(m.steps, "page")
    m.top.status = "buffering"
    if soon
        m.settling = true
        m.settle.control = "start"
    else
        openTrack()
    end if
    Took(m.steps, "sound")
    EndSteps(m.steps)
end sub

sub onSettled()
    if not m.settling then return
    m.settling = false
    m.steps = StartSteps("opening a song")
    openTrack()
    Took(m.steps, "sound")
    EndSteps(m.steps)
end sub

sub openTrack()
    track = m.tracks[m.top.index]
    key = copyKey(track)
    if m.eqText = "" or m.refused = key
        openFile(track, "", 0)
    else if m.copies[key] = true
        openFile(track, m.eqText, 0)
    else
        ' Opened before its copy is there, it would look like a song that won't play.
        m.settling = true
        m.waiting = key
        m.audio.control = "stop"
        prepare(track)
    end if
end sub

' eq is "" for the file itself. from is where to go on, for a song that was playing.
sub openFile(track as object, eq as string, from as float)
    m.opened = eq
    content = CreateObject("roSGNode", "ContentNode")
    content.url = m.top.server + "/stream/track/" + track.id.ToStr()
    format = StreamFormat(track.mime)
    if eq <> ""
        content.url = content.url + "?eq=" + eq
        format = "mp3"
        if m.top.notice = EqTrouble() then m.top.notice = ""
    end if
    content.title = track.title
    if format <> "" then content.streamFormat = format
    landed()
    if from > 2
        ' Silent until it is back where it was, or its beginning would be heard.
        m.landing = from
        m.last = from
        m.tries = 0
        m.audio.mute = true
        m.audio.control = "stop"
        setTick()
        print "hespera: equalizer "; eq; " at "; from
    end if
    m.audio.content = content
    m.audio.control = "play"
end sub

' --- The equalizer: the server makes a copy of the song with it ---

function copyKey(track as object) as string
    return track.id.ToStr() + "|" + m.eqText
end function

sub prepare(track as object)
    key = copyKey(track)
    if m.copies[key] = true or m.making[key] <> invalid then return
    task = CreateObject("roSGNode", "ApiTask")
    task.observeField("response", "onCopy")
    task.request = { url: m.top.server + "/music/eq/prepare", form: "track_id=" + track.id.ToStr() + "&eq=" + m.eqText, key: key }
    m.making[key] = task
    task.control = "run"
end sub

sub onCopy(event as object)
    answer = event.getData()
    key = answer.request.key
    m.making.Delete(key)
    if answer.code = 204 then m.copies[key] = true
    ' It may be for the next song, or for a setting since changed.
    if not m.playing or key <> copyKey(m.tracks[m.top.index]) then return
    if answer.code <> 204
        m.refused = key
        m.top.notice = EqTrouble()
        if answer.code = 404 then m.top.notice = "The equalizer needs a newer Hespera on the server."
    end if
    if m.waiting = key
        m.waiting = ""
        m.settling = false
        openTrack()
    else
        catchUp()
    end if
end sub

' Gives the song that is playing the equalizer that was picked, once its copy is
' there. Until then it plays on as it is.
sub catchUp()
    if not m.playing or m.settling or m.landing >= 0 or m.top.status = "paused" then return
    track = m.tracks[m.top.index]
    key = copyKey(track)
    want = m.eqText
    if m.refused = key then want = ""
    if want = m.opened then return
    if want <> "" and m.copies[key] <> true
        prepare(track)
        return
    end if
    now = m.top.position
    ' Not worth the break in the sound.
    if m.top.duration > 0 and now > m.top.duration - 5 then return
    openFile(track, want, now)
end sub

sub recallEq(eq as object)
    m.top.eq = eq
    m.eqText = EqText(eq.bands)
end sub

sub onPickEq()
    picked = m.top.pickEq
    m.top.eq = { name: picked.name, bands: picked.bands }
    wait_ = m.top.findNode("eqWait")
    wait_.control = "stop"
    wait_.duration = 0.4
    if picked.soon = true then wait_.duration = 1.5
    wait_.control = "start"
end sub

sub onEqSettled()
    eq = m.top.eq
    m.top.option = { name: "musicEq", value: eq.name }
    if eq.name = "custom" then m.top.option = { name: "musicEqBands", value: BandsText(eq.bands) }
    text = EqText(eq.bands)
    if text = m.eqText then return
    m.eqText = text
    m.refused = ""
    if m.waiting <> ""
        m.waiting = ""
        m.settling = false
        openTrack()
    else
        catchUp()
    end if
end sub

' The song that is likely next has its copy made while this one plays.
sub lookAhead()
    if m.eqText = "" or m.opened <> m.eqText or m.heard < 3 or m.top.index + 1 >= m.tracks.Count() then return
    track = m.tracks[m.top.index + 1]
    key = copyKey(track)
    if m.ahead = key then return
    m.ahead = key
    prepare(track)
end sub

sub setTick()
    m.audio.notificationInterval = 1
    if m.top.closely or m.landing >= 0 then m.audio.notificationInterval = 0.25
end sub

sub landed()
    if m.landing < 0 then return
    m.landing = -1.0
    m.audio.mute = false
    setTick()
end sub

' A song opened again starts at its beginning: it is sent to its place, more
' than once if need be, since the first time may come before it can move.
sub land(now as float)
    if Abs(now - m.landing) < 4
        m.last = now
        landed()
        catchUp()
        return
    end if
    m.tries = m.tries + 1
    if m.tries > 24
        print "hespera: never got back to "; m.landing; ", at "; now
        m.last = now
        landed()
    else if m.tries mod 4 = 1
        m.audio.seek = m.landing
    end if
end sub

' The end of the queue, or a stop. The last song stays on show.
sub finish()
    m.settle.control = "stop"
    m.settling = false
    m.playing = false
    m.waiting = ""
    landed()
    m.audio.control = "stop"
    m.top.status = "stopped"
end sub

sub onState(event as object)
    ' While a pick settles the song before it is still heard, and says nothing.
    if not m.playing or m.settling then return
    state = event.getData()
    if state = "finished"
        report(true)
        startTrack(m.top.index + 1)
    else if state = "error"
        failed()
    else if state = "playing" or state = "paused" or state = "buffering"
        m.top.status = state
        ' The equalizer may have been changed while it was paused.
        if state = "playing" then catchUp()
    end if
end sub

sub failed()
    track = m.tracks[m.top.index]
    print "hespera: can't play "; track.id; " "; track.title; ": "; m.audio.errorCode; " "; m.audio.errorMsg
    if m.opened <> ""
        ' Its copy: the song itself may well play.
        m.refused = copyKey(track)
        m.top.notice = EqTrouble()
        openFile(track, "", m.top.position)
        return
    end if
    report(false)
    m.failures = m.failures + 1
    if ShouldStopAfter(m.failures)
        m.top.notice = "Stopped: three songs in a row wouldn't play."
        finish()
        return
    end if
    m.top.notice = "Skipped " + track.title + ": it wouldn't play."
    startTrack(m.top.index + 1)
end sub

sub onPosition()
    if not m.playing or m.settling then return
    now = m.audio.position
    if m.landing >= 0
        land(now)
        return
    end if
    ' Only time that passed is listening; a seek is a jump.
    stepped = now - m.last
    if stepped > 0 and stepped <= 3
        m.heard = m.heard + stepped
        ' Told to play while it plays, the TV's sound node says nothing (after
        ' Next), nor about a length equal to the last song's.
        if m.top.status = "buffering" then m.top.status = "playing"
        if m.top.duration <= 0 then m.top.duration = m.audio.duration
    end if
    m.last = now
    m.top.position = now
    if m.heard >= 2 then m.failures = 0
    lookAhead()
end sub

sub onDuration()
    if m.settling then return
    m.top.duration = m.audio.duration
end sub

' Each listen is reported once: heard goes back to 0.
sub report(completed as boolean)
    if not m.playing then return
    ms = Int(m.heard * 1000)
    m.heard = 0
    if not ShouldReport(ms, completed) then return
    m.top.listened = { track_id: m.tracks[m.top.index].id, played_ms: ms, completed: completed, source: "roku" }
end sub

sub onCommand()
    command = m.top.command
    if m.tracks.Count() = 0 then return
    if command = "toggle"
        if not m.playing
            m.failures = 0
            m.top.notice = ""
            startTrack(m.top.index)
        else if m.settling
            finish()
        else if m.top.status = "paused"
            m.audio.control = "resume"
        else
            m.audio.control = "pause"
        end if
    else if command = "next"
        report(false)
        if m.top.index + 1 < m.tracks.Count() then startTrack(m.top.index + 1, true)
    else if command = "prev"
        if m.top.position > 5 or m.top.index = 0
            seekTo(0)
        else
            report(false)
            startTrack(m.top.index - 1, true)
        end if
    else if command = "stop"
        report(false)
        finish()
    end if
end sub

sub onJump()
    if m.tracks.Count() = 0 then return
    report(false)
    m.failures = 0
    m.top.notice = ""
    startTrack(m.top.jump)
end sub

sub onSeekBy()
    seekTo(m.top.position + m.top.seekBy)
end sub

sub seekTo(seconds as float)
    if not m.playing or m.top.duration <= 0 then return
    if seconds > m.top.duration - 2 then seconds = m.top.duration - 2
    if seconds < 0 then seconds = 0
    m.last = seconds
    m.top.position = seconds
    if m.landing >= 0 then m.landing = seconds
    m.audio.seek = seconds
end sub
