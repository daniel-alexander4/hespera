' The TV pages, and what the video player puts over the picture. The rules are
' the ones at the top of pages.brs; places come from the full app at 1280x720.

' Home cards, and every card the TV pages get: what one opens decides its shape.
function OpenCard(c as object, w as integer) as object
    parts = c.open.Split(":")
    shape = parts[0]
    action = c.open
    if shape = "show" or shape = "season"
        shape = "tv"
    else if shape = "person"
        action = "stub:Actor pages"
    else if shape = "elsewhere"
        action = "elsewhere:" + c.title
        shape = "tv"
    else if parts.Count() = 1
        action = "soon:" + shape
    end if
    if shape = "artist" and c.art = "" then w = 156
    made = Card(action, c.title, c.subtitle, c.art, shape, w)
    made.progress = c.progress
    made.pills = c.pills
    return made
end function

function OpenCards(cards as object, w as integer) as object
    out = []
    for each c in cards
        out.Push(OpenCard(c, w))
    end for
    return out
end function

' showing: recent or shows; listing is the first page of shows.
function TvPage(tv as object, showing as string, listing = invalid as dynamic) as object
    page = NewPage()
    AddHeading(page, "TV")
    libraries = []
    active = 0
    for i = 0 to tv.libraries.Count() - 1
        lib = tv.libraries[i]
        libraries.Push({ text: lib.name, action: "tvlibrary:" + lib.id.ToStr() })
        if lib.active then active = i
    end for
    if libraries.Count() > 1 then AddTabs(page, libraries, active, false)
    at = 0
    if showing = "shows" then at = 1
    AddTabs(page, [{ text: "Recent", action: "tvtab:recent" }, { text: "Shows", action: "tvtab:shows" }], at, true)
    if showing = "shows"
        if tv.unmatched > 0
            note = " shows need matching"
            if tv.unmatched = 1 then note = " show needs matching"
            AddLine(page, [Merge(SmallButton(tv.unmatched.ToStr() + note, "", "stub:Matching shows"), { after: "arrow-right" })], 36, 20)
        end if
        AddGrid(page, OpenCards(listing.cards, 160))
        if listing.cards.Count() = 0 then AddLine(page, [Words("No TV shows here yet.", 21)], 30, 20)
        return page
    end if
    AddRow(page, "Continue Watching", OpenCards(tv.watching, 192))
    AddRow(page, "Recently Added", OpenCards(tv.added, 192))
    if tv.watching.Count() + tv.added.Count() = 0 then AddLine(page, [Words("No TV shows here yet.", 21)], 30, 20)
    return page
end function

sub AddPart(page as object, text as string)
    AddLine(page, [Words(text, 31, true, "text")], 47, 5)
end sub

function ShowPage(series as object) as object
    page = NewPage()
    if series.backdrop <> "" then AddLine(page, [{ kind: "picture", art: series.backdrop, icon: "", w: 512, h: 288 }], 288, 20)
    AddLine(page, [Merge(Words(series.name, 31, true, "text"), { w: 1217 })], 47, 11)
    tags = []
    if series.year <> "" then tags.Push({ kind: "tag", text: series.year, h: 35 })
    if series.pills.Count() > 0 then tags.Push({ kind: "status", pills: series.pills, action: "status:" + series.id, h: 29, dy: 3 })
    for each g in series.genres
        tags.Push({ kind: "tag", text: g, h: 35 })
    end for
    if tags.Count() > 0 then AddLine(page, tags, 35, 32, { gap: 10 })
    if series.library
        buttons = [SmallButton("Scan for new episodes", "rotate-cw", "stub:Scanning a show"), SmallButton("Detect intros", "skip-forward", "stub:Detecting intros")]
        if series.canFix then buttons.Push(SmallButton("Fix match", "search", "stub:Fix match"))
        buttons.Push(SmallButton("Delete show", "trash", "stub:Deleting a show"))
        AddLine(page, buttons, 36, 22)
    end if
    if series.nextLine <> "" then AddLine(page, [{ kind: "note", icon: "calendar-clock", text: series.nextLine, w: 1217, h: 28 }], 28, 10)
    if series.checked <> "" then AddLine(page, [Merge(Words(series.checked, 18), { w: 1217 })], 26, 12)
    if series.overview <> ""
        lines = TextLines(series.overview, 1217, 10.3)
        if lines > 8 then lines = 8
        AddLine(page, [Merge(Words(series.overview, 21), { w: 1217, h: lines * 32, lines: lines, spacing: 3 })], lines * 32, 30)
    end if

    AddPart(page, "Seasons")
    if series.note <> "" then AddLine(page, [Merge(Words(series.note, 18), { w: 1217 })], 26, 12)
    if series.seasons.Count() = 0 then AddLine(page, [Words("No seasons found.", 21)], 30, 20)
    cards = []
    for each s in series.seasons
        made = OpenCard(s, 160)
        if s.have > 0 then made.badge = s.have.ToStr()
        if s.dim then made.dim = 0.6
        made.checked = s.subtitle = "Watched"
        made.under = []
        for each text in [s.line2, s.next]
            if text <> "" then made.under.Push(text)
        end for
        made.h = made.h + 25 * made.under.Count()
        cards.Push(made)
    end for
    AddGrid(page, cards)
    page.y = page.y + 14

    if series.extras.Count() > 0
        AddPart(page, "Extras")
        for each e in series.extras
            about = e.category
            if e.minutes > 0
                if about <> "" then about = about + " " + Chr(183) + " "
                about = about + e.minutes.ToStr() + " min"
            end if
            row = [{ kind: "result", icon: "play", text: e.title, context: about, action: "watch:" + e.file.ToStr(), x: 31, w: 760, h: 43 }]
            if e.progress > 0 then row.Push({ kind: "bar", part: e.progress, x: 805, dy: 18, w: 180, h: 7 })
            AddLine(page, row, 43, 4)
        end for
        page.y = page.y + 22
    end if
    for each part in [{ title: "Cast", cards: series.cast }, { title: "More Like This", cards: series.similar }]
        if part.cards.Count() > 0
            AddPart(page, part.title)
            cards = OpenCards(part.cards, 192)
            tallest = 0
            for each c in cards
                if c.h > tallest then tallest = c.h
            end for
            AddLine(page, cards, tallest, 26, { gap: 16, scrolls: true })
        end if
    end for
    return page
