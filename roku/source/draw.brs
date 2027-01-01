' Draws one item of a page (pages.brs) and repaints it when it is selected.
' White is selected, peach is on, grey is everything else, as in the full app.

function Ink(name as string) as string
    colors = {
        text: "0xCDD6F4FF", muted: "0xA6ADC8FF", card: "0x313244FF", border: "0x45475AFF", main: "0x494C63FF"
        accent: "0xFAB387FF", accentdim: "0x41363CFF", link: "0x89B4FAFF", dark: "0x1E1E2EFF", panel: "0x181825FF"
        soft: "0x9399B2FF", clear: "0x00000000", ring: "0xFFFFFFFF", warn: "0xF9E2AFFF", good: "0xA6E3A1FF", drawer: "0x0B1026FF"
    }
    return colors[name]
end function

' Fonts are shared: a page has hundreds of labels in a handful of sizes.
function FontFor(size as integer, bold as boolean, text as string) as object
    ours = InOurFont(text)
    key = size.ToStr() + bold.ToStr() + ours.ToStr()
    if m.fonts = invalid then m.fonts = {}
    if m.fonts[key] = invalid
        font = CreateObject("roSGNode", "Font")
        if ours
            font.uri = "pkg:/fonts/NotoSans-Regular.ttf"
            if bold then font.uri = "pkg:/fonts/NotoSans-Bold.ttf"
        else
            font.uri = "font:SystemFontFile"
            if bold then font.uri = "font:BoldSystemFontFile"
        end if
        font.size = size
        m.fonts[key] = font
    end if
    return m.fonts[key]
end function

function AddText(parent as object, text as string, size as integer, bold as boolean, color as string, x as float, y as float, w as float, h as float, align = "left" as string) as object
    label = parent.CreateChild("Label")
    label.font = FontFor(size, bold, text)
    label.text = text
    label.color = Ink(color)
    label.translation = [x, y]
    if w > 0 then label.width = w
    label.height = h
    label.vertAlign = "center"
    label.horizAlign = align
    return label
end function

function AddShape(parent as object, shape as string, color as string, x as float, y as float, w as float, h as float) as object
    poster = parent.CreateChild("Poster")
    poster.translation = [x, y]
    poster.width = w
    poster.height = h
    poster.blendColor = color
    poster.uri = "pkg:/images/" + shape + ".9.png"
    return poster
end function

function AddBlock(parent as object, color as string, x as float, y as float, w as float, h as float) as object
    block = parent.CreateChild("Rectangle")
    block.translation = [x, y]
    block.width = w
    block.height = h
    block.color = color
    return block
end function

' prefix i_ is the small drawing, b_ the large one.
function AddIcon(parent as object, prefix as string, name as string, color as string, x as float, y as float, size as float) as object
    icon = parent.CreateChild("Poster")
    icon.translation = [x, y]
    icon.width = size
    icon.height = size
    icon.blendColor = Ink(color)
    icon.uri = "pkg:/images/" + prefix + name + ".png"
    return icon
end function

