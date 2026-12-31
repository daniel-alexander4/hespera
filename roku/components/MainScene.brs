' The pages are a stack: selecting something adds one, Back removes it. A page
' is only made once its data has arrived, so there is never an empty one.

sub init()
    m.pages = m.top.findNode("pages")
    m.player = m.top.findNode("player")
    m.loading = m.top.findNode("loading")
    m.stack = []
    m.library = ""
    m.reports = []
    ' The one request being waited for; an answer to any other is dropped.
    m.wait = invalid
    m.waitId = 0
    m.player.observeField("track", "onNowPlaying")
    m.player.observeField("status", "onNowPlaying")
    m.player.observeField("listened", "onListened")
    m.top.setFocus(true)
end sub

sub onServer()
    m.player.server = m.top.server
    if m.top.server = ""
        showTrouble("Where is Hespera?", "Set Server Address")
    else
        connect()
    end if
end sub

sub connect()
    ask("/healthz", "health", "")
end sub

' --- Requests ---

sub ask(path as string, kind as string, note as dynamic)
    m.waitId = m.waitId + 1
    m.loading.text = "Loading..."
    m.wait = CreateObject("roSGNode", "ApiTask")
    m.wait.observeField("response", "onAnswer")
    m.wait.request = { url: m.top.server + path, kind: kind, note: note, id: m.waitId }
    m.wait.control = "run"
end sub

sub stopWaiting()
    m.waitId = m.waitId + 1
    m.wait = invalid
    m.loading.text = ""
end sub

sub onAnswer(event as object)
    answer = event.getData()
    if answer.request.id <> m.waitId then return
    stopWaiting()
    kind = answer.request.kind
    note = answer.request.note

    if kind = "health"
        problem = ServerProblem(m.top.server, answer)
        if problem <> ""
            showTrouble(problem, "Change Server Address")
        else
            askHome()
        end if
        return
    end if

    data = answer.data
    if data = invalid
        if kind = "home"
            if answer.code = 200
                showTrouble("This Hespera is too old for the TV app. Update it, then try again.", "Change Server Address")
            else
                showTrouble("Couldn't open your music. " + answer.reason, "Change Server Address")
            end if
            return
        end if
        if kind = "page" then topPage().pageFailed = true
        tell("Couldn't load that", "The server didn't answer. Try again in a moment.")
        return
    end if

    if kind = "home"
        clearPages()
        page = CreateObject("roSGNode", "RowsView")
        page.title = "Hespera"
        page.data = { rows: HomeRows(data), server: m.top.server }
        push(page)
    else if kind = "artist"
        page = CreateObject("roSGNode", "RowsView")
        page.title = data.name
        page.data = { rows: ArtistRows(data), server: m.top.server }
        push(page)
    else if kind = "album"
        page = CreateObject("roSGNode", "AlbumView")
        page.data = { album: data, server: m.top.server }
        push(page)
    else if kind = "grid"
        if data.cards.Count() = 0
            tell("Nothing here yet", "This Hespera has no " + LCase(note.title) + ". Add a music library to it first.")
            return
        end if
        page = CreateObject("roSGNode", "GridView")
        page.title = note.title
        page.addFields({ listing: note })
        page.data = gridData(note, data)
        page.observeField("wantPage", "onWantPage")
        push(page)
    else if kind = "page"
        topPage().data = gridData(note, data)
    else if kind = "search"
        rows = SearchRows(data)
        if rows.Count() = 0
            tell("Nothing found", "No music matches " + note + ".")
            return
        end if
        page = CreateObject("roSGNode", "RowsView")
        page.title = "Results for " + note
        page.data = { rows: rows, server: m.top.server }
        push(page)
    else if kind = "queue"
        playQueue(data.tracks, note)
    end if
end sub

sub askHome()
    ask("/music" + libraryParam("?"), "home", "")
end sub

function libraryParam(separator as string) as string
    if m.library = "" then return ""
    return separator + "library=" + m.library
end function

function gridData(note as object, data as object) as object
    rows = []
    AddRow(rows, "", data.cards, note.kind)
    cards = []
    if rows.Count() > 0 then cards = rows[0].cards
    return { cards: cards, page: data.page, totalPages: data.totalPages, server: m.top.server }
end function

sub onWantPage(event as object)
    ' A page being opened matters more than more of this one.
    if m.wait <> invalid
        topPage().pageFailed = true
        return
    end if
    note = topPage().listing
    ask(note.path + "page=" + event.getData().ToStr() + libraryParam("&"), "page", note)
end sub

' --- What a selection does ---

sub onAction(event as object)
    action = event.getData()
    queue = QueueFor(action, m.library)
    if queue <> invalid
        ask(queue.path, "queue", queue)
        return
    end if
    parts = action.Split(":")
    kind = parts[0]
    if kind = "artist"
        ask("/music/artist/" + parts[1], "artist", "")
    else if kind = "album"
        ask("/music/album/" + parts[1], "album", "")
    else if kind = "artists"
        note = { title: "Artists", kind: "artist", path: "/music?grid=1&" }
        ask(note.path + "page=1" + libraryParam("&"), "grid", note)
    else if kind = "albums"
        note = { title: "Albums", kind: "album", path: "/music/albums?" }
        ask(note.path + "page=1" + libraryParam("&"), "grid", note)
    else if kind = "library"
        m.library = parts[1]
        askHome()
    else if kind = "search"
        askText("search", "Search your music", "", "Search")
    else if kind = "server"
        askText("server", "Server address, like 192.168.1.20", m.top.server, "Connect")
    else if kind = "retry"
        connect()
    end if
