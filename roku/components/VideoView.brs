sub init()
    m.video = m.top.findNode("video")
    m.controls = m.top.findNode("controls")
    m.over = m.top.findNode("over")
    m.spinner = m.top.findNode("spinner")
    m.spinner.poster.uri = "pkg:/images/b_loader.png"
    m.video.suppressCaptions = true
    m.video.seekMode = "accurate"
    m.video.observeField("state", "onState")
    m.video.observeField("position", "onPosition")
    m.video.observeField("availableAudioTracks", "setTrack")
    for each pair in [["idle", "doze"], ["saving", "onSaving"], ["scanning", "onScanning"], ["settle", "goThere"], ["countdown", "onCountdown"], ["noteTime", "onNoteTime"]]
        m.top.findNode(pair[0]).observeField("fire", pair[1])
    end for
    m.controls.observeField("action", "onAction")
    m.controls.observeField("touched", "wake")
    m.controls.observeField("at", "onLine")
    m.panel = invalid
    m.asked = 0
    m.muted = false
    m.live = false
    m.playing = false
    m.paused = false
    m.castPaused = false
    m.words = ""
    device = CreateObject("roDeviceInfo")
    answers = { hevc: canPlay(device.CanDecodeVideo({ "codec": "hevc" })) }
    for each codec in ["ac3", "eac3", "dts"]
        answers[codec] = canPlay(device.CanDecodeAudio({ "codec": codec }))
    end for
    m.can = CanList(answers)
    print "hespera: this TV also plays: "; m.can
end sub

function canPlay(answer as dynamic) as boolean
    return answer <> invalid and answer.result = true
end function

' --- Opening a file ---

sub onData()
    if m.live then leave()
    d = m.top.data
    m.info = d.info
    m.server = d.server
    m.file = d.info.file
    m.autoSkip = d.options.autoSkip = "1"
    m.muteAds = d.options.muteAds = "1"
    ' On until switched off, as in the full app.
    m.boost = d.options.boost <> "0"
    ' Boosted, this file wouldn't play.
    m.plain = false
    m.boostAsked = false
    m.live = true
    m.session = invalid
    m.mode = ""
    m.retried = false
    m.aud = 0
    m.subtitle = 0
    m.cues = []
    m.cuesFor = 0
    m.begin = d.begin = true
    ' Where to open; invalid until the server has said where the viewer was.
    m.at = invalid
    m.known = false
    m.opened = 0
    m.pos = 0
    m.saved = -1
    m.told = false
    m.going = invalid
    m.paused = false
    m.castPaused = false
    m.scan = invalid
    m.segment = -1
    m.landed = 0
    m.autoDone = {}
    m.stalls = 0
    m.status = ""
    m.shown = 0
    look = CaptionLook(m.info.captions)
    m.look = look
    m.top.findNode("captionBack").color = look.back
    closePanel()
    drawControls()
    askSession()
end sub

' The server decides how this file reaches this TV.
sub askSession()
    m.asked = m.asked + 1
    m.playing = false
    m.video.control = "stop"
    spin(true)
    m.task = CreateObject("roSGNode", "ApiTask")
    m.task.observeField("response", "onSession")
    m.task.request = { url: m.server + SessionPath(m.file, m.can, m.aud, m.subtitle, m.mode, m.boost and not m.plain), id: m.asked }
    m.task.control = "run"
end sub

sub onSession(event as object)
    answer = event.getData()
    if answer.request.id <> m.asked or not m.live then return
    s = answer.data
    if s = invalid or s.ok <> true
        cantPlay("Couldn't start this", "The server didn't say how to play it. Try again in a moment.")
        return
    end if
    if s.resume_unknown = true and m.at = invalid and not m.begin
        cantPlay("Couldn't start this", "Hespera couldn't read where you were, and starting would lose your place. Try again in a moment.")
        return
    end if
    if DrawnIn(s)
        ' Pinned, so the second answer can't come back the same.
        if s.applied_audio > 0 then m.aud = s.applied_audio
        m.subtitle = -1
        askSession()
        return
    end if
    m.session = s
    m.subtitle = s.applied_subtitle
    if m.subtitle = 0 then m.subtitle = -1
    if m.at = invalid
        m.at = 0.0
        if not m.begin then m.at = s.resume_position_seconds
    end if
    if m.boostAsked and s.boost <> true then say("No dialogue boost here: the file has no sound, or the server's Hespera is too old.")
    m.boostAsked = false
    startPlaying(s)
