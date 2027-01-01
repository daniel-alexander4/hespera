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
    content = CreateObject("roSGNode", "ContentNode")
    content.url = m.top.server + "/stream/track/" + track.id.ToStr()
    content.title = track.title
    format = StreamFormat(track.mime)
    if format <> "" then content.streamFormat = format
    m.audio.content = content
    m.audio.control = "play"
end sub

' The end of the queue, or a stop. The last song stays on show.
sub finish()
    m.settle.control = "stop"
    m.settling = false
    m.playing = false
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
    end if
end sub

sub failed()
    track = m.tracks[m.top.index]
    print "hespera: can't play "; track.id; " "; track.title; ": "; m.audio.errorCode; " "; m.audio.errorMsg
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
    m.audio.seek = seconds
end sub
