' The pages are a stack: selecting something adds one, Back removes it. A page
' is only made once its data has arrived, so there is never an empty one.

sub init()
    m.pages = m.top.findNode("pages")
    m.player = m.top.findNode("player")
    m.loading = m.top.findNode("loading")
    m.stack = []
    m.version = ""
    ' The home page's and the music page's last answers: other pages show parts of them.
    m.front = invalid
    m.music = invalid
    m.tv = invalid
    m.tvLibrary = ""
    ' The page being loaded again in place, with what changed on it.
    m.fresh = invalid
    ' The library picked on the music page; "" for the first one.
    m.library = ""
    ' What the reporter isn't ready for yet.
    m.reports = []
    m.reporter = m.top.findNode("reporter")
    m.reporter.observeField("ready", "onReporter")
    m.reporter.control = "run"
    m.top.findNode("soon").observeField("fire", "openPlayer")
    ' The one request being waited for; an answer to any other is dropped.
    m.wait = invalid
    m.waitId = 0
    m.player.observeField("track", "onNowPlaying")
    m.player.observeField("status", "onNowPlaying")
    m.player.observeField("listened", "onListened")
    m.player.observeField("option", "onOption")
    AddShape(m.top.findNode("nowBar"), "round", Ink("panel"), 0, 0, 390, 60)
    AddShape(m.top.findNode("nowBar"), "edge", Ink("border"), 0, 0, 390, 60)
    m.nowIcon = AddIcon(m.top.findNode("nowBar"), "i_", "music", "text", 20, 20, 20)
    m.nowText = AddText(m.top.findNode("nowBar"), "", 18, false, "muted", 58, 0, 264, 60)
    AddShape(m.top.findNode("nowBar"), "round", Ink("card"), 336, 10, 41, 41)
    AddText(m.top.findNode("nowBar"), "*", 26, true, "text", 336, 17, 41, 41, "center")
    colors = CreateObject("roSGNode", "RSGPalette")
    colors.colors = {
        DialogBackgroundColor: "0x313244FF", DialogItemColor: "0xCDD6F4FF", DialogTextColor: "0xCDD6F4FF"
        DialogFocusColor: "0xCDD6F4FF", DialogFocusItemColor: "0x1E1E2EFF", DialogSecondaryTextColor: "0xA6ADC8FF"
        DialogSecondaryItemColor: "0x45475AFF", DialogInputFieldColor: "0x181825FF", DialogKeyboardColor: "0x181825FF", DialogFootprintColor: "0x45475AFF"
    }
    m.top.palette = colors
    m.menu = m.top.findNode("menu")
    m.menu.observeField("action", "onMenuAction")
    m.menu.observeField("lineEnd", "onMenuEnd")
    m.top.setFocus(true)
end sub

sub onServer()
    m.player.server = m.top.server
    if m.top.options <> invalid then m.player.callFunc("recallEq", EqFrom(m.top.options.musicEq, m.top.options.musicEqBands))
    if m.top.server = ""
        showTrouble("Where is Hespera? Type the address of the computer it runs on.", "Set server address")
    else
        connect()
    end if
end sub

sub connect()
    ask("/healthz", "health", "")
end sub

' --- Requests ---

sub ask(path as string, kind as string, note as dynamic, form = invalid as dynamic)
    m.waitId = m.waitId + 1
    m.fresh = invalid
    m.loading.visible = true
    m.top.findNode("run").control = "start"
    m.wait = CreateObject("roSGNode", "ApiTask")
    m.wait.observeField("response", "onAnswer")
    m.wait.request = { url: m.top.server + path, kind: kind, note: note, id: m.waitId, path: path, form: form }
    m.wait.control = "run"
end sub

sub stopWaiting()
    m.waitId = m.waitId + 1
    m.wait = invalid
    m.fresh = invalid
    m.loading.visible = false
    m.top.findNode("run").control = "stop"
end sub

sub onAnswer(event as object)
    answer = event.getData()
    if answer.request.id <> m.waitId then return
    fresh = m.fresh
    stopWaiting()
    kind = answer.request.kind
    m.steps = StartSteps("opening " + kind)
    take(answer, kind, fresh)
    Took(m.steps, "all")
    EndSteps(m.steps)
end sub