' Puts an item at x on its line. Returns what PaintItem and the ring need:
' { item, x, y, w, h, tint: [nodes to colour], box }.
function DrawItem(line as object, item as object, x as integer, server as string) as object
    y = 0
    if item.dy <> invalid then y = item.dy
    spot = line.CreateChild("Group")
    spot.translation = [x, y]
    d = { item: item, node: spot, x: x, y: y, w: item.w, h: item.h, tint: [], box: invalid }
    kind = item.kind
    if kind = "button"
        drawButton(d)
    else if kind = "card"
        drawCard(d, server)
    else if kind = "face"
        drawFace(d, server)
    else if kind = "name"
        drawName(d)
    else if kind = "tag"
        d.label = AddText(spot, item.text, 17, false, "text", 11, 0, 0, item.h)
        d.w = Int(d.label.boundingRect().width) + 23
        back = AddShape(spot, "round", Ink("panel"), 0, 0, d.w, item.h)
        spot.insertChild(back, 0)
        AddShape(spot, "edge", Ink("border"), 0, 0, d.w, item.h)
    else if kind = "status"
        d.w = 0
        for each p in item.pills
            d.w = d.w + drawPill(spot, p, d.w, 0) + 8
        end for
        d.w = d.w - 8
    else if kind = "note"
        AddIcon(spot, "i_", item.icon, "accent", 0, (item.h - 20) / 2, 20)
        AddText(spot, item.text, 18, false, "text", 30, 0, item.w - 30, item.h)
    else if kind = "bar"
        AddBlock(spot, Ink("panel"), 0, 0, item.w, item.h)
        AddBlock(spot, Ink("accent"), 0, 0, Int(item.w * item.part / 100), item.h)
    else if kind = "corner" or kind = "fade"
        mark = spot.CreateChild("Poster")
        mark.width = item.w
        mark.height = item.h
        if kind = "corner" then mark.blendColor = Ink("accent")
        mark.uri = "pkg:/images/" + kind + ".png"
    else if kind = "shade"
        AddBlock(spot, "0x000000E0", 0, 0, item.w, item.h)
    else if kind = "text"
        drawText(d)
    else if kind = "picture"
        drawPicture(d, server)
    else if kind = "track" or kind = "result" or kind = "queued"
        drawEntry(d)
    else if kind = "link"
        d.label = AddText(spot, item.text, 19, true, "link", 0, 0, 0, item.h)
        wide = d.label.boundingRect().width
        if wide > item.w - 12 then wide = item.w - 12
        d.label.width = wide
        ' Centred under the cover, with the ring around the words only.
        d.x = x + Int((item.w - wide) / 2)
        d.w = Int(wide)
        spot.translation = [d.x, y]
    else if kind = "logo"
        inset = 4
        text = 36
        if item.small = true
            inset = 0
            text = 31
        end if
        logo = spot.CreateChild("Poster")
        logo.translation = [inset, Int((item.h - 47) / 2)]
        logo.width = 47
        logo.height = 47
        logo.uri = "pkg:/images/logo.png"
        AddText(spot, "Hespera", text, true, "text", inset + 60, 0, 0, item.h)
    else if kind = "clock"
        size = 33
        if item.size <> invalid then size = item.size
        color = "text"
        if size < 33 then color = "muted"
        d.label = AddText(spot, "", size, size = 33, color, 0, 0, item.w, item.h, "right")
    else if kind = "pill"
        d.box = AddShape(spot, "pillbig", "0x3A3320FF", 0, 0, item.w, item.h)
        AddText(spot, item.text, 17, true, "warn", 0, 0, item.w, item.h, "center")
    else if kind = "util" or kind = "transport"
        d.box = AddShape(spot, "round", Ink("card"), 0, 0, item.w, item.h)
        edge = Ink("border")
        prefix = "i_"
        size = 20
        if kind = "transport"
            edge = Ink("muted")
            prefix = "b_"
            size = 37
            if item.h > 60 then size = 43
            if item.glyph <> invalid then size = item.glyph
        end if
        AddShape(spot, "edge", edge, 0, 0, item.w, item.h)
        d.icon = AddIcon(spot, prefix, item.icon, "text", (item.w - size) / 2, (item.h - size) / 2, size)
        d.tint.Push(d.icon)
    else if kind = "menu" or kind = "menuitem"
        size = 21
        if kind = "menu"
            AddShape(spot, "round", Ink("card"), 0, 0, item.w, item.h)
            AddShape(spot, "edge", Ink("border"), 0, 0, item.w, item.h)
        else
            size = 18
        end if
        AddIcon(spot, "i_", item.icon, "text", 20, (item.h - 23) / 2, 23)
        AddText(spot, item.text, size, kind = "menu", "text", 52, 0, item.w - 64, item.h)
    else if kind = "setting"
        AddShape(spot, "round", Ink("card"), 0, 0, item.w, item.h)
        AddShape(spot, "edge", Ink("border"), 0, 0, item.w, item.h)
        AddText(spot, item.title, 21, true, "text", 26, 16, 0, 32)
        AddText(spot, item.subtitle, 18, false, "muted", 26, 50, item.w - 52, 30)
    else if kind = "field"
        AddShape(spot, "round", Ink("panel"), 0, 0, item.w, item.h)
        AddShape(spot, "edge", "0x585B70FF", 0, 0, item.w, item.h)
        text = item.text
        color = "text"
        if text = ""
            text = item.hint
            color = "soft"
        end if
        AddText(spot, text, 21, false, color, 17, 0, item.w - 34, item.h)
    else if kind = "era"
        drawEra(d)
    else if kind = "seek"
        drawSeek(d)
    else if kind = "band"
        drawBand(d)
    else if kind = "rule"
        d.h = 1
        AddBlock(spot, Ink("border"), 0, 0, item.w, 1)
    else if kind = "stripe"
        if item.on then AddBlock(spot, "0xFFFFFF05", 0, 0, item.w, item.h)
    end if
    if item.dim <> invalid and kind <> "card" then spot.opacity = item.dim
    return d
