sub init()
    m.roll = m.top.findNode("roll")
    m.hold = m.top.findNode("hold")
    m.hold.observeField("fire", "onHold")
    m.tick = m.top.findNode("tick")
    m.tick.observeField("fire", "tellTime")
    m.top.observeField("visible", "onSeen")
    m.lines = []
    ' What is on the screen, by line number: { node, inner, offset, spots }.
    m.drawn = {}
    m.named = {}
    m.ring = CreateObject("roSGNode", "Group")
    AddShape(m.ring, "ring", Ink("ring"), 0, 0, 10, 10)
    m.scroll = 0
    m.line = -1
    m.item = 0
    m.span = invalid
    m.engaged = false
    m.asked = 0
    m.held = ""
    info = CreateObject("roDeviceInfo")
    m.wide = info.GetClockFormat() = "24h"
end sub

sub onData()
    page = m.top.data.page
    m.page = page
    m.lines = page.lines
    m.server = m.top.data.server
    m.top.library = page.library
    m.top.over = page.over = true
    if m.top.over then AddBlock(m.top.findNode("back"), "0x0000008C", 0, 0, 1280, 720)
    if page.panel <> invalid
        back = m.top.findNode("back")
        p = page.panel
        color = "card"
        if p.x = 0 then color = "drawer"
        ' A panel with a height stands still; one without holds the page.
        if p.h > 0
            if p.round = true
                AddShape(back, "round", Ink(color), p.x, p.y, p.w, p.h)
                AddShape(back, "edge", Ink("border"), p.x, p.y, p.w, p.h)
            else
                AddBlock(back, Ink(color), p.x, p.y, p.w, p.h)
                AddBlock(back, Ink("border"), p.x + p.w, p.y, 1, p.h)
            end if
        else
            AddShape(m.roll, "round", Ink(color), p.x, p.y, p.w, page.y - p.y + 14)
            AddShape(m.roll, "edge", Ink("border"), p.x, p.y, p.w, page.y - p.y + 14)
        end if
    end if
    m.first = -1
    line = -1
    item = 0
    for i = 0 to m.lines.Count() - 1
        for n = 0 to m.lines[i].items.Count() - 1
            it = m.lines[i].items[n]
            if it.action <> invalid
                if m.first < 0 then m.first = i
                if line < 0
                    line = i
                    item = n
                end if
                if it.start = true
                    line = i
                    item = n
                end if
            end if
        end for
    end for
    if line < 0
        drawNear()
        return
    end if
    choose(line, item, false)
    onSeen()
end sub

' Only a clock that is in sight runs.
sub onSeen()
    m.tick.control = "stop"
    if not m.top.visible or m.clock = invalid then return
    tellTime()
    m.tick.control = "start"
end sub

sub onParked()
    if m.top.parked
        for each key in m.drawn.Keys()
            forget(key.ToInt())
        end for
        m.clock = invalid
        m.seek = invalid
        m.named = {}
    else
        drawNear()
        if m.line >= 0 then choose(m.line, m.item, false)
        onSeen()
    end if
end sub

sub onMore()
    last = m.lines.Count() - 1
    before = m.lines[last].items.Count()
    AddGrid(m.page, m.top.more.cards)
    m.lines = m.page.lines
    ' The line that wasn't full is drawn again with its new cards.
    if before < 7 then forget(last)
    drawNear()
    if m.line = last then choose(m.line, m.item, false)
end sub

sub onExtent()
    m.asked = m.top.extent.page
end sub

' --- Drawing ---

function numberText(i as integer) as string
    return i.ToStr()
end function

sub drawNear()
    if m.top.parked then return
    for i = 0 to m.lines.Count() - 1
        line = m.lines[i]
        tall = line.h
        if line.tall <> invalid then tall = line.tall
        near = line.y + tall > m.scroll - 300 and line.y - 220 < m.scroll + 1020
        has = m.drawn[numberText(i)] <> invalid
        if near and not has
            drawLine(i)
        else if has and not near and i <> m.line
            forget(i)
        end if
    end for
    tintCorners()
end sub

sub forget(i as integer)
    d = m.drawn[numberText(i)]
    if d = invalid then return
    if i = m.line and m.ring.getParent() <> invalid then m.ring.getParent().removeChild(m.ring)
    m.roll.removeChild(d.node)
    m.drawn.Delete(numberText(i))
end sub

sub drawLine(i as integer)
    line = m.lines[i]
    d = { node: m.roll.CreateChild("Group"), offset: 0, spots: [], nextX: 31 }
    d.node.translation = [0, line.y]
    d.inner = d.node
    if line.scrolls = true
        ' Wide enough for the ring around the cards at either end.
        d.node.clippingRect = [23, -9, 1234, line.h + 18]
        d.inner = d.node.CreateChild("Group")
    end if
    m.drawn[numberText(i)] = d
    fillLine(i)
end sub

