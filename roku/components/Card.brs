sub init()
    m.big = m.top.findNode("big")
    m.art = m.top.findNode("art")
    m.title = m.top.findNode("title")
    m.subtitle = m.top.findNode("subtitle")
end sub

sub onContent()
    item = m.top.itemContent
    if item = invalid then return
    art = item.hdPosterUrl
    m.art.uri = art
    m.big.text = item.title
    m.subtitle.text = item.description
    ' The title shows under a picture, or inside a bare tile, not both.
    if art <> "" then m.title.text = item.title else m.title.text = ""
end sub
