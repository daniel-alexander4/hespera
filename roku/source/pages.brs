' Every page of the app as plain data, laid out like the full app on a TV
' (1280x720, the size this app draws at). No SceneGraph here, so
' test/logic_test.brs can check it; draw.brs and PageView.brs put it on screen.
'
' A page is { library, y, lines }; one with over leaves the page below in sight.
' A line is { y, h, lead, gap, items } and may
' scroll sideways (scrolls) or be part of a grid (grid). An item with an action
' can be selected. An item without an x follows the one before it.

function NewPage(library = "" as string) as object
    return { library: library, y: 31, free: 0, lines: [] }
end function

' lead is how far above the line its heading starts, so that scrolling back up
' to the line shows the heading too.
sub AddLine(page as object, items as object, h as integer, after as integer, more = {} as object)
    lead = page.y - page.free
    if lead > 130 then lead = 130
    line = { y: page.y, h: h, lead: lead, gap: 9, items: items }
    line.Append(more)
    page.lines.Push(line)
    for each item in items
        if item.action <> invalid then page.free = page.y + h
    end for
    page.y = page.y + h + after
end sub

' --- Items ---

' Where the button at index is in a new version of its line. Text beside it may
' have come or gone (a progress bar, a mark), so only buttons are counted: the
' ring on "Mark watched" must not wake up on "Delete".
function SameButton(before as object, index as integer, after as object) as integer
    nth = 0
    for i = 0 to index - 1
        if i < before.Count() and before[i].action <> invalid then nth = nth + 1
    end for
    last = index
    for i = 0 to after.Count() - 1
        if after[i].action <> invalid
            last = i
            if nth = 0 then return i
            nth = nth - 1
        end if
    end for
    return last
end function

function Words(text as string, size as integer, bold = false as boolean, color = "muted" as string) as object
    return { kind: "text", text: text, size: size, bold: bold, color: color }
end function

' look: "" grey, main (a page's main button), small, bare (no box), on, tab.
function Button(text as string, icon as string, action as string, look = "" as string) as object
    return { kind: "button", text: text, icon: icon, action: action, look: look, h: 47 }
end function

function SmallButton(text as string, icon as string, action as string, look = "" as string) as object
    b = Button(text, icon, action, look)
    b.h = 36
    return b
end function

function Merge(item as object, more as object) as object
    item.Append(more)
    return item
end function

' A card with a picture. shape: artist, person, album, tv, movies, books or audiobooks; it decides
' the picture's proportions and what stands in for a missing one.
function Card(action as string, title as string, subtitle as string, art as string, shape as string, w as integer) as object
    stand = { artist: "", person: "", album: "disc", tv: "tv", movies: "film", books: "book", audiobooks: "headphones" }
    picture = w - 2
    if shape = "tv" or shape = "person" or shape = "movies" or shape = "books" then picture = Int(picture * 1.5)
    meta = 44
    if subtitle <> "" then meta = 70
    made = { kind: "card", action: action, title: title, subtitle: subtitle, art: art, w: w, picture: picture, h: picture + meta + 2, icon: stand[shape], letter: "", progress: 0, pills: [] }
    if shape = "artist" or shape = "person" then made.letter = UCase(Left(title.Trim(), 1))
    return made
end function

' --- Parts of pages ---

sub AddHeading(page as object, text as string)
    AddLine(page, [Merge(Words(text, 31, true, "text"), { w: 1217 })], 47, 31)
end sub

sub AddTitle(page as object, text as string)
    AddLine(page, [Words(text, 21, true)], 29, 18)
end sub

' tabs is [{ text, action }]; the one showing is peach.
sub AddTabs(page as object, tabs as object, active as integer, start as boolean)
    items = []
    for i = 0 to tabs.Count() - 1
        look = "tab"
        if i = active then look = "on"
        b = SmallButton(tabs[i].text, "", tabs[i].action, look)
        b.h = 39
        if i = active and start then b.start = true
        items.Push(b)
    end for
    AddLine(page, items, 39, 11, { gap: 10 })
    AddLine(page, [{ kind: "rule", w: 1217 }], 1, 26)
end sub