end function

sub drawText(d as object)
    item = d.item
    w = 0
    if item.w <> invalid then w = item.w
    h = Int(item.size * 1.42)
    if item.h <> invalid then h = item.h
    align = "left"
    if item.align <> invalid then align = item.align
    d.label = AddText(d.node, item.text, item.size, item.bold, item.color, 0, 0, w, h, align)
    if item.lines <> invalid
        d.label.wrap = true
        d.label.maxLines = item.lines
        d.label.vertAlign = "top"
        if item.spacing <> invalid then d.label.lineSpacing = item.spacing
    end if
    d.h = h
    if w = 0 then d.w = Int(d.label.boundingRect().width)
end sub

' A button is as wide as its words, so those after it are placed once it is drawn.
sub drawButton(d as object)
    item = d.item
    look = item.look
    size = 18
    fill = "card"
    edge = "border"
    color = "text"
    if look = "main"
        fill = "main"
        edge = "main"
    else if look = "on"
        fill = "accent"
        edge = "accent"
        color = "dark"
    else if look = "bare" or look = "tab"
        fill = "clear"
        edge = "clear"
        color = "muted"
    else if look = "player"
        edge = "muted"
    end if
    d.fill = Ink(fill)
    d.color = Ink(color)
    pad = 13
    if item.h > 40 then pad = 20
    if look = "on" or look = "tab" then pad = 17

    d.box = AddShape(d.node, "round", d.fill, 0, 0, 40, item.h)
    border = AddShape(d.node, "edge", Ink(edge), 0, 0, 40, item.h)
    at = pad
    icon = invalid
    if item.icon <> ""
        icon = AddIcon(d.node, "i_", item.icon, color, at, (item.h - 20) / 2, 20)
        d.tint.Push(icon)
        at = at + 20
        if item.text <> "" then at = at + 13
    end if
    label = invalid
    if item.text <> ""
        label = AddText(d.node, item.text, size, look = "on", color, at, 0, 0, item.h)
        d.tint.Push(label)
        at = at + Int(label.boundingRect().width + 0.99)
    end if
    if item.after <> invalid
        d.tint.Push(AddIcon(d.node, "i_", item.after, color, at + 9, (item.h - 18) / 2, 18))
        at = at + 27
    end if
    w = at + pad
    if item.w <> invalid
        ' A set width: the contents go in its middle.
        shift = (item.w - w) / 2
        for each node in d.tint
            node.translation = [node.translation[0] + shift, node.translation[1]]
        end for
        w = item.w
    end if
    d.box.width = w
    border.width = w
    d.w = w
end sub