sub take(answer as object, kind as string, fresh as dynamic)
    note = answer.request.note

    if kind = "health"
        problem = ServerProblem(m.top.server, answer)
        if problem <> ""
            showTrouble(problem, "Change server address")
        else
            m.version = answer.hespera
            askHome()
        end if
        return
    end if

    data = answer.data
    if fresh <> invalid
        if data = invalid then return
        fresh.stale = false
        keep(kind, data)
        fresh.callFunc("renew", pageFor(kind, data, note))
        return
    end if
    if data = invalid
        if kind = "home"
            if answer.code = 200
                showTrouble("This Hespera is too old for the TV app. Update it, then try again.", "Change server address")
            else
                showTrouble("Couldn't open Hespera. " + answer.reason, "Change server address")
            end if
            return
        end if
        if kind = "page" then listFailed()
        tell("Couldn't load that", "The server didn't answer. Try again in a moment.")
        return
    end if

    keep(kind, data)
    page = pageFor(kind, data, note)
    if page <> invalid
        if kind = "home" then clearPages()
        if note = "again" then pop(true)
        view = show(page, kind)
        view.addFields({ source: { path: answer.request.path, kind: kind, note: note }, stale: false })
    else if kind = "watch"
        watch(data, note)
    else if kind = "marked"
        markStale()
        renewTop()
    else if kind = "status"
        tell(data.title, data.text)
    else if kind = "tvlisting"
        pop(true)
        view = show(TvPage(m.tv, "shows", data), "tv")
        view.addFields({ listing: note })
        view.extent = { page: 1, pages: data.totalPages }
        view.observeField("wantPage", "onWantPage")
    else if kind = "music"
        m.music = data
        if note = "again" then pop()
        show(MusicPage(data, "recent"), "music")
    else if kind = "listing"
        pop()
        view = show(MusicPage(m.music, note.showing, data), "music")
        view.addFields({ listing: note })
        view.extent = { page: 1, pages: data.totalPages }
        view.observeField("wantPage", "onWantPage")
    else if kind = "page"
        note.view.extent = { page: data.page, pages: data.totalPages }
        if note.showing = "shows"
            cards = OpenCards(data.cards, 160)
        else
            shape = "artist"
            if note.showing = "albums" then shape = "album"
            cards = ServerCards(data.cards, shape, 160)
        end if
        note.view.more = { cards: cards }
    else if kind = "artist"
        show(ArtistPage(data))
    else if kind = "album"
        show(AlbumPage(data))
    else if kind = "search"
        if topName() = "search" then pop()
        show(SearchPage(note, data), "search")
    else if kind = "queue"
        playQueue(data.tracks, note)
    end if
end sub

' The pages that are one answer from the server, and can be loaded again in
' place when watching something has changed them.
function pageFor(kind as string, data as object, note as dynamic) as dynamic
    if kind = "home" then return HomePage(data, m.version)
    if kind = "tv" then return TvPage(data, "recent")
    if kind = "show" then return ShowPage(data)
    if kind = "season" then return SeasonPage(data, note.ToInt())
    return invalid
end function

sub keep(kind as string, data as object)
    if kind = "home" then m.front = data
    if kind = "tv" then m.tv = data
end sub

sub markStale()
    for each view in m.stack
        if view.source <> invalid then view.stale = true
    end for
end sub

sub renewTop()
    view = topPage()
    if view.stale <> true then return
    ask(view.source.path, view.source.kind, view.source.note)
    m.fresh = view
end sub

' --- Watching ---

sub watch(info as object, note as object)
    ' One thing plays at a time: the music stops first.
    m.player.command = "stop"
    data = { info: info, begin: note.begin, server: m.top.server, options: m.top.options }
    if onVideo()
        topPage().data = data
        return
    end if
    view = CreateObject("roSGNode", "VideoView")
    view.observeField("post", "onPost")
    view.observeField("option", "onOption")
    view.data = data
    push(view)
end sub

function onVideo() as boolean
    return m.stack.Count() > 0 and topPage().subtype() = "VideoView"
end function

sub onPost(event as object)
    send(event.getData())
end sub

sub onOption(event as object)
    option = event.getData()
    options = m.top.options
    options[option.name] = option.value
    m.top.options = options
    m.top.saveOption = option
end sub

sub askHome()
    ask("/", "home", "")
end sub

function libraryParam(separator as string) as string
    if m.library = "" then return ""
    return separator + "library=" + m.library
end function

' The part that didn't arrive is asked for again when the ring next moves.
sub listFailed()
    view = topPage()
    if view.extent <> invalid then view.extent = { page: view.extent.page, pages: view.extent.pages }
end sub

sub onWantPage(event as object)
    ' A page being opened matters more than more of this one.
    if m.wait <> invalid
        listFailed()
        return
    end if
    view = event.getRoSGNode()
    note = { view: view, showing: view.listing.showing }
    chosen = libraryParam("&")
    if note.showing = "shows" then chosen = tvLibraryParam("&")
    ask(listPath(note.showing) + "page=" + event.getData().ToStr() + chosen, "page", note)
end sub

function tvLibraryParam(separator as string) as string
    if m.tvLibrary = "" then return ""
    return separator + "library=" + m.tvLibrary
end function

function listPath(showing as string) as string
    if showing = "shows" then return "/tv?grid=1&"
    if showing = "albums" then return "/music/albums?"
    return "/music?grid=1&"