end sub

sub startPlaying(s as object)
    content = CreateObject("roSGNode", "ContentNode")
    content.url = m.server + s.url
    content.streamFormat = VideoFormat(s)
    content.title = m.info.show
    if m.at > 0 then content.playStart = m.at
    m.known = false
    m.opened = m.at
    m.pos = m.at
    m.saved = -1
    m.going = invalid
    m.heard = 0
    m.began = 0
    m.paused = false
    m.playing = true
    m.trackSet = false
    print "hespera: play "; m.file; " "; s.decision; " boost "; s.boost = true; " from "; m.at
    m.video.content = content
    m.video.control = "play"
    m.top.findNode("saving").control = "start"
    drawControls()
    getCaptions()
    wake()
end sub

function length() as float
    if m.session <> invalid and m.session.duration_seconds > 0 then return m.session.duration_seconds
    return m.video.duration
end function

' A plain file carries all its sound tracks, and the TV picks one by itself.
sub setTrack()
    if m.session = invalid or m.trackSet then return
    wanted = TrackToSet(m.session)
    tracks = m.video.availableAudioTracks
    if wanted = 0 or tracks = invalid or tracks.Count() < wanted then return
    m.trackSet = true
    print "hespera: audio "; wanted; " of "; tracks.Count()
    m.video.audioTrack = tracks[wanted - 1].Track
end sub

' --- While it plays ---

sub onState(event as object)
    if not m.playing then return
    state = event.getData()
    m.status = state
    spin(state = "buffering" and m.scan = invalid)
    if state = "buffering"
        m.stalls = m.stalls + 1
    else if state = "error"
        failed()
    else if state = "finished"
        ended()
    else
        if state = "playing" then setTrack()
        showToggle()
        ' Coming back from a wait leaves them hidden.
        if state <> "playing" or not m.controls.asleep then wake()
    end if
end sub

sub failed()
    print "hespera: can't play "; m.file; " "; m.session.decision; ": "; m.video.errorCode; " "; m.video.errorMsg
    if m.session.boost = true
        ' The boosted copy is one the server makes: the file as it is comes first.
        m.plain = true
        m.at = place()
        say("Playing without dialogue boost: that copy wouldn't play.")
        askSession()
        return
    end if
    mode = RetryMode(m.retried)
    if mode = ""
        cantPlay("This won't play", "The TV couldn't play it, or a converted copy (error " + m.video.errorCode.ToStr() + ").")
        return
    end if
    print "hespera: retry converted "; m.file
    m.retried = true
    m.mode = mode
    m.at = place()
    askSession()
end sub

sub ended()
    duration = length()
    m.playing = false
    spin(false)
    if Watched(m.pos, duration) or m.pos >= duration - 30 then post(duration, true)
    m.top.findNode("saving").control = "stop"
    hideWords()
    if m.info.next > 0 or m.info.nextAirs <> ""
        m.left = 8
        openPanel(UpNextPage(upNextAirs()), "next")
        if m.info.next > 0 then m.top.findNode("countdown").control = "start"
    else
        m.top.action = "back"
    end if
end sub

function upNextAirs() as string
    if m.info.next > 0 then return ""
    return m.info.nextAirs
end function

sub onCountdown()
    m.left = m.left - 1
    if m.panel = invalid or m.showing <> "next"
        m.top.findNode("countdown").control = "stop"
    else if m.left <= 0
        m.top.findNode("countdown").control = "stop"
        m.top.action = "watch:" + m.info.next.ToStr() + ":1"
    else
        m.panel.callFunc("change", { name: "left", text: UpNextText(m.left) })
    end if
end sub

sub onPosition()
    if not m.playing then return
    now = m.video.position
    ' Until a move has landed, the picture still reports the old place.
    if m.going <> invalid
        if m.settling or Abs(now - m.going) > 30 then return
        m.going = invalid
    end if
    if not m.known
        if PlaceKnown(m.opened, now)
            m.known = true
        else
            ' It opened somewhere else: take it there.
            m.began = m.began + 1
            if m.began = 20 and m.status = "playing" then moveTo(m.opened)
            return
        end if
    end if
    stepped = now - m.pos
    if stepped > 0 and stepped <= 3 then m.heard = m.heard + stepped
    ' It plays: a failure much later gets its own retry.
    if m.heard > 60 then m.retried = false
    m.pos = now
    showTime(now)
    showWords()
    lookForSkip()
    if not m.told and Watched(now, length())
        m.told = true
        post(now, true)
    end if
