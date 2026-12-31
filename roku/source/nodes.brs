' Turns logic.brs's plain rows and cards into the nodes the lists draw.
' The action travels in the node's id.
sub AppendCards(parent as object, cards as object, server as string)
    for each c in cards
        node = parent.CreateChild("ContentNode")
        node.id = c.action
        node.title = c.title
        node.description = c.subtitle
        if c.art <> "" then node.hdPosterUrl = server + c.art
    end for
end sub

function RowsContent(rows as object, server as string) as object
    content = CreateObject("roSGNode", "ContentNode")
    for each r in rows
        line = content.CreateChild("ContentNode")
        line.title = r.title
        AppendCards(line, r.cards, server)
    end for
    return content
end function