sub drawCard(d as object, server as string)
    item = d.item
    spot = d.node
    AddShape(spot, "round", Ink("card"), 0, 0, item.w, item.h)
    ' What shows until the picture arrives, or for good when there is none.
    AddBlock(spot, Ink("accentdim"), 1, 1, item.w - 2, item.picture)
    if item.dim <> invalid and item.art <> ""
        ' It would show through a faded picture.
    else if item.letter <> ""
        AddText(spot, item.letter, 42, true, "accent", 1, 1, item.w - 2, item.picture, "center")
    else if item.icon <> ""
        size = Int((item.w - 2) * 0.38)
        AddIcon(spot, "b_", item.icon, "accent", (item.w - size) / 2, 1 + (item.picture - size) / 2, size)
    end if
    if item.art <> ""
        art = AddArt(spot, item.art, server, 1, 1, item.w - 2, item.picture)
        if item.dim <> invalid then art.opacity = item.dim
    end if
    if item.progress > 0
        AddBlock(spot, Ink("panel"), 1, item.picture - 4, item.w - 2, 5)
        AddBlock(spot, Ink("accent"), 1, item.picture - 4, Int((item.w - 2) * item.progress / 100), 5)
    end if
    pillY = 9
    for each p in item.pills
        drawPill(spot, p, 9, pillY)
        pillY = pillY + 33
    end for
    d.corners = AddShape(spot, "corners", "0x312E81FF", 0, 0, item.w, item.h)
    AddShape(spot, "edge", Ink("border"), 0, 0, item.w, item.h)
    AddText(spot, item.title, 18, true, "text", 11, item.picture + 10, item.w - 22, 24)
    at = 11
    if item.checked = true
        AddIcon(spot, "i_", "check", "good", 11, item.picture + 38, 18)
        at = 34
    end if
    if item.subtitle <> "" then AddText(spot, item.subtitle, 18, false, "muted", at, item.picture + 35, item.w - at - 11, 24)
    if item.under <> invalid
        for i = 0 to item.under.Count() - 1
            AddText(spot, item.under[i], 17, false, "muted", 11, item.picture + 60 + 25 * i, item.w - 22, 24)
        end for
    end if
    if item.badge <> invalid
        wide = 24 + 10 * Len(item.badge)
        AddShape(spot, "pill", "0x11111BC7", item.w - wide - 9, 9, wide, 29)
        AddText(spot, item.badge, 18, true, "text", item.w - wide - 9, 9, wide, 28, "center")
    end if
end sub

' An actor over the picture: a face, a name and who they play.
sub drawFace(d as object, server as string)
    item = d.item
    spot = d.node
    AddShape(spot, "round", Ink("card"), 0, 0, item.w, item.h)
    AddShape(spot, "round", Ink("accentdim"), 6, 6, item.w - 12, 94)
    AddText(spot, item.letter, 32, true, "accent", 6, 6, item.w - 12, 94, "center")
    if item.art <> "" then AddArt(spot, item.art, server, 6, 6, item.w - 12, 94)
    AddShape(spot, "edge", Ink("border"), 0, 0, item.w, item.h)
    AddText(spot, item.title, 15, true, "text", 7, 102, item.w - 14, 22)
    AddText(spot, item.subtitle, 15, false, "muted", 7, 123, item.w - 14, 22)
end sub

' An episode's name. The ring goes around the words only.
sub drawName(d as object)
    item = d.item
    at = 0
    if item.action <> invalid then at = 12
    if item.checked
        AddIcon(d.node, "i_", "check", "good", at, 9, 20)
        at = at + 28
    end if
    d.label = AddText(d.node, item.text, 21, true, "text", at, 0, 0, item.h)
    wide = Int(d.label.boundingRect().width) + 1
    if item.lines > 1 or wide > item.w - at - 12
        wide = item.w - at - 12
        d.label.width = wide
        if item.lines > 1
            d.label.wrap = true
            d.label.maxLines = 2
        end if
    end if
    d.w = at + wide + 12
end sub

