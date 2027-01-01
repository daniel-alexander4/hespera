sub Main()
    screen = CreateObject("roSGScreen")
    port = CreateObject("roMessagePort")
    screen.setMessagePort(port)
    scene = screen.CreateScene("MainScene")
    screen.show()

    saved = CreateObject("roRegistrySection", "hespera")
    installed = ReadAsciiFile("pkg:/server.txt").Trim()
    server = ChooseServer(installed, saved.Read("installed"), saved.Read("server"))
    saved.Write("installed", installed)
    saved.Write("server", server)
    saved.Flush()

    scene.observeField("saveServer", port)
    scene.observeField("saveOption", port)
    scene.observeField("leave", port)
    options = {}
    for each name in ["autoSkip", "muteAds", "boost", "musicEq", "musicEqBands"]
        options[name] = saved.Read(name)
    end for
    scene.options = options
    scene.server = server

    while true
        msg = wait(0, port)
        if type(msg) = "roSGScreenEvent"
            if msg.isScreenClosed() then return
        else if type(msg) = "roSGNodeEvent"
            if msg.getField() = "saveServer"
                saved.Write("server", msg.getData())
                saved.Flush()
            else if msg.getField() = "saveOption"
                saved.Write(msg.getData().name, msg.getData().value)
                saved.Flush()
            else if msg.getField() = "leave"
                return
            end if
        end if
    end while
end sub