sub AddRow(page as object, title as string, cards as object)
    if cards.Count() = 0 then return
    AddTitle(page, title)
    tallest = 0
    for each c in cards
        if c.h > tallest then tallest = c.h
    end for
    AddLine(page, cards, tallest, 26, { gap: 16, scrolls: true })
end sub

' The browse grids and the artist page: seven across. Cards added later finish
' the last line first.
sub AddGrid(page as object, cards as object)
    all = []
    if page.lines.Count() > 0
        last = page.lines.Peek()
        if last.grid = true and last.items.Count() < 7
            page.lines.Pop()
            page.y = last.y
            all = last.items
        end if
    end if
    all.Append(cards)
    for i = 0 to all.Count() - 1 step 7
        items = []
        tallest = 0
        for n = i to i + 6
            if n < all.Count()
                all[n].x = 31 + Int((n - i) * 176.2)
                items.Push(all[n])
                if all[n].h > tallest then tallest = all[n].h
            end if
        end for
        AddLine(page, items, tallest, 15, { grid: true })
    end for
end sub

function ServerCards(cards as object, shape as string, w as integer) as object
    out = []
    for each c in cards
        action = shape + ":" + c.id.ToStr()
        ' A similar artist who isn't in the library.
        if c.id = 0 then action = "stub:" + c.title
        wide = w
        if shape = "artist" and c.art = "" and w = 192 then wide = 156
        out.Push(Card(action, c.title, c.subtitle, c.art, shape, wide))
    end for
    return out
end function

sub AddEra(page as object, era as object)
    if era.max <= 0 then return
    span = EraStart(era.min, era.max)
    AddLine(page, [{ kind: "text", name: "years", text: EraText(span), size: 20, bold: true, color: "text", w: 400 }], 30, 9)
    AddLine(page, [
        { kind: "era", action: "engage", min: era.min, max: era.max, w: 671, h: 55 }
        Merge(Button("Play", "play", "era:0", "main"), { dy: 4 })
        Merge(Button("Shuffle", "shuffle", "era:1"), { dy: 4 })
    ], 55, 25, { gap: 14 })
end sub

' --- The pages ---

function HomePage(front as object, version as string) as object
    library = ""
    if front.library > 0 then library = front.library.ToStr()
    page = NewPage(library)
    AddLine(page, [
        { kind: "logo", action: "menu", w: 224, h: 58, start: true }
        { kind: "clock", x: 747, w: 200, h: 58 }
        { kind: "pill", x: 963, w: 86, h: 42, dy: 9, text: "v" + version, action: "version" }
        { kind: "util", x: 1057, w: 42, h: 42, dy: 9, icon: "settings", action: "settings" }
        { kind: "util", x: 1107, w: 42, h: 42, dy: 9, icon: "search", action: "search" }
        { kind: "util", x: 1157, w: 42, h: 42, dy: 9, icon: "rotate-cw", action: "home" }
        { kind: "util", x: 1207, w: 42, h: 42, dy: 9, icon: "maximize", action: "fullscreen" }
    ], 58, 32)
    if library <> ""
        AddTitle(page, "Music Quick Play")
        AddLine(page, [Button("Shuffle Most Popular", "", "shuffle:popular", "main"), Button("Shuffle All", "", "shuffle:all", "main")], 47, 0)
        if front.era.max <= 0 then page.y = page.y + 26
        AddEra(page, front.era)
    end if
    AddFrontRows(page, front, "")
    return page
end function

' The home page's rows, or only the ones that belong to one section.
sub AddFrontRows(page as object, front as object, section as string)
    for each r in front.rows
        cards = []
        for each c in r.cards
            parts = c.open.Split(":")
            if section = "" or parts[0] = section then cards.Push(OpenCard(c, 192))
        end for
        AddRow(page, r.title, cards)
    end for
end sub

