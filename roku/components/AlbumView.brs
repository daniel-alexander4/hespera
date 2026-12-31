sub init()
    m.list = m.top.findNode("list")
    m.list.observeField("itemSelected", "onSelected")
end sub

sub onData()
    album = m.top.data.album
    if album.art <> "" then m.top.findNode("art").uri = m.top.data.server + album.art
    m.top.findNode("title").text = album.title
    m.top.findNode("artist").text = album.artist
    if album.year > 0 then m.top.findNode("year").text = album.year.ToStr()
    content = CreateObject("roSGNode", "ContentNode")
    for each line in AlbumLines(album)
        item = content.CreateChild("ContentNode")
        item.id = line.action
        item.title = line.title
    end for
    m.list.content = content
end sub

sub onSelected()
    item = m.list.content.getChild(m.list.itemSelected)
    if item <> invalid then m.top.action = item.id
end sub

sub takeFocus(_unused = invalid as dynamic)
    m.list.setFocus(true)
end sub