end sub

sub playQueue(tracks as object, note as object)
    if tracks.Count() = 0
        tell("Nothing to play", "There are no songs here.")
        return
    end if
    if note.shuffle then tracks = Shuffled(tracks)
    m.player.play = { tracks: tracks, index: IndexOfTrack(tracks, note.start) }
    openPlayer()
end sub

sub openPlayer()
    if m.player.track = invalid or onPlayerPage() then return
    page = CreateObject("roSGNode", "NowPlayingView")
    page.player = m.player
    push(page)
end sub

function onPlayerPage() as boolean
    return m.stack.Count() > 0 and topPage().subtype() = "NowPlayingView"
end function

' --- Pages ---

function topPage() as object
    return m.stack[m.stack.Count() - 1]
end function

sub push(page as object)
    if m.stack.Count() > 0 then topPage().visible = false
    page.observeField("action", "onAction")
    m.pages.appendChild(page)
    m.stack.Push(page)
    page.callFunc("takeFocus")
    onNowPlaying()
end sub

sub pop()
    m.pages.removeChild(m.stack.Pop())
    topPage().visible = true
    topPage().callFunc("takeFocus")
    onNowPlaying()
end sub

sub clearPages()
    m.stack = []
    m.pages.removeChildrenIndex(m.pages.getChildCount(), 0)
end sub

sub showTrouble(message as string, change as string)
    clearPages()
    cards = [Card("server", change)]
    if m.top.server <> "" then cards.Unshift(Card("retry", "Try Again"))
    page = CreateObject("roSGNode", "RowsView")
    page.title = message
    page.data = { rows: [Row("", cards)], server: m.top.server }
    push(page)
end sub

' --- The player bar and play history ---

sub onNowPlaying()
    track = m.player.track
    status = m.player.status
    m.top.findNode("nowBar").visible = track <> invalid and status <> "stopped" and not onPlayerPage()
    if track = invalid then return
    text = track.title + "  -  " + track.artist
    if status = "paused" then text = "Paused:  " + text
    m.top.findNode("nowText").text = text
end sub

sub onListened(event as object)
    task = CreateObject("roSGNode", "ApiTask")
    task.request = { url: m.top.server + "/music/play-event", body: FormatJson(event.getData()) }
    task.control = "run"
    ' Held so it isn't dropped mid-send; a few back is long done.
    m.reports.Push(task)
    if m.reports.Count() > 4 then m.reports.Shift()
end sub

' --- Dialogs ---

sub tell(title as string, message as string)
    dialog = CreateObject("roSGNode", "StandardMessageDialog")
    dialog.title = title
    dialog.message = [message]
    dialog.buttons = ["OK"]
    openDialog(dialog, "tell")
end sub

sub askText(kind as string, title as string, text as string, button as string)
    dialog = CreateObject("roSGNode", "StandardKeyboardDialog")
    dialog.title = title
    dialog.text = text
    dialog.buttons = [button, "Cancel"]
    openDialog(dialog, kind)
end sub

sub openDialog(dialog as object, kind as string)
    dialog.addFields({ kind: kind })
    dialog.observeField("buttonSelected", "onDialogButton")
    dialog.observeField("wasClosed", "onDialogClosed")
    m.top.dialog = dialog
end sub

sub onDialogButton(event as object)
    dialog = event.getRoSGNode()
    kind = dialog.kind
    chosen = event.getData() = 0
    ' Leaving is the second button, so a stray OK keeps the music.
    if kind = "leave" then chosen = event.getData() = 1
    text = ""
    if kind = "search" or kind = "server" then text = dialog.text.Trim()
    dialog.close = true
    if not chosen then return
    if kind = "leave"
        m.top.leave = true
    else if kind = "search"
        if Len(text) >= 2 then ask("/search?limit=20&q=" + text.EncodeUriComponent(), "search", text)
    else if kind = "server"
        server = NormalizeServer(text)
        if server = "" then return
        m.player.command = "stop"
        m.library = ""
        m.top.saveServer = server
        if server = m.top.server
            connect()
        else
            m.top.server = server
        end if
    end if
end sub

sub onDialogClosed()
    if m.stack.Count() > 0 then topPage().callFunc("takeFocus")
end sub

' --- The remote ---

function onKeyEvent(key as string, press as boolean) as boolean
    if not press then return false
    if key = "back"
        if m.wait <> invalid and m.stack.Count() > 0
            stopWaiting()
            return true
        end if
        if m.stack.Count() > 1
            pop()
            return true
        end if
        if m.player.status = "stopped" then return false
        dialog = CreateObject("roSGNode", "StandardMessageDialog")
        dialog.title = "Leave Hespera?"
        dialog.message = ["The music stops when you leave."]
        dialog.buttons = ["Stay", "Leave"]
        openDialog(dialog, "leave")
        return true
    else if key = "options"
        openPlayer()
        return true
    else if key = "play"
        m.player.command = "toggle"
        return true
    else if key = "fastforward"
        m.player.seekBy = 15
        return true
    else if key = "rewind"
        m.player.seekBy = -15
        return true
    end if
    return false
end function
