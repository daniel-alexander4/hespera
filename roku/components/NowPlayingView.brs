sub init()
    m.controls = m.top.findNode("controls")
    m.over = m.top.findNode("over")
    m.shade = m.top.findNode("shade")
    m.idle = m.top.findNode("idle")
    column = m.top.findNode("words")
    m.title = AddText(column, "", 62, true, "text", 0, 0, 768, 0)
    m.title.wrap = true
    m.title.maxLines = 2
    m.artist = AddText(column, "", 37, false, "text", 0, 0, 768, 0)
    m.album = AddText(column, "", 24, false, "muted", 0, 0, 768, 0)
    m.notice = AddText(column, "", 18, false, "warn", 0, 0, 768, 0)
    sheet = m.top.findNode("lyrics")
    AddShape(sheet, "round", Ink("card"), 0, 0, 1218, 215)
    AddShape(sheet, "edge", Ink("border"), 0, 0, 1218, 215)
    m.sung = AddText(sheet, "", 42, true, "text", 30, 18, 1158, 120, "center")
    m.sung.wrap = true
    m.sung.maxLines = 2
    m.coming = AddText(sheet, "", 27, false, "muted", 30, 148, 1158, 44, "center")
    ' Whether lyrics are on for this song, its timed lines, and the one showing.
    m.lyricsOn = false
    m.lines = []
    m.at = -2
    m.asked = 0
    m.second = -1
    m.panel = invalid
    m.covered = ""
    m.later = m.top.findNode("later")
    m.later.observeField("fire", "onLater")
    m.controls.observeField("action", "onAction")
    m.controls.observeField("touched", "wake")
    m.idle.observeField("fire", "doze")
end sub

' Once for each page: run again, it adds its watchers again. As the player
' field's onChange it ran every second on a TV, 180 redraws a second after 3
' minutes, until the TV stopped the app.
sub follow(_unused = invalid as dynamic)
    player = m.top.player
    player.observeFieldScoped("track", "onTrack")
    player.observeFieldScoped("status", "onStatus")
    player.observeFieldScoped("position", "onTime")
    player.observeFieldScoped("duration", "onTime")
    player.observeFieldScoped("notice", "onNotice")
    player.observeFieldScoped("eq", "onEq")
    m.eqName = player.eq.name
    m.eqLit = m.eqName <> "flat"
    drawControls()
    onTrack()
    onLater()
    onStatus()
    onTime()
    onNotice()
end sub

sub say(label as object, text as string, size as integer, bold as boolean)
    label.font = FontFor(size, bold, text)
    label.text = text
end sub

sub onTrack()
    player = m.top.player
    track = player.track
    if track = invalid then return
    say(m.title, track.title, 62, true)
    say(m.artist, track.artist, 37, false)
    say(m.album, track.album, 24, false)
    dropLyrics()
    onNotice()
    ' The cover and the lyrics wait until the pressing stops.
    m.later.control = "stop"
    m.later.control = "start"
    ' Never opened anew: that would throw whoever is looking through it back to
    ' this song. Nor redrawn whole: 500 rows took half a second, for two marks.
    if m.panel <> invalid and m.showing = "queue"
        m.panel.callFunc("remark", QueueChange(m.queue, m.listed, player.index))
        m.listed = player.index
    end if
end sub

sub onLater()
    drawCover()
    askLyrics()
end sub

sub drawCover()
    track = m.top.player.track
    if track = invalid then return
    m.later.control = "stop"
    art = "/art/album/" + track.albumId.ToStr()
    if art = m.covered then return
    m.covered = art
    m.steps = StartSteps("cover")
    cover = m.top.findNode("cover")
    cover.removeChildrenIndex(cover.getChildCount(), 0)
    Took(m.steps, "old one")
    spot = DrawItem(cover, { kind: "picture", art: art, icon: "disc", w: 408, h: 403 }, 0, m.top.player.server)
    spot.corners.blendColor = GradientAt(54)
    Took(m.steps, "new one")
    EndSteps(m.steps)
end sub