' A row that scrolls sideways gets its cards as they come near.
sub fillLine(i as integer)
    line = m.lines[i]
    d = m.drawn[numberText(i)]
    while d.spots.Count() < line.items.Count() and (line.scrolls <> true or d.nextX < d.offset + 1500)
        item = line.items[d.spots.Count()]
        x = d.nextX
        if item.x <> invalid then x = item.x
        spot = DrawItem(d.inner, item, x, m.server)
        d.spots.Push(spot)
        d.nextX = spot.x + spot.w + line.gap
        if item.name <> invalid then m.named[item.name] = spot
        if item.kind = "clock" then m.clock = spot
        if item.kind = "seek" then m.seek = spot
        if item.kind = "era"
            m.era = spot
            if m.span <> invalid then PlaceEra(spot, m.span)
            m.span = spot.span
        end if
    end while
end sub

' The background doesn't scroll, so what hides a picture's corners is tinted
' for where the picture has come to rest.
sub tintCorners()
    for each key in m.drawn
        y = m.lines[key.ToInt()].y - m.scroll
        for each spot in m.drawn[key].spots
            if spot.corners <> invalid then spot.corners.blendColor = GradientAt(y + spot.y + 2)
        end for
    end for
end sub

' --- Moving ---

sub choose(line as integer, item as integer, glide as boolean)
    if m.line >= 0 then paint(false)
    m.line = line
    m.item = item
    was = m.scroll
    m.scroll = ScrollFor(m.lines[line], m.scroll, line = m.first, m.page.y)
    if m.scroll <> was
        glideTo("glide", "path", m.roll, [0, -m.scroll], glide)
        drawNear()
    else if m.drawn[numberText(line)] = invalid
        drawNear()
    end if
    slideTo(glide)
    paint(true)
    name = ""
    if m.lines[line].name <> invalid then name = m.lines[line].name
    if m.top.at <> name then m.top.at = name
    if m.top.extent <> invalid and m.asked = m.top.extent.page and m.asked < m.top.extent.pages and line > m.lines.Count() - 5
        m.asked = m.asked + 1
        m.top.wantPage = m.asked
    end if
end sub

' Brings the selected card of a sideways row into view.
sub slideTo(glide as boolean)
    line = m.lines[m.line]
    if line.scrolls <> true then return
    d = m.drawn[numberText(m.line)]
    if d = invalid then return
    x = 31
    for i = 0 to m.item - 1
        x = x + line.items[i].w + line.gap
    end for
    right_ = x + line.items[m.item].w
    offset = d.offset
    if right_ - offset > 1249 then offset = right_ - 1249
    if x - offset < 31 then offset = x - 31
    if offset <> d.offset
        d.offset = offset
        fillLine(m.line)
        tintCorners()
        m.top.findNode("slide").control = "finish"
        d.inner.id = "row" + numberText(m.line)
        m.top.findNode("track").fieldToInterp = d.inner.id + ".translation"
        glideTo("slide", "track", d.inner, [-offset, 0], glide)
    end if
end sub

sub glideTo(animation as string, path as string, node as object, place as object, glide as boolean)
    motion = m.top.findNode(animation)
    motion.control = "stop"
    if not glide
        node.translation = place
        return
    end if
    m.top.findNode(path).keyValue = [node.translation, place]
    motion.control = "start"
end sub

sub paint(selected as boolean)
    d = m.drawn[numberText(m.line)]
    if d = invalid then return
    spot = d.spots[m.item]
    if spot = invalid then return
    PaintItem(spot, selected)
    if not selected then return
    d.inner.appendChild(m.ring)
    m.ring.translation = [spot.x - 7, spot.y - 7]
    ring = m.ring.getChild(0)
    ring.width = spot.w + 14
    ring.height = spot.h + 14
    ring.blendColor = Ink("ring")
    if m.engaged then ring.blendColor = Ink("accent")
end sub

' The next item that can be selected on a line, or -1.
function itemFrom(line as integer, item as integer, by as integer) as integer
    items = m.lines[line].items
    while item >= 0 and item < items.Count()
        if items[item].action <> invalid then return item
        item = item + by
    end while
    return -1
end function

sub move(key as string, held as boolean)
    if key = "left" or key = "right"
        by = 1
        if key = "left" then by = -1
        item = itemFrom(m.line, m.item + by, by)
        if item >= 0
            choose(m.line, item, true)
        else if not held
            m.top.lineEnd = key
        end if
        return
    end if
    by = 1
    if key = "up" then by = -1
    line = m.line + by
    while line >= 0 and line < m.lines.Count()
        item = itemFrom(line, 0, 1)
        if item >= 0
            ' Down a grid keeps its column; anywhere else starts at the left.
            if m.lines[line].grid = true and m.lines[m.line].grid = true
                item = m.item
                if item >= m.lines[line].items.Count() then item = m.lines[line].items.Count() - 1
            end if
            choose(line, item, true)
            return
        end if
        line = line + by
    end while
end sub