end sub

function place() as float
    if m.scan <> invalid then return m.scan.from
    return m.pos
end function

' --- The saved place ---

sub onSaving()
    save()
end sub

sub save()
    if not m.playing then return
    now = place()
    if not WorthSaving(m.known, m.opened, now, m.saved) then return
    m.saved = now
    post(now, false)
end sub

sub post(position as float, completed as boolean)
    m.top.post = { path: "/tv/playback-progress", body: FormatJson({ file_id: m.file, position_seconds: position, duration_seconds: length(), completed: completed }) }
end sub

sub leave(_unused = invalid as dynamic)
    save()
    m.live = false
    m.playing = false
    m.asked = m.asked + 1
    for each name in ["idle", "saving", "scanning", "settle", "countdown"]
        m.top.findNode(name).control = "stop"
    end for
    m.video.control = "stop"
    hideWords()
    print "hespera: left "; m.file; " at "; m.pos; ", waited "; m.stalls; " times"
end sub

' --- Moving about ---

' Moves the playhead now and the picture a moment later, so a held arrow is one
' move, not twenty.
sub goSoon(position as float)
    if not m.known then return
    if position > length() - 2 then position = length() - 2
    if position < 0 then position = 0
    m.going = position
    m.settling = true
    m.pos = position
    showTime(position)
    hideWords()
    m.top.findNode("settle").control = "stop"
    m.top.findNode("settle").control = "start"
end sub

sub goThere()
    if m.going <> invalid then moveTo(m.going)
end sub

sub moveTo(position as float)
    m.top.findNode("settle").control = "stop"
    m.going = position
    m.settling = false
    m.pos = position
    m.video.autoplayAfterSeek = not m.paused
    m.video.seek = position
end sub

sub restart()
    endScan(false)
    m.landed = 0
    m.autoDone = {}
    m.told = false
    moveTo(0)
end sub

sub toggle()
    if m.scan <> invalid
        endScan(true)
    else if m.paused
        carryOn()
    else
        pause()
        save()
    end if
end sub

sub pause()
    m.paused = true
    m.video.control = "pause"
    showToggle()
    wake()
end sub

sub carryOn()
    m.paused = false
    m.castPaused = false
    m.video.control = "resume"
    showToggle()
    wake()
end sub

' --- Fast forward and rewind ---

sub scan(by as integer)
    if not m.known or not m.playing then return
    if m.scan = invalid
        m.scan = { by: by, tier: 0, from: m.pos, at: m.pos, paused: m.paused }
        m.going = invalid
        m.top.findNode("settle").control = "stop"
        pause()
        hideWords()
        m.top.findNode("scanning").control = "start"
    else if m.scan.by = by
        m.scan.tier = (m.scan.tier + 1) mod 4
    else
        m.scan.by = by
        m.scan.tier = 0
    end if
    showScan()
    wake()
end sub

sub onScanning()
    if m.scan = invalid then return
    m.scan.at = ScanMove(m.scan.at, m.scan.by, m.scan.tier, 0.2, length())
    showScan()
end sub

sub showScan()
    s = m.scan
    showTime(s.at)
    chip = m.top.findNode("scan")
    chip.removeChildrenIndex(chip.getChildCount(), 0)
    icon = "fast-forward"
    if s.by < 0 then icon = "rewind"
    AddShape(chip, "round", Ink("panel"), 0, 0, 180, 42)
    AddShape(chip, "edge", Ink("accent"), 0, 0, 180, 42)
    AddIcon(chip, "b_", icon, "accent", 10, 9, 24)
    AddText(chip, ScanSpeed(ScanTier(s.tier, s.at, s.by, length())).ToStr() + Chr(215) + "   " + LongTime(s.at), 19, true, "text", 42, 0, 132, 42)
    part = 0
    if length() > 0 then part = s.at / length()
    x = 46 + 1030 * part - 90
    if x < 46 then x = 46
    chip.translation = [x, 480]
    chip.visible = true
end sub

' landing: stay where the playhead got to; otherwise go back to where it was.
sub endScan(landing as boolean)
    if m.scan = invalid then return
    s = m.scan
    m.scan = invalid
    m.top.findNode("scanning").control = "stop"
    m.top.findNode("scan").visible = false
    if landing
        m.paused = false
        moveTo(s.at)
        carryOn()
    else
        showTime(s.from)
        if not s.paused then carryOn()
    end if