' showing: recent, artists, albums or compilations. listing is the first page of
' artists or albums.
function MusicPage(music as object, showing as string, listing = invalid as dynamic) as object
    library = ""
    libraries = []
    active = 0
    for i = 0 to music.libraries.Count() - 1
        lib = music.libraries[i]
        libraries.Push({ text: lib.name, action: "library:" + lib.id.ToStr() })
        if lib.active
            active = i
            library = lib.id.ToStr()
        end if
    end for
    page = NewPage(library)
    AddHeading(page, "Music")
    if libraries.Count() > 1 then AddTabs(page, libraries, active, false)
    if music.unmatched > 0
        note = " albums need matching"
        if music.unmatched = 1 then note = " album needs matching"
        AddLine(page, [Merge(SmallButton(music.unmatched.ToStr() + note, "", "stub:Matching albums"), { after: "arrow-right" })], 36, 6)
    end if
    names = ["recent", "artists", "albums", "compilations"]
    tabs = [{ text: "Recent", action: "tab:recent" }, { text: "Artists", action: "tab:artists" }, { text: "Albums", action: "tab:albums" }, { text: "Compilations", action: "tab:compilations" }]
    at = 0
    for i = 0 to 3
        if names[i] = showing then at = i
    end for
    AddTabs(page, tabs, at, true)

    if showing = "artists" or showing = "albums"
        shape = "artist"
        if showing = "albums" then shape = "album"
        AddGrid(page, ServerCards(listing.cards, shape, 160))
        if listing.cards.Count() = 0 then AddLine(page, [Words("Nothing here yet.", 21)], 30, 20)
    else if showing = "compilations"
        AddGrid(page, ServerCards(music.compilations, "album", 160))
        if music.compilations.Count() = 0 then AddLine(page, [Words("No compilations yet.", 21)], 30, 20)
    else
        AddTitle(page, "Playlists")
        AddLine(page, [Button("Shuffle All", "shuffle", "shuffle:all", "main"), Button("Shuffle Most Popular", "shuffle", "shuffle:popular", "main")], 47, 26)
        AddEra(page, music.era)
        for each p in music.playlists
            AddLine(page, [
                SmallButton("", "play", "playlist:" + p.id.ToStr(), "main")
                { kind: "result", text: p.title, context: p.subtitle, action: "playlist:" + p.id.ToStr(), w: 640, h: 36 }
            ], 36, 8, { gap: 14 })
        end for
        if music.playlists.Count() > 0 then page.y = page.y + 18
        AddRow(page, "Recently Played Artists", ServerCards(music.recentArtists, "artist", 192))
        AddRow(page, "Recently Added Albums", ServerCards(music.recentAlbums, "album", 192))
    end if
    return page
end function

function ArtistPage(artist as object) as object
    page = NewPage()
    id = artist.id.ToStr()
    AddHeading(page, artist.name)
    buttons = []
    if artist.albums.Count() > 0
        buttons.Push(Button("Play All", "play", "playartist:" + id, "main"))
        buttons.Push(Button("Shuffle", "shuffle", "shuffleartist:" + id))
        buttons.Push(Button("Instant Mix", "radio", "mix:" + id))
    end if
    buttons.Push(Button("Fix artist match", "user-check", "stub:Fix artist match"))
    buttons.Push(Button("Artist image", "image", "stub:Artist image"))

    ' The picture and the words stand beside the buttons, and are drawn with them.
    down = 0
    left = 31
    beside = []
    if artist.art <> ""
        left = 254
        beside.Push({ kind: "picture", art: artist.art, icon: "", x: 31, dy: 0, w: 192, h: 192 })
    end if
    if artist.bio <> ""
        lines = TextLines(artist.bio, 1249 - left, 9.3)
        if lines > 7 then lines = 7
        down = lines * 32 + 24
        beside.Push(Merge(Words(artist.bio, 19), { x: left, dy: 0, w: 1249 - left, h: lines * 32, lines: lines, spacing: 6 }))
    end if
    for each b in beside
        b.dy = -down
    end for
    buttons[0].x = left
    beside.Append(buttons)
    page.y = page.y + down
    AddLine(page, beside, 47, 32, { lead: down + 78, tall: 192 })
    under = 109 + 192 + 32
    if artist.art <> "" and page.y < under then page.y = under

    for each part in [{ title: "Albums", cards: artist.albums, shape: "album" }, { title: "Appears On", cards: artist.compilations, shape: "album" }, { title: "Similar Artists", cards: artist.similar, shape: "artist" }]
        if part.cards.Count() > 0
            AddTitle(page, part.title)
            AddGrid(page, ServerCards(part.cards, part.shape, 160))
            page.y = page.y + 14
        end if
    end for
    return page