sub onStatus()
    status = m.top.player.status
    icon = "pause"
    if status = "paused" or status = "stopped" then icon = "play"
    m.controls.callFunc("change", { name: "toggle", icon: icon })
    ' One song following another leaves them hidden.
    if icon = "play" or not m.controls.asleep then wake()
end sub

' What is on is lit. Drawn anew, so the ring stays and the time is put back.
sub drawControls()
    icon = "pause"
    status = m.top.player.status
    if status = "paused" or status = "stopped" then icon = "play"
    page = ControlsPage({ lyrics: m.lyricsOn, eq: m.top.player.eq.name <> "flat", icon: icon })
    if m.controls.data = invalid
        m.controls.data = { page: page, server: "" }
    else
        m.controls.callFunc("renew", page)
    end if
    m.second = -1
    onTime()
end sub

sub onTime()
    player = m.top.player
    if m.lines.Count() > 0 then sing(player.position)
    if m.controls.asleep then return
    ' The clock shows whole seconds; with lyrics the place comes more often.
    second = Int(player.position) * 100000 + Int(player.duration)
    if second = m.second then return
    m.second = second
    text = FormatTime(player.position)
    part = 0
    if player.duration > 0
        part = player.position / player.duration
        text = text + " / " + FormatTime(player.duration)
    else
        text = text + " / " + Chr(8211) + ":" + Chr(8211) + Chr(8211)
    end if
    m.controls.callFunc("seekTo", part)
    m.controls.callFunc("change", { name: "time", text: text })
end sub

sub onNotice()
    say(m.notice, m.top.player.notice, 18, false)
end sub

' --- Lyrics: the server finds them, and keeps what it found ---

sub dropLyrics()
    m.asked = m.asked + 1
    m.lines = []
    m.at = -2
    m.top.player.closely = false
    makeRoom(false)
end sub

' Only for the song that stays: pressing Next five times asks once.
sub askLyrics()
    dropLyrics()
    track = m.top.player.track
    if track = invalid then return
    picked = m.top.player.lyricsPicks[track.id.ToStr()]
    if picked = false
        lightLyrics(false)
        return
    end if
    form = "track_id=" + track.id.ToStr()
    ' Without it the server's own setting decides.
    if picked = true then form = form + "&force=1"
    m.task = CreateObject("roSGNode", "ApiTask")
    m.task.observeField("response", "onLyrics")
    m.task.request = { url: m.top.player.server + "/music/lyrics/fetch", form: form, lyrics: true, id: m.asked, picked: picked = true }
    m.task.control = "run"
end sub

sub onLyrics(event as object)
    answer = event.getData()
    if answer.request.id <> m.asked then return
    off = answer.data = invalid or answer.data.message = "lyrics disabled"
    if answer.request.picked then off = false
    lightLyrics(not off)
    if answer.lines <> invalid then m.lines = answer.lines
    if m.lines.Count() > 0
        makeRoom(true)
        m.top.player.closely = true
        sing(m.top.player.position)
    else if answer.request.picked
        ' Asked for by hand, so silence would look like a dead button.
        say(m.notice, "No timed lyrics found for this song.", 18, false)
    end if
end sub

sub lightLyrics(on as boolean)
    if m.lyricsOn = on then return
    m.lyricsOn = on
    drawControls()
end sub

' The cover shrinks for the card, and the words move up beside it.
sub makeRoom(on as boolean)
    sheet = m.top.findNode("lyrics")
    if sheet.visible = on then return
    sheet.visible = on
    cover = m.top.findNode("cover")
    if on
        cover.scale = [0.66, 0.66]
        cover.translation = [31, 38]
        m.top.findNode("words").translation = [331, 171]
    else
        cover.scale = [1, 1]
        cover.translation = [31, 52]
        m.top.findNode("words").translation = [481, 253]
    end if
end sub

sub sing(position as float)
    at = LyricAt(m.lines, position)
    if at = m.at then return
    m.at = at
    line = ""
    after = ""
    if at >= 0 then line = m.lines[at].text
    if at + 1 < m.lines.Count() then after = m.lines[at + 1].text
    say(m.sung, line, 42, true)
    say(m.coming, after, 27, false)