' Returns how wide it came out.
function drawPill(spot as object, p as object, x as integer, y as integer) as integer
    looks = {
        "new": ["0x94E2D5FF", "0x1D3331FF"], airing: ["0x89B4FAFF", "0x1E2A3AFF"], returning: ["0x89B4FAFF", "0x1E2A3AFF"]
        upcoming: ["0xCBA6F7FF", "0x2E2440FF"], missing: ["0xF38BA8FF", "0x3A1F28FF"], partial: ["0xF9E2AFFF", "0x3A3320FF"]
        complete: ["0xA6E3A1FF", "0x1E3326FF"]
    }
    look = looks[p.kind]
    if look = invalid then look = ["0xA6ADC8FF", "0x313244FF"]
    back = AddShape(spot, "pill", look[1], x, y, 60, 29)
    edge = AddShape(spot, "edgepill", look[0], x, y, 60, 29)
    label = AddText(spot, p.label, 18, true, "text", x + 10, y, 0, 28)
    label.color = look[0]
    w = Int(label.boundingRect().width) + 20
    back.width = w
    edge.width = w
    return w
end function

function AddArt(spot as object, art as string, server as string, x as integer, y as integer, w as integer, h as integer) as object
    poster = spot.CreateChild("Poster")
    poster.translation = [x, y]
    poster.width = w
    poster.height = h
    poster.loadWidth = w
    poster.loadHeight = h
    poster.loadDisplayMode = "scaleToZoom"
    poster.uri = ArtUrl(art, server)
    return poster
end function

sub drawPicture(d as object, server as string)
    item = d.item
    if item.icon <> "" and (item.dim = invalid or item.art = "")
        AddShape(d.node, "round", Ink("accentdim"), 0, 0, item.w, item.h)
        size = Int(item.w * 0.38)
        AddIcon(d.node, "b_", item.icon, "accent", (item.w - size) / 2, (item.h - size) / 2, size)
    end if
    if item.art <> "" then AddArt(d.node, item.art, server, 0, 0, item.w, item.h)
    d.corners = AddShape(d.node, "corners", "0x312E81FF", 0, 0, item.w, item.h)
end sub

' A song on an album, a search result or a song in the queue: words on the
' left, whose it is on the right.
sub drawEntry(d as object)
    item = d.item
    spot = d.node
    at = 10
    if item.stripe = true then AddBlock(spot, "0xFFFFFF05", 0, 0, item.w, item.h)
    if item.kind = "track"
        AddText(spot, item.number, 18, false, "muted", 0, 0, 41, item.h, "right")
        at = 52
    else if item.icon <> invalid and item.icon <> ""
        AddIcon(spot, "i_", item.icon, "accent", 8, (item.h - 17) / 2, 17)
        at = 32
    end if
    room = item.w - at - 10
    if item.context <> invalid and item.context <> ""
        note = AddText(spot, item.context, 18, false, "muted", 0, 0, 0, item.h, "right")
        wide = Int(note.boundingRect().width) + 1
        if wide > Int(room / 2) then wide = Int(room / 2)
        note.width = wide
        note.translation = [item.w - 10 - wide, 0]
        room = room - wide - 16
    end if
    size = 18
    if item.kind = "result" then size = 21
    AddText(spot, item.text, size, false, "text", at, 0, room, item.h)
end sub

sub drawEra(d as object)
    item = d.item
    spot = d.node
    AddShape(spot, "round", Ink("panel"), 0, 0, item.w, item.h)
    AddShape(spot, "edge", Ink("card"), 0, 0, item.w, item.h)
    AddBlock(spot, "0x9399B266", 1, 27, item.w - 2, 1)
    for each mark in EraMarks(item.min, item.max, item.w - 2)
        AddBlock(spot, Ink("soft"), 1 + mark.x, 28 - mark.h, 1, mark.h)
        if mark.label <> ""
            ' Centred under its mark, except at the ends, where it stays inside.
            x = mark.x - 24
            align = "center"
            if mark.x < item.w * 0.06
                x = mark.x + 1
                align = "left"
            else if mark.x > item.w * 0.94
                x = mark.x - 50
                align = "right"
            end if
            AddText(spot, mark.label, 17, true, "text", x, 28, 50, 24, align)
        end if
    end for
    d.window = spot.CreateChild("Group")
    AddBlock(d.window, "0xFAB38733", 0, 2, 10, 51)
    AddShape(d.window, "edge2", Ink("accent"), 0, 1, 10, 53)
    for i = 0 to 1
        AddShape(d.window, "round", Ink("accent"), 0, 3, 17, 49)
        AddBlock(d.window, Ink("dark"), 0, 17, 2, 21)
    end for
    PlaceEra(d, EraStart(item.min, item.max))