end function

' file is the episode the ring starts on, 0 for none.
function SeasonPage(season as object, file = 0 as integer) as object
    page = NewPage()
    AddHeading(page, season.title)
    id = season.season.ToStr() + ":" + season.series
    if season.overview <> ""
        lines = TextLines(season.overview, 1217, 10.3)
        if lines > 6 then lines = 6
        AddLine(page, [Merge(Words(season.overview, 21), { w: 1217, h: lines * 32, lines: lines, spacing: 3 })], lines * 32, 22)
    end if
    if season.premiere <> "" then AddLine(page, [{ kind: "note", icon: "calendar-clock", text: season.premiere, w: 1217, h: 28 }], 28, 14)
    if season.note <> "" then AddLine(page, [Merge(Words(season.note, 18), { w: 1217 })], 26, 16)
    if season.total > 0
        done = season.watched = season.total
        text = season.watched.ToStr() + " of " + season.total.ToStr() + " watched"
        mark = "Mark season watched"
        to_ = "1"
        if done
            text = "All " + season.total.ToStr() + " watched"
            mark = "Mark season unwatched"
            to_ = "0"
        end if
        AddLine(page, [Merge(Words(text, 19), { dy: 4 }), SmallButton(mark, "", "mark:" + to_ + ":0:" + id)], 36, 21, { gap: 20 })
    end if
    if season.episodes.Count() = 0 then AddLine(page, [Words("No episodes found for this season.", 21)], 30, 20)
    for each e in season.episodes
        AddEpisode(page, e, id, file)
    end for
    return page
end function