' The years, the seek bar and the equalizer's sliders take the arrows only after
' OK, so they can be walked past.
sub adjust(key as string)
    picked = m.lines[m.line].items[m.item]
    kind = picked.kind
    if kind = "band"
        value = picked.value
        if key = "up" then value = value + 1
        if key = "down" then value = value - 1
        if Abs(value) > 12 or value = picked.value then return
        picked.value = value
        PlaceBand(m.drawn[numberText(m.line)].spots[m.item])
        m.top.action = "band:" + picked.band.ToStr() + ":" + value.ToStr()
        return
    end if
    if kind = "seek"
        if key = "left" then m.top.action = "seek:-10"
        if key = "right" then m.top.action = "seek:10"
        return
    end if
    item = m.era.item
    if key = "left" then m.span = EraSlide(m.span, -1, item.min, item.max)
    if key = "right" then m.span = EraSlide(m.span, 1, item.min, item.max)
    if key = "up" then m.span = EraResize(m.span, 1, item.min, item.max)
    if key = "down" then m.span = EraResize(m.span, -1, item.min, item.max)
    PlaceEra(m.era, m.span)
    if m.named.years <> invalid then m.named.years.label.text = EraText(m.span)
end sub

sub act(key as string, held as boolean)
    if m.engaged then adjust(key) else move(key, held)
end sub

' Roku sends a held key once, so repeating it is done here.
sub onHold()
    if m.held = "" or not m.top.hasFocus()
        m.held = ""
        return
    end if
    act(m.held, true)
    m.hold.duration = 0.1
    m.hold.control = "start"
end sub

sub engage(on as boolean)
    m.engaged = on
    paint(true)
end sub

function onKeyEvent(key as string, press as boolean) as boolean
    arrow = key = "left" or key = "right" or key = "up" or key = "down"
    if not press
        if arrow
            m.held = ""
            m.hold.control = "stop"
        end if
        return false
    end if
    slept = m.top.asleep
    m.steps = StartSteps("key " + key)
    m.top.touched = true
    Took(m.steps, "waking")
    if arrow
        if slept or m.line < 0 then return true
        act(key, false)
        Took(m.steps, "moving")
        EndSteps(m.steps)
        ' The page may have gone, or handed the keys on.
        m.held = key
        m.hold.duration = 0.45
        m.hold.control = "start"
        return true
    else if key = "OK"
        if m.line < 0 then return true
        action = m.lines[m.line].items[m.item].action
        if slept and m.top.sleepAction <> "" then action = m.top.sleepAction
        if action = "engage"
            engage(not m.engaged)
        else if Left(action, 4) = "era:"
            m.top.action = action + ":" + m.span.begin.ToStr() + ":" + m.span.last.ToStr()
        else
            m.top.action = action
        end if
        Took(m.steps, action)
        EndSteps(m.steps)
        return true
    else if key = "back" and m.engaged
        engage(false)
        return true
    end if
    return false
end function

' --- From outside ---

sub takeFocus(_unused = invalid as dynamic)
    m.top.setFocus(true)
end sub

sub renew(page as object)
    item = m.item
    if m.line >= 0 and m.line < page.lines.Count() then item = SameButton(m.lines[m.line].items, m.item, page.lines[m.line].items)
    m.page = page
    m.lines = page.lines
    for each key in m.drawn.Keys()
        forget(key.ToInt())
    end for
    m.clock = invalid
    m.seek = invalid
    m.named = {}
    if m.line < 0
        drawNear()
        return
    end if
    ' What was selected may be gone: the nearest thing before it, else the first.
    line = m.line
    if line >= m.lines.Count() then line = m.lines.Count() - 1
    while line > 0 and itemFrom(line, 0, 1) < 0
        line = line - 1
    end while
    while line < m.lines.Count() - 1 and itemFrom(line, 0, 1) < 0
        line = line + 1
    end while
    if item >= m.lines[line].items.Count() then item = m.lines[line].items.Count() - 1
    if itemFrom(line, item, -1) >= 0 then item = itemFrom(line, item, -1) else item = itemFrom(line, 0, 1)
    if item < 0 then return
    drawNear()
    m.line = line
    m.item = item
    choose(line, item, false)
    onSeen()
end sub

sub remark(what as object)
    for i = 0 to what.rows.Count() - 1
        line = what.first + i
        m.lines[line].items = [what.rows[i]]
        if m.drawn[numberText(line)] <> invalid
            forget(line)
            drawLine(line)
            if line = m.line then paint(true)
        end if
    end for
end sub

sub change(what as object)
    spot = m.named[what.name]
    if spot = invalid then return
    if what.text <> invalid then spot.label.text = what.text
    if what.icon <> invalid then spot.icon.uri = "pkg:/images/b_" + what.icon + ".png"
end sub

sub seekTo(part as float)
    if m.seek <> invalid then PlaceSeek(m.seek, part)
end sub

sub tellTime()
    if m.clock = invalid then return
    now = CreateObject("roDateTime")
    now.ToLocalTime()
    m.clock.label.text = ClockText(now.GetHours(), now.GetMinutes(), m.wide)
end sub