end sub

' --- Intros and ads ---

sub lookForSkip()
    i = SegmentAt(m.session.skip_segments, m.pos, m.landed)
    if i >= 0 and m.autoSkip and not m.autoDone.DoesExist(i.ToStr())
        m.autoDone[i.ToStr()] = true
        skipTo(i)
        return
    end if
    if i = m.segment then return
    m.segment = i
    showSkip()
    hush()
end sub

sub skipTo(i as integer)
    s = m.session.skip_segments[i]
    print "hespera: skip "; s.kind; " to "; s.end
    m.landed = s.end
    m.segment = -1
    showSkip()
    hush()
    moveTo(s.end)
end sub

' With the buttons away it floats over the picture and OK presses it; with them
' up it is one of them.
sub showSkip()
    drawControls()
    float_ = m.top.findNode("skip")
    float_.removeChildrenIndex(float_.getChildCount(), 0)
    m.controls.sleepAction = "video:toggle"
    if m.segment >= 0
        m.controls.sleepAction = "video:skip"
        spot = DrawItem(float_, SmallButton(SkipName(m.session.skip_segments[m.segment]), "skip-forward", "", "player"), 0, "")
        PaintItem(spot, true)
    end if
    float_.visible = m.segment >= 0 and m.controls.asleep
end sub

sub hush()
    ad = false
    if m.segment >= 0 then ad = m.session.skip_segments[m.segment].kind = "commercial"
    m.video.mute = m.muted or (ad and m.muteAds)
end sub

' --- Subtitles ---

sub getCaptions()
    hideWords()
    if m.subtitle < 1
        m.cues = []
        m.cuesFor = 0
        return
    end if
    if m.cuesFor = m.subtitle then return
    m.cues = []
    m.cuesFor = m.subtitle
    m.captionTask = CreateObject("roSGNode", "ApiTask")
    m.captionTask.observeField("response", "onCaptions")
    m.captionTask.request = { url: m.server + "/stream/tv-subtitles/" + m.file.ToStr() + "?track=" + m.subtitle.ToStr(), captions: true, file: m.file, track: m.subtitle }
    m.captionTask.control = "run"
end sub

sub onCaptions(event as object)
    answer = event.getData()
    if not m.live or answer.request.file <> m.file or answer.request.track <> m.cuesFor then return
    if answer.cues = invalid or answer.cues.Count() = 0
        print "hespera: no subtitles from "; answer.request.url; " "; answer.code
        m.cuesFor = 0
        say("Subtitles didn't load")
        return
    end if
    m.cues = answer.cues
    showWords()
end sub

sub showWords()
    text = ""
    if m.scan = invalid and m.going = invalid and m.playing then text = CueText(m.cues, m.pos)
    if text = m.words then return
    m.words = text
    group = m.top.findNode("captions")
    group.visible = text <> ""
    if text = "" then return
    rows = m.top.findNode("words")
    rows.removeChildrenIndex(rows.getChildCount(), 0)
    ' A label for each line: one label would need to be told its width to centre
    ' them, and the box behind is as wide as the longest.
    labels = []
    longest = 0
    tall = 4
    for each row in text.Split(Chr(10))
        label = rows.CreateChild("Label")
        label.font = FontFor(m.look.size, false, row)
        label.color = "0xFFFFFFFF"
        label.horizAlign = "center"
        label.text = row
        if label.boundingRect().width > 1120
            label.width = 1120
            label.wrap = true
        end if
        size = label.boundingRect()
        label.translation = [12, tall]
        tall = tall + size.height
        if size.width > longest then longest = size.width
        labels.Push(label)
    end for
    for each label in labels
        label.width = longest
    end for
    back = m.top.findNode("captionBack")
    back.width = longest + 24
    back.height = tall + 4
    placeWords()
end sub

sub placeWords()
    back = m.top.findNode("captionBack")
    under = 689
    if not m.controls.asleep then under = 462
    if m.controls.at = "cast" then under = 280
    m.top.findNode("captions").translation = [Int((1280 - back.width) / 2), Int(under - m.look.raise - back.height)]
end sub

sub hideWords()
    m.words = ""
    m.top.findNode("captions").visible = false
end sub

' --- What is on the screen ---