end function

' How many lines text takes in a column, from an average letter's width.
function TextLines(text as string, w as integer, letter as float) as integer
    lines = Int(Len(text) * letter / w) + 1
    return lines
end function

function AlbumPage(album as object) as object
    page = NewPage()
    id = album.id.ToStr()
    AddHeading(page, album.title)
    year = ""
    if album.year > 0 then year = album.year.ToStr()
    AddLine(page, [
        { kind: "picture", art: album.art, icon: "disc", x: 31, w: 288, h: 284 }
        Merge(Words(year, 19), { x: 31, dy: 331, w: 288, h: 28, align: "center" })
        Merge(Button("Play All", "play", "playalbum:" + id, "main"), { x: 350, start: true })
        Button("Shuffle", "shuffle", "shufflealbum:" + id)
        Button("Edit", "pencil", "stub:Editing an album")
        { kind: "link", x: 31, dy: 299, w: 288, h: 32, text: album.artist, action: "artist:" + album.artistId.ToStr() }
    ], 47, 21, { tall: 360 })

    discs = false
    for each t in album.tracks
        if t.disc > 1 then discs = true
    end for
    disc = -1
    n = 0
    for each t in album.tracks
        at = t.disc
        if at < 1 then at = 1
        if discs and at <> disc
            AddLine(page, [Merge(Words("Disc " + at.ToStr(), 18, true), { x: 362 })], 34, 6)
            disc = at
        end if
        number = ""
        if t.track > 0 then number = t.track.ToStr()
        guest = ""
        if t.artist <> album.artist then guest = t.artist
        AddLine(page, [
            { kind: "stripe", x: 350, w: 898, h: 45, on: n mod 2 = 0 }
            { kind: "track", x: 350, w: 716, h: 45, number: number, text: t.title, context: guest, action: "track:" + id + ":" + t.id.ToStr() }
            Merge(SmallButton("", "list-plus", "stub:Adding to a playlist", "bare"), { x: 1078, w: 50, dy: 4 })
            Merge(SmallButton("", "radio", "mixtrack:" + t.id.ToStr(), "bare"), { x: 1130, w: 50, dy: 4 })
            Merge(SmallButton("Edit", "", "stub:Editing a song", "bare"), { x: 1182, w: 62, dy: 4 })
        ], 45, 0)
        n = n + 1
    end for
    return page
end function

' found is /search's answer, or invalid before the first search.
function SearchPage(query as string, found as dynamic) as object
    page = NewPage()
    page.panel = { x: 304, y: 72, w: 672, h: 0 }
    page.over = true
    page.y = 99
    AddLine(page, [
        { kind: "field", x: 331, w: 534, h: 49, text: query, hint: "Search artists, albums, songs...", action: "typesearch", start: true }
        Merge(SmallButton("Close", "", "back"), { x: 877, dy: 6 })
    ], 49, 23)
    if found = invalid then return page
    rows = 0
    for each section in found.sections
        AddLine(page, [Merge(Words(UCase(section.label), 18, true), { x: 331 })], 27, 4)
        for each hit in section.rows
            context = ""
            if hit.context <> invalid then context = hit.context
            AddLine(page, [{ kind: "result", x: 331, w: 618, h: 43, text: hit.text, context: context, action: SearchAction(hit.href) }], 43, 0)
            rows = rows + 1
        end for
        page.y = page.y + 14
    end for
    if rows = 0 then AddLine(page, [Merge(Words("Nothing matches " + query + ".", 21), { x: 331 })], 30, 14)
    return page
end function