end function

' --- What a selection does ---

sub onAction(event as object)
    act(event.getData())
end sub

sub act(action as string)
    library = ""
    if m.stack.Count() > 0 and topPage().library <> invalid then library = topPage().library
    queue = QueueFor(action, library)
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
    else if kind = "tv"
        toHome()
        ask("/tv" + tvLibraryParam("?"), "tv", "")
    else if kind = "tvlibrary"
        m.tvLibrary = parts[1]
        if m.tvLibrary = "0" then m.tvLibrary = ""
        ask("/tv" + tvLibraryParam("?"), "tv", "again")
    else if kind = "tvtab"
        if parts[1] = "recent"
            ask("/tv" + tvLibraryParam("?"), "tv", "again")
        else
            ask(listPath("shows") + "page=1" + tvLibraryParam("&"), "tvlisting", { showing: "shows" })
        end if
    else if kind = "show"
        ask("/tv/series/" + parts[1], "show", "")
    else if kind = "season"
        ' Text, like every other page's note: a Roku stops on comparing the two.
        file = ""
        if parts.Count() > 3 then file = parts[3]
        ask("/tv/season/?series=" + parts[2] + "&season=" + parts[1], "season", file)
    else if kind = "watch"
        ask("/tv/player?file=" + parts[1], "watch", { begin: parts.Count() > 2 })
    else if kind = "mark"
        form = "watched=" + parts[1] + "&season=" + parts[3] + "&series=" + parts[4]
        if parts[2] <> "0" then form = form + "&file=" + parts[2]
        ask("/tv/mark-watched", "marked", "", form)
    else if kind = "status"
        ask("/tv/status?series=" + parts[1], "status", "")
    else if kind = "elsewhere"
        tell(Mid(action, 11), "This show isn't in your library.")
    else if kind = "music"
        toHome()
        ask("/music" + libraryParam("?"), "music", "")
    else if kind = "library"
        m.library = parts[1]
        ask("/music" + libraryParam("?"), "music", "again")
    else if kind = "tab"
        if parts[1] = "recent" or parts[1] = "compilations"
            pop()
            show(MusicPage(m.music, parts[1]), "music")
        else
            note = { showing: parts[1] }
            ask(listPath(parts[1]) + "page=1" + libraryParam("&"), "listing", note)
        end if
    else if kind = "home"
        askHome()
    else if kind = "menu"
        openMenu()
    else if kind = "section"
        toHome()
        show(SectionPage(parts[1], m.front))
    else if kind = "settings"
        show(SettingsPage(m.top.server))
    else if kind = "search"
        show(SearchPage("", invalid), "search")
        askText("search", "Search", "", "Search")
    else if kind = "typesearch"
        askText("search", "Search", "", "Search")
    else if kind = "back"
        pop()
    else if kind = "server"
        askText("server", "Server address, like 192.168.1.20", m.top.server, "Connect")
    else if kind = "version"
        tell("Hespera " + m.version, "The version on the server at " + m.top.server + ".")
    else if kind = "fullscreen"
        tell("Full screen", "The TV app always fills the screen.")
    else if kind = "soon"
        tell(SoonTitle(Sections()[parts[1]].title), SoonText())
    else if kind = "stub"
        tell(SoonTitle(Mid(action, 6)), SoonText())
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
    Took(m.steps, "songs")
    m.player.play = { tracks: tracks, index: IndexOfTrack(tracks, note.start) }
    Took(m.steps, "player")
    ' Its page is the next piece of work, not more of this one: together they
    ' were 2 seconds on a real TV, which stops the app at 3.
    m.top.findNode("soon").control = "start"
end sub

sub openPlayer()
    if m.player.track = invalid or onPlayerPage() then return
    m.steps = StartSteps("player page")
    page = CreateObject("roSGNode", "NowPlayingView")
    Took(m.steps, "made")
    page.player = m.player
    page.callFunc("follow")
    Took(m.steps, "filled")
    push(page)
    Took(m.steps, "shown")
    EndSteps(m.steps)
end sub

' The menu slides in from the left on every page but the player.
sub openMenu()
    if m.stack.Count() = 0 or onPlayerPage() or m.front = invalid then return
    if m.menu.data = invalid then m.menu.data = { page: MenuPage(), server: "" }
    m.top.findNode("drawer").visible = true
    m.top.findNode("open").control = "start"
    m.menu.callFunc("takeFocus")
end sub

sub closeMenu()
    m.top.findNode("drawer").visible = false
    topPage().callFunc("takeFocus")
end sub

sub onMenuAction(event as object)
    closeMenu()
    act(event.getData())
end sub

sub onMenuEnd(event as object)
    if event.getData() = "right" then closeMenu()