end sub

' --- The equalizer ---

sub onEq()
    eq = m.top.player.eq
    lit = eq.name <> "flat"
    if lit <> m.eqLit
        m.eqLit = lit
        drawControls()
    end if
    ' A slider has already moved itself; only the preset that is lit changes.
    if m.panel <> invalid and m.showing = "eq" and m.eqName <> eq.name then m.panel.callFunc("renew", EqPage(eq))
    m.eqName = eq.name
end sub

' --- The buttons leave the screen while a song just plays ---

sub wake()
    if m.controls.asleep
        m.controls.asleep = false
        m.second = -1
        onTime()
        slide(569, 1)
    end if
    m.idle.control = "stop"
    m.idle.control = "start"
end sub

sub doze()
    status = m.top.player.status
    if m.controls.asleep or m.panel <> invalid or status = "paused" or status = "stopped" then return
    m.controls.asleep = true
    slide(720, 0)
end sub

sub slide(y as integer, seen as float)
    m.top.findNode("slide").control = "stop"
    m.top.findNode("bars").keyValue = [m.top.findNode("bar").translation, [0, y]]
    m.top.findNode("fade").keyValue = [m.controls.opacity, seen]
    m.top.findNode("slide").control = "start"
end sub

' --- Buttons ---

sub onAction(event as object)
    action = event.getData()
    parts = action.Split(":")
    player = m.top.player
    if parts[0] = "player"
        if parts[1] = "back"
            player.seekBy = -10
        else if parts[1] = "forward"
            player.seekBy = 10
        else
            player.command = parts[1]
        end if
    else if parts[0] = "seek"
        player.seekBy = parts[1].ToInt()
    else if action = "playlistmenu"
        openPanel(PlaylistMenuPage(), "menu")
    else if action = "showqueue"
        openQueue()
    else if action = "lyrics"
        track = player.track
        if track = invalid then return
        picks = player.lyricsPicks
        picks[track.id.ToStr()] = not m.lyricsOn
        player.lyricsPicks = picks
        onNotice()
        askLyrics()
    else if action = "eq"
        openPanel(EqPage(player.eq), "eq")
    else if parts[0] = "eqpick"
        player.pickEq = EqFrom(parts[1], invalid)
    else if parts[0] = "band"
        moved = EqMoved(player.eq.bands, parts[1].ToInt(), parts[2].ToInt())
        moved.soon = true
        player.pickEq = moved
    else if parts[0] = "jump"
        closePanel()
        player.jump = parts[1].ToInt()
    else if action = "back"
        closePanel()
    else
        if parts[0] = "music" then closePanel()
        m.top.action = action
    end if
end sub

sub openQueue()
    m.steps = StartSteps("song list")
    m.queue = m.top.player.play.tracks
    m.listed = m.top.player.index
    Took(m.steps, "songs")
    openPanel(QueuePage(m.queue, m.listed), "queue")
    Took(m.steps, "rows")
    EndSteps(m.steps)
end sub

sub openPanel(page as object, showing as string)
    m.showing = showing
    m.shade.visible = showing = "queue"
    m.panel = m.over.CreateChild("PageView")
    m.panel.data = { page: page, server: "" }
    m.panel.observeField("action", "onAction")
    ' The panel this one replaces may hold the focus, and takes it along when it
    ' goes: hand it over first, or the remote is left with nothing to move.
    if m.top.isInFocusChain() then m.panel.callFunc("takeFocus")
    m.over.removeChildrenIndex(m.over.getChildCount() - 1, 0)
end sub

sub closePanel()
    if m.panel = invalid then return
    m.over.removeChildrenIndex(m.over.getChildCount(), 0)
    m.panel = invalid
    m.shade.visible = false
    m.controls.callFunc("takeFocus")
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

function onKeyEvent(key as string, press as boolean) as boolean
    if press and key = "back" and m.panel <> invalid
        closePanel()
        return true
    end if
    return false
end function