sub drawControls()
    s = {
        title: m.info.show + " " + Chr(8212) + " " + m.info.line, cast: m.info.cast, next: m.info.next > 0
        skip: "", toggle: "pause", subtitle: "Off", audio: "Default", segments: false, ads: false
        autoSkip: m.autoSkip, muteAds: m.muteAds, muted: m.muted, boost: false
    }
    if m.paused then s.toggle = "play"
    if m.session <> invalid
        s.boost = m.session.boost = true
        s.subtitle = PickedName(m.session.subtitle_tracks, m.subtitle, "Subtitle", "Off")
        heard = m.session.applied_audio
        if heard = 0 then heard = TrackToSet(m.session)
        if heard = 0 then heard = 1
        s.audio = PickedName(m.session.audio_tracks, heard, "Audio", "Default")
        if m.session.skip_segments <> invalid then s.segments = m.session.skip_segments.Count() > 0
        s.ads = HasAds(m.session.skip_segments)
        if m.segment >= 0 then s.skip = SkipName(m.session.skip_segments[m.segment])
    end if
    page = VideoControls(s)
    if m.controls.data = invalid
        m.controls.sleepAction = "video:toggle"
        m.controls.data = { page: page, server: m.server }
    else
        m.controls.callFunc("renew", page)
    end if
    showTime(m.pos)
end sub

sub showTime(position as float)
    m.shown = position
    if m.controls.asleep then return
    duration = length()
    part = 0
    if duration > 0 then part = position / duration
    m.controls.callFunc("seekTo", part)
    m.controls.callFunc("change", { name: "time", text: LongTime(position) + " / " + LongTime(duration) })
end sub

sub showToggle()
    icon = "pause"
    if m.paused then icon = "play"
    m.controls.callFunc("change", { name: "toggle", icon: icon })
end sub

sub spin(on as boolean)
    m.spinner.visible = on
    m.spinner.control = "stop"
    if on then m.spinner.control = "start"
end sub

sub say(text as string)
    note = m.top.findNode("note")
    note.removeChildrenIndex(note.getChildCount(), 0)
    label = AddText(note, text, 19, true, "warn", 16, 0, 0, 42)
    back = AddShape(note, "round", Ink("panel"), 0, 0, label.boundingRect().width + 32, 42)
    note.insertChild(back, 0)
    note.visible = true
    m.top.findNode("noteTime").control = "stop"
    m.top.findNode("noteTime").control = "start"
end sub

sub onNoteTime()
    m.top.findNode("note").visible = false
end sub

sub wake()
    ' A message has the only ring; the buttons under it would show a second one.
    if m.panel <> invalid and m.showing <> "tracks" then return
    if m.controls.asleep
        m.controls.asleep = false
        showTime(m.shown)
        m.top.findNode("skip").visible = false
        fadeTo(1)
        if m.words <> "" then placeWords()
    end if
    m.top.findNode("idle").control = "stop"
    m.top.findNode("idle").control = "start"
end sub

sub doze()
    if m.controls.asleep or m.panel <> invalid or m.paused or m.scan <> invalid or not m.playing then return
    m.controls.asleep = true
    m.top.findNode("skip").visible = m.segment >= 0
    fadeTo(0)
    if m.words <> "" then placeWords()
end sub

sub fadeTo(seen as float)
    m.top.findNode("fade").control = "stop"
    m.top.findNode("fadePath").keyValue = [m.controls.opacity, seen]
    m.top.findNode("fade").control = "start"
end sub

' Reading the cast pauses the picture; leaving it resumes only that pause.
sub onLine()
    if m.controls.at = "cast"
        if m.playing and not m.paused
            pause()
            m.castPaused = true
        end if
    else if m.castPaused
        carryOn()
    end if
    if m.words <> "" then placeWords()
end sub

' --- Buttons ---

sub onAction(event as object)
    action = event.getData()
    parts = action.Split(":")
    kind = parts[0]
    if kind = "video"
        press(parts[1])
    else if kind = "seek"
        endScan(false)
        goSoon(m.pos + parts[1].ToInt())
    else if kind = "sub"
        picked = parts[1].ToInt()
        closePanel()
        m.subtitle = picked
        if picked = 0 then m.subtitle = -1
        remember("sub", picked)
        getCaptions()
        drawControls()
    else if kind = "audio"
        closePanel()
        remember("audio", parts[1].ToInt())
        m.aud = parts[1].ToInt()
        openAgain()
    else
        m.top.action = action
    end if