function SettingsPage(server as string) as object
    page = NewPage()
    AddHeading(page, "Settings")
    where = "Not set yet"
    if server <> "" then where = server
    for each c in [
        ["Server", where, "server"]
        ["Libraries", "Manage media library paths", ""]
        ["Features", "Turn optional behaviors on or off", ""]
        ["Integrations", "API keys for metadata, artwork, and subtitle services", ""]
        ["Subtitles", "Subtitle defaults and appearance; default audio language", ""]
        ["Job Status", "Background work and its progress", ""]
        ["This screen", "Layout, size and color", ""]
        ["About", "Version, health and credits", ""]
    ]
        action = c[2]
        if action = "" then action = "stub:" + c[0]
        AddLine(page, [{ kind: "setting", title: c[0], subtitle: c[1], action: action, w: 1217, h: 98 }], 98, 21)
    end for
    return page
end function

' The menu's sections besides Music and TV, none of which work here yet.
function Sections() as object
    return {
        movies: { title: "Movies", heading: "Movies", tabs: ["Recent", "Movies"], row: "movies" }
        photos: { title: "Home Media", heading: "Home Media", tabs: ["All", "By Date", "Folders", "Videos"], row: "" }
        books: { title: "Books", heading: "Books", tabs: [], row: "books" }
        audiobooks: { title: "Audiobooks", heading: "Audiobooks", tabs: [], row: "audiobooks" }
        podcasts: { title: "Podcasts", heading: "Podcasts", tabs: [], row: "" }
        noise: { title: "Noise Generator", heading: "Noise Generator", tabs: [], row: "" }
        free: { title: "Free Resources", heading: "Free Resources", tabs: [], row: "" }
    }
end function

function SectionPage(key as string, front as dynamic) as object
    info = Sections()[key]
    page = NewPage()
    AddHeading(page, info.heading)
    if info.tabs.Count() > 0
        tabs = []
        for each name in info.tabs
            tabs.Push({ text: name, action: "soon:" + key })
        end for
        AddTabs(page, tabs, 0, true)
    end if
    AddLine(page, [Merge(Words(SoonTitle(info.title) + ". " + SoonText(), 21), { w: 1217 })], 30, 22)
    AddLine(page, [Button("Go to Music", "music", "music", "main")], 47, 32)
    if front <> invalid and info.row <> "" then AddFrontRows(page, front, info.row)
    return page
end function

function SoonTitle(what as string) as string
    if Right(what, 1) = "s" and Left(what, 6) <> "Adding" then return what + " aren't in the TV app yet"
    return what + " isn't in the TV app yet"
end function

function SoonText() as string
    return "Use Hespera on a computer, phone or tablet for that."
end function

' "Can't reach the server" and the like.
function TroublePage(message as string, buttons as object) as object
    page = NewPage()
    AddHeading(page, "Hespera")
    AddLine(page, [Merge(Words(message, 21), { w: 1217, h: 64, lines: 2 })], 64, 20)
    AddLine(page, buttons, 47, 20)
    return page
end function

function MenuPage() as object
    page = NewPage()
    page.panel = { x: 0, y: 0, w: 458, h: 720, solid: true }
    page.y = 21
    AddLine(page, [{ kind: "logo", x: 21, w: 224, h: 47, small: true }], 47, 18)
    names = Sections()
    AddLine(page, [{ kind: "menu", x: 21, w: 415, h: 60, icon: "music", text: "Music", action: "music" }], 60, 13)
    AddLine(page, [{ kind: "menu", x: 21, w: 415, h: 60, icon: "tv", text: "TV Shows", action: "tv" }], 60, 13)
    for each s in [["movies", "film"], ["photos", "image"], ["books", "book"], ["audiobooks", "headphones"], ["podcasts", "radio"], ["noise", "audio-lines"], ["free", "gift"]]
        AddLine(page, [{ kind: "menu", x: 21, w: 415, h: 60, icon: s[1], text: names[s[0]].title, action: "section:" + s[0] }], 60, 13)
    end for
    return page
end function