end sub

sub PlaceEra(d as object, span as object)
    item = d.item
    d.span = span
    years = item.max - item.min + 1
    x = 1 + (item.w - 2) * (span.begin - item.min) / years
    w = (item.w - 2) * (span.last - span.begin + 1) / years
    d.window.translation = [x, 0]
    d.window.getChild(0).width = w
    d.window.getChild(1).width = w
    d.window.getChild(2).translation = [-15, 3]
    d.window.getChild(3).translation = [-8, 17]
    d.window.getChild(4).translation = [w - 2, 3]
    d.window.getChild(5).translation = [w + 6, 17]
end sub

' A standing slider: its dB above, its frequency below.
sub drawBand(d as object)
    item = d.item
    middle = Int(item.w / 2)
    d.label = AddText(d.node, "", 17, false, "text", 0, 0, item.w, 26, "center")
    AddBlock(d.node, "0x3B3B3BFF", middle - 4, 30, 9, 130)
    AddBlock(d.node, Ink("soft"), middle - 9, 94, 19, 1)
    d.bar = AddBlock(d.node, Ink("accent"), middle - 3, 94, 7, 1)
    d.knob = d.node.CreateChild("Poster")
    d.knob.width = 19
    d.knob.height = 19
    d.knob.uri = "pkg:/images/dot.png"
    d.knob.blendColor = Ink("accent")
    AddText(d.node, item.text, 17, false, "muted", 0, 164, item.w, 26, "center")
    PlaceBand(d)
end sub

sub PlaceBand(d as object)
    value = d.item.value
    middle = Int(d.item.w / 2)
    y = 95 - Int(value * 55 / 12)
    d.knob.translation = [middle - 9, y - 9]
    top = y
    if value < 0 then top = 95
    d.bar.translation = [middle - 3, top]
    d.bar.height = Abs(y - 95) + 1
    text = value.ToStr()
    if value > 0 then text = "+" + text
    d.label.text = text
end sub

sub drawSeek(d as object)
    item = d.item
    AddShape(d.node, "thin", "0x3B3B3BFF", 0, 5, item.w, 9)
    AddShape(d.node, "edgethin", "0x9D968EFF", 0, 5, item.w, 9)
    d.bar = AddBlock(d.node, Ink("accent"), 4, 6, 1, 7)
    d.knob = d.node.CreateChild("Poster")
    d.knob.width = 19
    d.knob.height = 19
    d.knob.uri = "pkg:/images/dot.png"
    d.knob.blendColor = Ink("accent")
    PlaceSeek(d, 0)
end sub

sub PlaceSeek(d as object, part as float)
    if part < 0 then part = 0
    if part > 1 then part = 1
    x = Int((d.item.w - 19) * part)
    d.bar.width = x + 6
    d.knob.translation = [x, 0]
end sub

' A selected button fills light with dark words; one that is on keeps its peach.
sub PaintItem(d as object, selected as boolean)
    if d.box = invalid or d.item.kind = "pill" or d.item.look = "on" then return
    fill = Ink("card")
    color = Ink("text")
    if d.fill <> invalid
        fill = d.fill
        color = d.color
    end if
    if selected
        fill = Ink("text")
        color = Ink("dark")
    end if
    d.box.blendColor = fill
    for each node in d.tint
        if node.subtype() = "Label" then node.color = color else node.blendColor = color
    end for
end sub