end sub

sub press(what as string)
    if what = "close"
        closePanel()
    else if what = "retry"
        m.retried = false
        closePanel()
        askSession()
    else if what = "next"
        if m.info.next > 0 then m.top.action = "watch:" + m.info.next.ToStr() + ":1"
    else if not m.playing or m.session = invalid
        ' Nothing below works before the picture is there.
        return
    else if what = "toggle"
        toggle()
    else if what = "rewind"
        scan(-1)
    else if what = "forward"
        scan(1)
    else if what = "prev"
        if place() > 10 or m.info.prev = 0
            restart()
        else
            m.top.action = "watch:" + m.info.prev.ToStr() + ":1"
        end if
    else if what = "skip"
        if m.segment >= 0 then skipTo(m.segment)
    else if what = "subs"
        openPanel(TracksPage("sub", m.session.subtitle_tracks, offIsZero(m.subtitle)), "tracks")
    else if what = "audio"
        heard = m.session.applied_audio
        if heard = 0 then heard = TrackToSet(m.session)
        if heard = 0 then heard = 1
        openPanel(TracksPage("audio", m.session.audio_tracks, heard), "tracks")
    else if what = "autoskip"
        m.autoSkip = not m.autoSkip
        m.top.option = { name: "autoSkip", value: Flag(m.autoSkip).ToStr() }
        drawControls()
    else if what = "muteads"
        m.muteAds = not m.muteAds
        m.top.option = { name: "muteAds", value: Flag(m.muteAds).ToStr() }
        hush()
        drawControls()
    else if what = "boost"
        m.boost = m.session.boost <> true
        m.boostAsked = m.boost
        m.plain = false
        m.top.option = { name: "boost", value: Flag(m.boost).ToStr() }
        openAgain()
    else if what = "mute"
        m.muted = not m.muted
        hush()
        drawControls()
    else if what = "reload"
        openAgain()
    end if
end sub

function offIsZero(track as integer) as integer
    if track < 0 then return 0
    return track
end function

' The same file from the same place, with what was just picked.
sub openAgain()
    endScan(false)
    save()
    m.at = place()
    askSession()
end sub

' The show keeps the choice, for this episode and the next.
sub remember(kind as string, ordinal as integer)
    m.top.post = { path: "/tv/track-choice", form: "file=" + m.file.ToStr() + "&kind=" + kind + "&ord=" + ordinal.ToStr() }
end sub

sub cantPlay(title as string, message as string)
    m.playing = false
    spin(false)
    hideWords()
    openPanel(CantPlayPage(title, message), "trouble")
end sub

sub openPanel(page as object, showing as string)
    m.showing = showing
    if showing <> "tracks"
        m.controls.asleep = true
        m.top.findNode("skip").visible = false
        fadeTo(0)
    end if
    m.panel = m.over.CreateChild("PageView")
    m.panel.data = { page: page, server: "" }
    m.panel.observeField("action", "onAction")
    ' The panel this one replaces may hold the focus, and takes it along when it goes.
    if m.top.isInFocusChain() then m.panel.callFunc("takeFocus")
    m.over.removeChildrenIndex(m.over.getChildCount() - 1, 0)
end sub

sub closePanel()
    if m.panel = invalid then return
    held = m.top.isInFocusChain()
    m.panel = invalid
    if held then m.controls.callFunc("takeFocus")
    m.over.removeChildrenIndex(m.over.getChildCount(), 0)
    wake()
end sub

sub takeFocus(_unused = invalid as dynamic)
    if m.panel <> invalid
        m.panel.callFunc("takeFocus")
    else
        m.controls.callFunc("takeFocus")
    end if
    wake()
end sub

' --- The remote ---

' The music's keys stop here: only the video listens while it is open.
function onKeyEvent(key as string, press_ as boolean) as boolean
    if not press_ then return false
    if key = "back"
        if m.panel <> invalid and m.showing = "tracks"
            closePanel()
            return true
        else if m.scan <> invalid
            endScan(false)
            return true
        end if
        return false
    end if
    if m.panel <> invalid then return true
    if key = "play"
        press("toggle")
    else if key = "fastforward"
        press("forward")
    else if key = "rewind"
        press("rewind")
    else if key = "replay"
        if m.playing and m.scan = invalid then goSoon(m.pos - 10)
        wake()
    end if
    return true
end function