' The player's bar, 151 high at the bottom of the screen, and Back at the top.
' s is what is on: { lyrics, eq } and the icon on the big button.
function ControlsPage(s = { lyrics: false, eq: false, icon: "pause" } as object) as object
    page = NewPage()
    look = { "true": "on", "false": "player" }
    page.y = 21
    AddLine(page, [Merge(SmallButton("Back to Music", "arrow-left", "music"), { x: 21, w: 163, h: 39 })], 39, 531)
    AddLine(page, [
        { kind: "seek", action: "engage", x: 101, w: 983, h: 19 }
        { kind: "text", name: "time", text: "0:00", size: 18, bold: false, color: "muted", x: 1097, dy: -4, w: 160, h: 27 }
    ], 19, 17, { lead: 0 })
    big = { kind: "transport", w: 89, h: 59, dy: 6 }
    AddLine(page, [
        { kind: "button", x: 101, dy: 16, h: 38, look: look[s.lyrics.ToStr()], text: "Lyrics", icon: "mic-vocal", action: "lyrics" }
        { kind: "button", x: 230, dy: 16, h: 38, look: "player", text: "Playlist", icon: "list-music", action: "playlistmenu", after: "chevron-down" }
        { kind: "button", x: 384, dy: 16, h: 38, look: look[s.eq.ToStr()], text: "EQ", icon: "sliders-vertical", action: "eq", after: "chevron-down" }
        Merge({ x: 510, icon: "skip-back", action: "player:prev" }, big)
        Merge({ x: 617, icon: "rewind", action: "player:back" }, big)
        { kind: "transport", x: 725, dy: 1, w: 112, h: 70, icon: s.icon, name: "toggle", action: "player:toggle", start: true }
        Merge({ x: 855, icon: "fast-forward", action: "player:forward" }, big)
        Merge({ x: 963, icon: "skip-forward", action: "player:next" }, big)
        { kind: "clock", x: 1064, dy: 16, w: 130, h: 38, size: 24 }
    ], 71, 0, { lead: 0 })
    return page
end function

function PlaylistMenuPage() as object
    page = NewPage()
    page.panel = { x: 230, y: 506, w: 290, h: 116, solid: true, round: true }
    page.y = 515
    for each c in [["list-plus", "Add this song", "stub:Adding to a playlist"], ["list-music", "Show playlist", "showqueue"]]
        AddLine(page, [{ kind: "menuitem", x: 240, w: 270, h: 45, icon: c[0], text: c[1], action: c[2] }], 45, 8)
    end for
    return page
end function

' The equalizer, above its button: the presets, then a slider for each band that
' takes Up and Down after OK. eq is { name, bands }.
function EqPage(eq as object) as object
    page = NewPage()
    page.panel = { x: 384, y: 303, w: 620, h: 319, solid: true, round: true }
    page.y = 318
    items = []
    for each p in EqPresets()
        b = Merge(SmallButton(p.title, "", "eqpick:" + p.name, "player"), { x: 399 + 119 * items.Count(), w: 114 })
        if p.name = eq.name
            b.look = "on"
            b.start = true
        end if
        items.Push(b)
        if items.Count() = 5
            AddLine(page, items, 36, 9, { lead: 0 })
            items = []
        end if
    end for
    page.y = page.y + 8
    names = ["32", "64", "125", "250", "500", "1k", "2k", "4k", "8k", "16k"]
    for i = 0 to 9
        items.Push({ kind: "band", action: "engage", x: 402 + 59 * i, w: 53, h: 190, band: i, value: eq.bands[i], text: names[i] })
    end for
    AddLine(page, items, 190, 0, { lead: 0 })
    return page
end function

' The songs waiting to play, in the drawer on the right.
function QueuePage(tracks as object, index as integer) as object
    page = NewPage()
    page.panel = { x: 715, y: 0, w: 565, h: 720, solid: true }
    page.y = 21
    AddLine(page, [
        Merge(Words("Playlist", 21, true, "text"), { x: 739, h: 32 })
        Merge(SmallButton("", "x", "back"), { x: 1204, w: 53, h: 32 })
    ], 32, 17)
    for i = 0 to tracks.Count() - 1
        AddLine(page, [QueueRow(tracks[i], i, index)], 39, 0)
    end for
    return page
end function

' Song i of the queue while the one at index plays. Its line is i + 1: the
' heading is the first.
function QueueRow(t as object, i as integer, index as integer) as object
    text = t.title
    if t.artist <> "" then text = t.artist + " - " + t.title
    mark = ""
    if i < index then mark = "check"
    if i = index then mark = "play"
    row = { kind: "queued", x: 739, w: 518, h: 39, text: text, icon: mark, stripe: i mod 2 = 0, action: "jump:" + i.ToStr() }
    if i = index then row.start = true
    return row
