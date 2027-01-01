sub init()
    m.top.functionName = "Listen"
end sub

sub Listen()
    port = CreateObject("roMessagePort")
    m.top.observeField("post", port)
    m.top.ready = true
    while true
        msg = wait(0, port)
        if type(msg) = "roSGNodeEvent" then FetchFrom(msg.getData())
    end while
end sub
