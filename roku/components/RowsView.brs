sub init()
    m.list = m.top.findNode("list")
    m.list.observeField("rowItemSelected", "onSelected")
end sub

sub onTitle()
    m.top.findNode("title").text = m.top.title
end sub

sub onData()
    m.list.content = RowsContent(m.top.data.rows, m.top.data.server)
end sub

sub onSelected()
    at = m.list.rowItemSelected
    row = m.list.content.getChild(at[0])
    if row = invalid then return
    item = row.getChild(at[1])
    if item <> invalid then m.top.action = item.id
end sub

sub takeFocus(_unused = invalid as dynamic)
    m.list.setFocus(true)
end sub
