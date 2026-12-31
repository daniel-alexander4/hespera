sub init()
    m.top.functionName = "Fetch"
end sub

sub Fetch()
    req = m.top.request
    answer = { request: req, code: 0, reason: "", hespera: "", data: invalid }
    port = CreateObject("roMessagePort")
    http = CreateObject("roUrlTransfer")
    http.SetMessagePort(port)
    http.SetUrl(req.url)
    http.AddHeader("Accept", "application/json")
    if LCase(Left(req.url, 8)) = "https://"
        http.SetCertificatesFile("common:/certs/ca-bundle.crt")
    end if
    if req.body <> invalid
        http.AddHeader("Content-Type", "application/json")
        sent = http.AsyncPostFromString(req.body)
    else
        sent = http.AsyncGetToString()
    end if
    if sent
        msg = wait(20000, port)
        if type(msg) = "roUrlEvent"
            answer.code = msg.GetResponseCode()
            answer.reason = msg.GetFailureReason()
            headers = msg.GetResponseHeaders()
            for each name in headers
                if LCase(name) = "x-hespera" then answer.hespera = headers[name]
            end for
            if answer.code = 200 and Left(msg.GetString(), 1) = "{"
                ' "i": the keys are read with dots, which only match a
                ' case-insensitive array.
                answer.data = ParseJson(msg.GetString(), "i")
            end if
        else
            http.AsyncCancel()
            answer.reason = "no answer within 20 seconds"
        end if
    end if
    if answer.code <> 200 then print "hespera: "; req.url; " -> "; answer.code; " "; answer.reason
    m.top.response = answer
end sub
