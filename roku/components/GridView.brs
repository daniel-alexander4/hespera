sub init()
    m.grid = m.top.findNode("grid")
    m.grid.content = CreateObject("roSGNode", "ContentNode")
    m.grid.observeField("itemSelected", "onSelected")
    m.grid.observeField("itemFocused", "onFocused")
    m.page = 0
    m.pages = 1
    m.asked = 1
end sub

sub onTitle()
    m.top.findNode("title").text = m.top.title
end sub

sub onData()
    data = m.top.data
    if data.page <= m.page then return
    m.page = data.page
    m.pages = data.totalPages
    AppendCards(m.grid.content, data.cards, data.server)
end sub

sub onFocused()
    if m.asked > m.page or m.page >= m.pages then return
    if m.grid.itemFocused < m.grid.content.getChildCount() - 24 then return
    m.asked = m.page + 1
    m.top.wantPage = m.asked
end sub

sub onPageFailed()
    m.asked = m.page
end sub

sub onSelected()
    item = m.grid.content.getChild(m.grid.itemSelected)
    if item <> invalid then m.top.action = item.id
end sub

sub takeFocus(_unused = invalid as dynamic)
    m.grid.setFocus(true)
end sub