sub AddEpisode(page as object, e as object, season as string, file as integer)
    faded = 1.0
    if e.watched
        faded = 0.6
    else if e.airs <> ""
        faded = 0.75
    else if e.file = 0
        faded = 0.5
    end if
    pills = []
    pills.Append(e.pills)
    if e.corrupt then pills.Push({ kind: "partial", label: "corrupt" })
    wide = 549 - 110 * pills.Count()
    rows = 1
    if TextLines(e.name, wide - 12, 11.5) > 1 then rows = 2
    name = { kind: "name", text: e.name, checked: e.watched, x: 312, dy: 16, w: wide, h: 12 + rows * 25, lines: rows }
    if e.file > 0
        name.action = "watch:" + e.file.ToStr()
        if e.file = file then name.start = true
    end if
    icon = "image"
    items = [
        { kind: "picture", art: e.art, icon: icon, x: 31, dy: 16, w: 187, h: 105 }
        Merge(Words(e.number.ToStr(), 21, true), { x: 239, dy: 16, w: 52, h: 37, align: "center" })
        name
    ]
    if pills.Count() > 0 then items.Push({ kind: "status", pills: pills, dy: 20, h: 29 })
    down = 16 + name.h
    if e.date <> ""
        items.Push(Merge(Words(e.date, 18), { x: 312, dy: down, w: 549, h: 27 }))
        down = down + 27
    end if
    if e.progress > 0
        items.Push({ kind: "bar", part: e.progress, x: 312, dy: down + 7, w: 360, h: 7 })
        down = down + 21
    end if
    if e.overview <> ""
        lines = TextLines(e.overview, 549, 8.9)
        if lines > 4 then lines = 4
        items.Push(Merge(Words(e.overview, 18), { x: 312, dy: down + 6, w: 549, h: lines * 26, lines: lines, spacing: 1 }))
        down = down + 6 + lines * 26
    end if
    for each item in items
        if faded < 1 then item.dim = faded
    end for
    if e.airs <> "" then items.Push(Merge(Words(e.airs, 18), { x: 881, dy: 20, w: 368, h: 30 }))
    if e.file > 0
        to_ = "1"
        mark = "Mark watched"
        left = 881
        if e.watched
            to_ = "0"
            mark = "Mark unwatched"
            left = 860
        else
            items.Push({ kind: "corner", x: 1235, dy: 0, w: 14, h: 14 })
        end if
        play = Merge(SmallButton("Play", "play", "watch:" + e.file.ToStr(), "main"), { x: left, dy: 16 })
        items.Push(play)
        items.Push(Merge(SmallButton(mark, "", "mark:" + to_ + ":" + e.file.ToStr() + ":" + season), { dy: 16 }))
        items.Push(Merge(SmallButton("Delete", "trash", "stub:Deleting an episode"), { dy: 16 }))
    end if
    h = down + 16
    if h < 137 then h = 137
    AddLine(page, items, h, 0, { lead: 0, gap: 8 })
    AddLine(page, [{ kind: "rule", w: 1217 }], 1, 0)
end sub

' --- The video player ---

function Short(text as string, most as integer) as string
    if Len(text) <= most then return text
    return Left(text, most - 1).Trim() + Chr(8230)
end function

' "en · Full": what the file calls a track.
function TrackName(t as object, kind as string) as string
    name = ""
    if t.language <> invalid then name = t.language
    if t.title <> invalid and t.title <> ""
        if name <> "" then name = name + " " + Chr(183) + " "
        name = name + t.title
    end if
    if name = "" then name = kind + " " + t.ordinal.ToStr()
    return name
end function

function PickedName(tracks as object, picked as integer, kind as string, none as string) as string
    if tracks <> invalid
        for each t in tracks
            if t.ordinal = picked then return TrackName(t, kind)
        end for
    end if
    return none
end function

' What is over the picture: a title line, the seek bar, two rows of buttons and
' the cast, which is below the screen until the ring goes down to it. s is the
' player's state (VideoView.brs).
function VideoControls(s as object) as object
    page = NewPage()
    page.y = 440
    AddLine(page, [{ kind: "fade", x: 0, w: 1280, h: 280 }, { kind: "shade", x: 0, dy: 280, w: 1280, h: 300 }], 0, 56)
    title = [Merge(Words(s.title, 21, true, "text"), { x: 46, w: 940, h: 30 })]
    if s.skip <> "" then title.Push(Merge(SmallButton(s.skip, "skip-forward", "video:skip", "player"), { x: 1046, w: 188, dy: -3 }))
    AddLine(page, title, 30, 8, { lead: 720 })
    AddLine(page, [
        { kind: "seek", action: "engage", x: 46, w: 1030, h: 19 }
        { kind: "text", name: "time", text: "", size: 18, bold: false, color: "text", x: 1090, dy: -4, w: 160, h: 27 }
    ], 19, 11, { lead: 720 })
    small = { kind: "transport", w: 67, h: 45, dy: 8, glyph: 28 }
    moves = [
        Merge({ x: 435, icon: "skip-back", action: "video:prev" }, small)
        Merge({ x: 516, icon: "rewind", action: "video:rewind" }, small)
        { kind: "transport", x: 597, w: 85, h: 62, glyph: 36, icon: s.toggle, name: "toggle", action: "video:toggle", start: true }
        Merge({ x: 696, icon: "fast-forward", action: "video:forward" }, small)
    ]
    if s.next then moves.Push(Merge({ x: 777, icon: "skip-forward", action: "video:next" }, small))
    moves.Push({ kind: "clock", x: 1104, dy: 12, w: 130, h: 38, size: 24 })
    AddLine(page, moves, 62, 8, { lead: 720 })

    look = ["player", "on"]
    extras = [
        Merge(SmallButton("1" + Chr(215), "", "stub:Playback speed", "player"), { x: 46 })
        Merge(SmallButton("Subtitles: " + Short(s.subtitle, 14), "", "video:subs", "player"), { after: "chevron-down" })
        Merge(SmallButton("Audio: " + Short(s.audio, 14), "", "video:audio", "player"), { after: "chevron-down" })
    ]
    if s.segments then extras.Push(SmallButton("Auto-skip", "", "video:autoskip", look[Flag(s.autoSkip)]))
    if s.ads then extras.Push(SmallButton("Mute ads", "", "video:muteads", look[Flag(s.muteAds)]))
    sound = "volume"
    if s.muted then sound = "volume-x"
    x = 1001
    for each b in [[sound, "video:mute"], ["audio-lines", "video:boost"], ["rotate-cw", "video:reload"], ["maximize", "fullscreen"]]
        lit = look[Flag(b[1] = "video:boost" and s.boost)]
        extras.Push(Merge(SmallButton("", b[0], b[1], lit), { x: x, w: 53 }))
        x = x + 60
    end for
    AddLine(page, extras, 36, 14, { lead: 720, gap: 8 })

    if s.cast.Count() = 0 then return page
    AddLine(page, [Merge(Words("Cast", 18, false, "text"), { x: 46 })], 26, 16)
    faces = []
    for each c in s.cast
        letter = UCase(Left(c.title.Trim(), 1))
        faces.Push({ kind: "face", action: "stub:Actor pages", title: c.title, subtitle: c.subtitle, art: c.art, letter: letter, w: 110, h: 150 })
    end for
    AddLine(page, faces, 150, 24, { gap: 10, scrolls: true, name: "cast", lead: 40 })
    return page
