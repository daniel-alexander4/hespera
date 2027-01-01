' One request to the server. Only a Task may call this: Roku forbids the network
' on the drawing thread.
function FetchFrom(req as object) as object
    answer = { request: req, code: 0, reason: "", hespera: "", data: invalid, cues: invalid, lines: invalid }
    patience = 20
    if req.captions = true then patience = 150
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
    else if req.form <> invalid
        http.AddHeader("Content-Type", "application/x-www-form-urlencoded")
        sent = http.AsyncPostFromString(req.form)
    else
        sent = http.AsyncGetToString()
    end if
    if sent
        msg = wait(patience * 1000, port)
        if type(msg) = "roUrlEvent"
            answer.code = msg.GetResponseCode()
            answer.reason = msg.GetFailureReason()
            headers = msg.GetResponseHeaders()
            for each name in headers
                if LCase(name) = "x-hespera" then answer.hespera = headers[name]
            end for
            if answer.code = 200 and req.captions = true
                answer.cues = ParseVtt(msg.GetString())
            else if answer.code = 200 and Left(msg.GetString(), 1) = "{"
                ' "i": the keys are read with dots, which only match a
                ' case-insensitive array.
                answer.data = ParseJson(msg.GetString(), "i")
                ' Here, off the drawing thread: a song has a hundred lines.
                if req.lyrics = true and answer.data <> invalid and answer.data.data <> invalid
                    answer.lines = ParseLyrics(answer.data.data.synced_lyrics)
                end if
            end if
        else
            http.AsyncCancel()
            answer.reason = "no answer within " + patience.ToStr() + " seconds"
        end if
    end if
    if answer.code <> 200 and answer.code <> 204 then print "hespera: "; req.url; " -> "; answer.code; " "; answer.reason
    return answer
end function
