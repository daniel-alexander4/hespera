sub init()
    m.commands = ["prev", "toggle", "next"]
    m.at = 1
    m.buttons = m.top.findNode("buttons")
    paint()
end sub

sub onPlayer()
    player = m.top.player
    player.observeFieldScoped("track", "onTrack")
    player.observeFieldScoped("status", "onStatus")
    player.observeFieldScoped("position", "onTime")
    player.observeFieldScoped("duration", "onTime")
    player.observeFieldScoped("notice", "onNotice")
    onTrack()
    onStatus()
    onTime()
    onNotice()
end sub

sub onTrack()
    player = m.top.player
    track = player.track
    if track = invalid then return
    m.top.findNode("title").text = track.title
    m.top.findNode("artist").text = track.artist
    m.top.findNode("album").text = track.album
    m.top.findNode("place").text = (player.index + 1).ToStr() + " of " + player.count.ToStr()
    m.top.findNode("art").uri = player.server + "/art/album/" + track.albumId.ToStr()
end sub

sub onStatus()
    status = m.top.player.status
    word = "Pause"
    if status = "paused" or status = "stopped" then word = "Play"
    m.top.findNode("toggle").text = word
end sub

sub onTime()
    player = m.top.player
    width = 0
    text = FormatTime(player.position)
    if player.duration > 0
        width = 620 * player.position / player.duration
        if width > 620 then width = 620
        text = text + " / " + FormatTime(player.duration)
    end if
    m.top.findNode("bar").width = width
    m.top.findNode("time").text = text
end sub

sub onNotice()
    m.top.findNode("notice").text = m.top.player.notice
end sub

sub paint()
    for i = 0 to 2
        button = m.buttons.getChild(i)
        if i = m.at
            button.color = "0xCDD6F4FF"
            button.getChild(0).color = "0x11111BFF"
        else
            button.color = "0x313244FF"
            button.getChild(0).color = "0xCDD6F4FF"
        end if
    end for
end sub

function onKeyEvent(key as string, press as boolean) as boolean
    if not press then return false
    if key = "left" and m.at > 0
        m.at = m.at - 1
    else if key = "right" and m.at < 2
        m.at = m.at + 1
    else if key = "OK"
        m.top.player.command = m.commands[m.at]
    else
        return false
    end if
    paint()
    return true
end function

sub takeFocus(_unused = invalid as dynamic)
    m.top.setFocus(true)
end sub