end function

function Flag(on as boolean) as integer
    if on then return 1
    return 0
end function

' The list of subtitles or sound tracks, in the drawer on the right. Only
' subtitles made of words are offered: the TV app can't show picture ones.
function TracksPage(kind as string, tracks as dynamic, picked as integer) as object
    page = NewPage()
    page.panel = { x: 715, y: 0, w: 565, h: 720, solid: true }
    page.y = 21
    heading = "Audio"
    if kind = "sub" then heading = "Subtitles"
    AddLine(page, [
        Merge(Words(heading, 21, true, "text"), { x: 739, h: 32 })
        Merge(SmallButton("", "x", "video:close"), { x: 1204, w: 53, h: 32 })
    ], 32, 17)
    rows = []
    if kind = "sub" then rows.Push({ text: "Off", n: 0 })
    if tracks <> invalid
        for each t in tracks
            if kind = "audio"
                rows.Push({ text: TrackName(t, "Audio"), n: t.ordinal })
            else if t.text = true
                rows.Push({ text: TrackName(t, "Subtitle"), n: t.ordinal })
            end if
        end for
    end if
    for each r in rows
        row = { kind: "queued", x: 739, w: 518, h: 43, text: r.text, icon: "", stripe: false, action: kind + ":" + r.n.ToStr() }
        if r.n = picked
            row.icon = "check"
            row.start = true
        end if
        AddLine(page, [row], 43, 0)
    end for
    if kind = "sub" then AddLine(page, [{ kind: "queued", x: 739, w: 518, h: 43, text: "Search subtitles" + Chr(8230), icon: "search", stripe: false, action: "stub:Searching for subtitles" }], 43, 0)
    return page
end function

' When a file ends: the next one, or the day the next one airs.
function UpNextPage(nextAirs as string) as object
    page = NewPage()
    page.panel = { x: 860, y: 560, w: 389, h: 122, solid: true, round: true }
    page.y = 576
    text = UpNextText(8)
    buttons = [Merge(SmallButton("Play now", "play", "video:next", "main"), { x: 880 }), SmallButton("Cancel", "", "back")]
    if nextAirs <> ""
        text = "Next episode " + nextAirs
        buttons = [Merge(SmallButton("Close", "", "back"), { x: 880 })]
    end if
    AddLine(page, [{ kind: "text", name: "left", text: text, size: 19, bold: true, color: "text", x: 880, w: 350, h: 30 }], 30, 14)
    AddLine(page, buttons, 36, 0)
    return page
end function

function UpNextText(left_ as integer) as string
    return "Up next in " + left_.ToStr() + "s"
end function

' Nothing plays: why, and what can be done. It covers the screen.
function CantPlayPage(title as string, message as string) as object
    page = NewPage()
    page.panel = { x: 290, y: 250, w: 700, h: 220, solid: true, round: true }
    page.y = 274
    AddLine(page, [Merge(Words(title, 21, true, "text"), { x: 320, w: 640 })], 32, 10)
    AddLine(page, [Merge(Words(message, 19), { x: 320, w: 640, h: 84, lines: 3 })], 84, 14)
    AddLine(page, [Merge(SmallButton("Try again", "rotate-cw", "video:retry", "main"), { x: 320 }), SmallButton("Go back", "", "back")], 36, 0)
    return page
end function