end sub

sub onLineEnd(event as object)
    if event.getData() = "left" then openMenu()
end sub

function onPlayerPage() as boolean
    return m.stack.Count() > 0 and topPage().subtype() = "NowPlayingView"
end function

' --- Pages ---

function topPage() as object
    return m.stack[m.stack.Count() - 1]
end function

' Puts a page from pages.brs on top of the others.
function show(page as object, name = "" as string) as object
    view = CreateObject("roSGNode", "PageView")
    view.addFields({ name: name })
    view.data = { page: page, server: m.top.server }
    view.observeField("lineEnd", "onLineEnd")
    push(view)
    return view
end function

function topName() as string
    if m.stack.Count() = 0 or topPage().name = invalid then return ""
    return topPage().name
end function

sub push(page as object)
    page.observeField("action", "onAction")
    m.pages.appendChild(page)
    m.stack.Push(page)
    m.top.findNode("drawer").visible = false
    lookAtTop()
    page.callFunc("takeFocus")
    onNowPlaying()
end sub

' passing: another page is about to cover the one this uncovers.
sub pop(passing = false as boolean)
    watched = onVideo()
    if watched
        topPage().callFunc("leave")
        markStale()
    end if
    m.pages.removeChild(m.stack.Pop())
    if m.stack.Count() = 0 then return
    lookAtTop()
    topPage().callFunc("takeFocus")
    onNowPlaying()
    if not passing then renewTop()
end sub

sub toHome()
    if m.stack.Count() < 2 then return
    ' All at once: uncovering each page on the way would draw it for nothing.
    if onVideo()
        topPage().callFunc("leave")
        markStale()
    end if
    while m.stack.Count() > 1
        m.pages.removeChild(m.stack.Pop())
    end while
    lookAtTop()
    topPage().callFunc("takeFocus")
    onNowPlaying()
end sub

' Only the top page shows, and what is under it when it leaves that in sight.
sub lookAtTop()
    seen = true
    for i = m.stack.Count() - 1 to 0 step -1
        m.stack[i].visible = seen
        ' The page under the top one keeps its pictures, for a quick Back.
        if m.stack[i].subtype() = "PageView"
            park = not seen and i < m.stack.Count() - 2
            if m.stack[i].parked <> park then m.stack[i].parked = park
        end if
        if not m.stack[i].over then seen = false
    end for
end sub

sub clearPages()
    if onVideo() then topPage().callFunc("leave")
    m.stack = []
    m.pages.removeChildrenIndex(m.pages.getChildCount(), 0)
end sub

sub showTrouble(message as string, change as string)
    clearPages()
    buttons = [Button(change, "", "server")]
    if m.top.server <> "" then buttons.Unshift(Button("Try again", "rotate-cw", "retry", "main"))
    show(TroublePage(message, buttons))
end sub

' --- The player bar and play history ---

sub onNowPlaying()
    track = m.player.track
    status = m.player.status
    m.top.findNode("nowBar").visible = track <> invalid and status <> "stopped" and not onPlayerPage()
    if track = invalid then return
    text = track.title + " " + Chr(8212) + " " + track.artist
    m.nowText.font = FontFor(18, false, text)
    m.nowText.text = text
    icon = "pause"
    if status = "paused" then icon = "play"
    m.nowIcon.uri = "pkg:/images/i_" + icon + ".png"
end sub

sub onListened(event as object)
    send({ path: "/music/play-event", body: FormatJson(event.getData()) })
end sub

' Something the server should know, that nothing here waits for.
sub send(what as object)
    what.url = m.top.server + what.path
    if m.reporter.ready then m.reporter.post = what else m.reports.Push(what)
end sub

sub onReporter()
    for each what in m.reports
        m.reporter.post = what
    end for
    m.reports = []
end sub

' --- Dialogs ---

sub tell(title as string, message as string)
    dialog = CreateObject("roSGNode", "StandardMessageDialog")
    dialog.title = title
    dialog.message = [message]
    dialog.buttons = ["OK"]
    openDialog(dialog, "tell")
end sub

sub askText(kind as string, title as string, text as string, confirm as string)
    dialog = CreateObject("roSGNode", "StandardKeyboardDialog")
    dialog.title = title
    dialog.text = text
    dialog.buttons = [confirm, "Cancel"]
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
    if m.top.findNode("drawer").visible
        m.menu.callFunc("takeFocus")
        return
    end if
    if m.stack.Count() > 0 then topPage().callFunc("takeFocus")
end sub

' --- The remote ---

function onKeyEvent(key as string, press as boolean) as boolean
    if not press then return false
    if key = "back"
        if m.top.findNode("drawer").visible
            closeMenu()
            return true
        end if
        if m.wait <> invalid and m.fresh = invalid and m.stack.Count() > 0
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
