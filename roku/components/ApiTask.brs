sub init()
    m.top.functionName = "Fetch"
end sub

sub Fetch()
    m.top.response = FetchFrom(m.top.request)
end sub