end function

' The rows whose mark changes when the song goes from one place to another.
function QueueChange(tracks as object, was as integer, index as integer) as object
    first = was
    last = index
    if index < was
        first = index
        last = was
    end if
    rows = []
    for i = first to last
        rows.Push(QueueRow(tracks[i], i, index))
    end for
    return { first: first + 1, rows: rows }
end function

' --- The years slider: a window of years over a tape ---

' The last ten years of the library, as the full app starts.
function EraStart(first as integer, last as integer) as object
    begin = last - 9
    if begin < first then begin = first
    return { begin: begin, last: last }
end function

function EraText(span as object) as string
    return span.begin.ToStr() + " " + Chr(8211) + " " + span.last.ToStr()
end function

function EraSlide(span as object, by as integer, first as integer, last as integer) as object
    wide = span.last - span.begin
    begin = span.begin + by
    if begin > last - wide then begin = last - wide
    if begin < first then begin = first
    return { begin: begin, last: begin + wide }
end function

' Wider or narrower around its middle, never under one year.
function EraResize(span as object, by as integer, first as integer, last as integer) as object
    begin = span.begin - by
    finish = span.last + by
    if finish < begin
        begin = Int((span.begin + span.last) / 2)
        finish = begin
    end if
    if begin < first then begin = first
    if finish > last then finish = last
    return { begin: begin, last: finish }
end function

' Where the tape's marks go: { x, h, label }. A mark per year up to 40 years,
' else every second year; taller at 5, tallest and numbered at 10.
function EraMarks(first as integer, last as integer, w as integer) as object
    marks = []
    each_ = 1
    if last - first > 40 then each_ = 2
    y = first
    if y mod each_ <> 0 then y = y + 1
    while y <= last
        mark = { x: Int(w * (y - first) / (last - first + 1)), h: 6, label: "" }
        if y mod 10 = 0
            mark.h = 12
            mark.label = Right(y.ToStr(), 2)
            if y mod 100 = 0 then mark.label = y.ToStr()
        else if y mod 5 = 0
            mark.h = 9
        end if
        marks.Push(mark)
        y = y + each_
    end while
    return marks
end function

' --- Small things the drawing needs ---

' The background's colour at a height, for covering a picture's square corners.
function GradientAt(y as float) as string
    if y < 0 then y = 0
    if y > 720 then y = 720
    k = y / 720
    return "0x" + Hex2(49 + (11 - 49) * k) + Hex2(46 + (16 - 46) * k) + Hex2(129 + (38 - 129) * k) + "FF"
end function

function Hex2(value as float) as string
    text = StrI(Int(value + 0.5), 16)
    text = UCase(text.Trim())
    if Len(text) < 2 then text = "0" + text
    return text
end function

' Noto Sans, the font the app carries, has Latin, Greek and Cyrillic letters.
' Anything else is left to the TV's own font.
function InOurFont(text as string) as boolean
    for i = 1 to Len(text)
        c = Asc(Mid(text, i, 1))
        if c > &h52F and (c < &h1E00 or c > &h206F) and (c < &h2100 or c > &h215F) then return false
    end for
    return true
end function

function ClockText(hours as integer, minutes as integer, wide as boolean) as string
    mm = minutes.ToStr()
    if Len(mm) < 2 then mm = "0" + mm
    if wide then return hours.ToStr() + ":" + mm
    half = " AM"
    if hours >= 12 then half = " PM"
    h = hours mod 12
    if h = 0 then h = 12
    return h.ToStr() + ":" + mm + half
end function

' How far to scroll so a line and its heading are on the screen.
function ScrollFor(line as object, scroll as integer, first as boolean, bottom as integer) as integer
    if first then return 0
    top = line.y - line.lead
    if top < 0 then top = 0
    under = line.y + line.h + 24
    if under - scroll > 720 then scroll = under - 720
    if top < scroll then scroll = top
    if scroll > bottom - 720 then scroll = bottom - 720
    if scroll < 0 then scroll = 0
    return scroll
end function
