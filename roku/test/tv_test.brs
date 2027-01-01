' The TV pages and the video player's rules. Run with logic_test.brs, whose
' helpers it uses.
sub television()
    tvHome()
    showPageTest()
    seasonTest()
    controlsTest()
    sessionTest()
    placeTest()
    scanTest()
    segmentTest()
    captionTest()
end sub

sub tvHome()
    page = HomePage(sample("frontshows"), "1")
    all = actions(page)
    eq("home opens the season, at its episode", has(all, "season:1:849:2"), true)
    eq("home opens a new show", has(all, "show:849"), true)
    eq("nothing about TV is unfinished", has(all, "soon:tv"), false)

    tv = sample("tv")
    eq("tv order", actions(TvPage(tv, "recent")), ["tvlibrary:0", "tvlibrary:61", "tvlibrary:60", "tvtab:recent", "tvtab:shows", "season:1:849", "show:849"])
    page = TvPage(tv, "shows", sample("shows"))
    eq("shows", [actions(page).Peek(), page.lines.Peek().items[0].subtitle], ["show:849", "1969 " + Chr(183) + " 3 episodes"])
    eq("the tab showing", [page.lines[3].items[0].look, page.lines[3].items[1].look], ["tab", "on"])
    tv.libraries = []
    tv.unmatched = 1
    page = TvPage(tv, "shows", { cards: [] })
    eq("one library has no tabs", actions(page), ["tvtab:recent", "tvtab:shows", "stub:Matching shows"])
    eq("shows to match", page.lines[3].items[0].text, "1 show needs matching")
    tv.watching = []
    tv.added = []
    eq("an empty library says so", TvPage(tv, "recent").lines.Peek().items[0].text, "No TV shows here yet.")
end sub

sub showPageTest()
    page = ShowPage(sample("show"))
    eq("show order", actions(page), ["status:849", "stub:Scanning a show", "stub:Detecting intros", "stub:Fix match", "stub:Deleting a show", "season:1:849", "season:2:849", "watch:9", "stub:Actor pages", "stub:Actor pages", "show:849", "elsewhere:Elsewhere"])
    for each line in page.lines
        for each item in line.items
            if item.action = "season:1:849" then first = item
            if item.action = "season:2:849" then second = item
            if item.action = "watch:9" then extra = item
        end for
    end for
    eq("a season's card", [first.badge, first.subtitle, first.under[0], first.dim], ["3", "1/3 watched", "3 of 4 episodes", invalid])
    eq("a season that isn't here", [second.badge, second.dim], [invalid, 0.6])
    eq("an extra", extra.context, "Trailer " + Chr(183) + " 30 min")
    bare = sample("show")
    bare.backdrop = ""
    bare.library = false
    bare.pills = []
    bare.extras = []
    eq("a show with no files has no tools", actions(ShowPage(bare))[0], "season:1:849")
end sub

sub seasonTest()
    page = SeasonPage(sample("season"))
    eq("season order", actions(page), [
        "mark:1:0:1:849"
        "watch:1", "watch:1", "mark:0:1:1:849", "stub:Deleting an episode"
        "watch:2", "watch:2", "mark:1:2:1:849", "stub:Deleting an episode"
        "watch:3", "watch:3", "mark:1:3:1:849", "stub:Deleting an episode"
    ])
    eq("how far", page.lines[3].items[0].text, "1 of 3 watched")
    starts = []
    for each line in SeasonPage(sample("season"), 2).lines
        for each item in line.items
            if item.start = true then starts.Push(item.action)
        end for
    end for
    eq("the ring starts on the episode asked for", starts, ["watch:2"])
    watched = page.lines[4].items
    half = page.lines[6].items
    gone = page.lines[10].items
    eq("watched is faded and checked", [watched[2].checked, watched[2].dim], [true, 0.6])
    eq("half watched has a bar", [kinds(half, "bar"), kinds(half, "corner"), kinds(watched, "corner")], [1, 1, 0])
    eq("one that isn't here can't play", [gone[2].action, gone[2].dim, kinds(gone, "button")], [invalid, 0.5, 0])
    season = sample("season")
    season.episodes[1].watched = true
    season.episodes[1].progress = 0
    after = SeasonPage(season).lines[6].items
    for i = 0 to half.Count() - 1
        if half[i].action = "mark:1:2:1:849" then eq("the ring stays on the same button", after[SameButton(half, i, after)].action, "mark:0:2:1:849")
        if half[i].action = "watch:2" then eq("and on the same episode", after[SameButton(half, i, after)].action, "watch:2")
    end for
    eq("a button that went", SameButton([{ action: "a" }, { action: "b" }], 1, [{ action: "a" }, { kind: "text" }]), 0)
    season = sample("season")
    season.watched = 3
    eq("all watched", [SeasonPage(season).lines[3].items[0].text, actions(SeasonPage(season))[0]], ["All 3 watched", "mark:0:0:1:849"])
    lefts = []
    for each n in [4, 6]
        for each item in SeasonPage(sample("season")).lines[n].items
            if item.icon = "play" then lefts.Push(item.x)
        end for
    end for
    ' "Mark unwatched" is longer, and Delete would run off the page.
    eq("a watched row's buttons start sooner", lefts[0] < lefts[1] - 20, true)
    season.episodes[3].airs = "Airs Friday"
    eq("says when it airs", SeasonPage(season).lines[10].items.Peek().text, "Airs Friday")
end sub

function kinds(items as object, kind as string) as integer
    n = 0
    for each item in items
        if item.kind = kind then n = n + 1
    end for
    return n
end function

function playerState() as object
    return { title: "Show", cast: sample("tvplayer").cast, next: true, skip: "Skip intro", toggle: "pause", subtitle: "English for everyone", audio: "en", segments: true, ads: true, autoSkip: true, muteAds: false, muted: true, boost: true }
end function

sub controlsTest()
    s = playerState()
    page = VideoControls(s)
    eq("player order", actions(page), ["video:skip", "engage", "video:prev", "video:rewind", "video:toggle", "video:forward", "video:next", "stub:Playback speed", "video:subs", "video:audio", "video:autoskip", "video:muteads", "video:mute", "video:boost", "video:reload", "fullscreen", "stub:Actor pages", "stub:Actor pages"])
    looks = []
    for each item in page.lines[4].items
        if item.action = "video:autoskip" or item.action = "video:muteads" then looks.Push(item.look)
        if item.action = "video:mute" then looks.Push(item.icon)
        if item.action = "video:boost" then looks.Push(item.look)
        if item.action = "video:subs" then looks.Push(item.text)
    end for
    eq("what is on is lit", looks, ["Subtitles: English for e" + Chr(8230), "on", "player", "volume-x", "on"])
    cast = page.lines.Peek()
    eq("the cast waits below the screen", [cast.name, cast.y >= 700], ["cast", true])
    eq("and comes up when reached", ScrollFor(cast, 0, false, page.y) > 120, true)
    eq("the buttons come back down", ScrollFor(page.lines[4], 200, false, page.y), 0)
    under = 0
    for i = 0 to 4
        if page.lines[i].h > 0 then under = page.lines[i].y + page.lines[i].h
    end for
    eq("the buttons fit", under < 690, true)
    s.boost = false
    for each item in VideoControls(s).lines[4].items
        if item.action = "video:boost" then eq("boost that isn't on", item.look, "player")
    end for
    s.next = false
    s.skip = ""
    s.segments = false
    s.ads = false
    s.cast = []
    eq("the last episode, nothing to skip", actions(VideoControls(s)), ["engage", "video:prev", "video:rewind", "video:toggle", "video:forward", "stub:Playback speed", "video:subs", "video:audio", "video:mute", "video:boost", "video:reload", "fullscreen"])

    tracks = [{ ordinal: 1, language: "en", text: true }, { ordinal: 2, language: "en", title: "Signs", text: false }, { ordinal: 3, text: true }]
    page = TracksPage("sub", tracks, 3)
    eq("picture subtitles aren't offered", actions(page), ["video:close", "sub:0", "sub:1", "sub:3", "stub:Searching for subtitles"])
    eq("the one showing", [page.lines[3].items[0].icon, page.lines[3].items[0].start, page.lines[3].items[0].text], ["check", true, "Subtitle 3"])
    eq("subtitles off", TracksPage("sub", tracks, 0).lines[1].items[0].icon, "check")
    eq("no subtitles", actions(TracksPage("sub", invalid, 0)), ["video:close", "sub:0", "stub:Searching for subtitles"])
    eq("sound", actions(TracksPage("audio", tracks, 1)), ["video:close", "audio:1", "audio:2", "audio:3"])
    eq("a track's name", TrackName(tracks[1], "Audio"), "en " + Chr(183) + " Signs")

    eq("up next", actions(UpNextPage("")), ["video:next", "back"])
    eq("next airs later", [actions(UpNextPage("airs Friday"))[0], UpNextPage("airs Friday").lines[0].items[0].text], ["back", "Next episode airs Friday"])
    eq("can't play", actions(CantPlayPage("a", "b")), ["video:retry", "back"])
end sub

sub sessionTest()
    eq("what this TV plays", CanList({ hevc: false, ac3: true, eac3: true, dts: false }), "ac3,eac3")
    eq("nothing more", CanList({}), "")
    eq("first ask", SessionPath(9, "ac3,dts", 0, 0, "", false), "/tv/playback-session?client=roku&file=9&can=ac3%2Cdts")
    eq("ask for boost", SessionPath(9, "", 0, 0, "", true), "/tv/playback-session?client=roku&file=9&can=&boost=1")
    eq("ask with picks", SessionPath(9, "", 2, -1, "transcode", false), "/tv/playback-session?client=roku&file=9&can=&aud=2&sub=-1&mode=transcode")
    s = sample("session")
    eq("a file as it is", [VideoFormat(s), DrawnIn(s), TrackToSet(s)], ["mkv", false, 0])
    s.container = "m4v"
    eq("mp4's other names", VideoFormat(s), "mp4")
    s.protocol = "hls"
    eq("converted", VideoFormat(s), "hls")
    s.subtitle_tracks[0].text = false
    eq("picture subtitles are asked away", DrawnIn(s), true)
    s.applied_subtitle = 0
    eq("no subtitles", DrawnIn(s), false)
    s.protocol = "file"
    s.audio_tracks = [{ ordinal: 1, default: false }, { ordinal: 2, default: true }, { ordinal: 3, default: false }]
    eq("the file's own sound", TrackToSet(s), 2)
    s.applied_audio = 3
    eq("the sound picked", TrackToSet(s), 3)
    s.protocol = "hls"
    eq("a converted file has one sound", TrackToSet(s), 0)
    eq("one retry", [RetryMode(false), RetryMode(true)], ["transcode", ""])
end sub

sub placeTest()
    eq("not there yet", PlaceKnown(900, 0), false)
    eq("there, a keyframe early", PlaceKnown(900, 888), true)
    eq("opened at the wrong end", PlaceKnown(900, 12), false)
    eq("from the start", [PlaceKnown(0, 0), PlaceKnown(0, 0.3)], [false, true])
    eq("not known, not saved", WorthSaving(false, 900, 950, -1), false)
    eq("just opened", WorthSaving(true, 900, 900.5, -1), false)
    eq("played on", WorthSaving(true, 900, 902, -1), true)
    eq("went back", WorthSaving(true, 900, 100, -1), true)
    eq("back at the opening after a save", WorthSaving(true, 900, 900, 950), true)
    eq("paused at the same place", WorthSaving(true, 900, 950, 950), false)
    eq("watched", [Watched(89, 100), Watched(90, 100), Watched(5, 0)], [false, true, false])
    eq("long times", [LongTime(245), LongTime(3723), LongTime(3600)], ["4:05", "1:02:03", "1:00:00"])
end sub

sub scanTest()
    eq("full speed in the middle", ScanTier(3, 1000, 1, 3000), 3)
    eq("slower near the end", [ScanTier(3, 2750, 1, 3000), ScanTier(3, 2900, 1, 3000), ScanTier(3, 2950, 1, 3000)], [2, 1, 0])
    eq("slower near the start, going back", ScanTier(3, 100, -1, 3000), 1)
    eq("but not going forward", ScanTier(3, 100, 1, 3000), 3)
    eq("a slow pick stays slow", ScanTier(0, 2750, 1, 3000), 0)
    eq("a step", ScanMove(1000, 1, 1, 0.5, 3000), 1004)
    eq("a step back", ScanMove(1000, -1, 1, 0.5, 3000), 996)
    eq("stops on a mark", ScanMove(2690, 1, 3, 0.2, 3000), 2700)
    eq("goes on from it", ScanMove(2700, 1, 3, 0.5, 3000), 2716)
    eq("not past the end", ScanMove(2998.9, 1, 0, 1, 3000), 2999)
    eq("not past the start", ScanMove(0.5, -1, 0, 1, 3000), 0)
end sub

sub segmentTest()
    parts = ParseJson("[{""start"":10,""end"":40,""kind"":""intro""},{""start"":500,""end"":560,""kind"":""commercial""}]")
    eq("in the intro", [SegmentAt(parts, 9, 0), SegmentAt(parts, 10, 0), SegmentAt(parts, 39.6, 0), SegmentAt(parts, 41, 0)], [-1, 0, -1, -1])
    eq("a short landing isn't offered again", SegmentAt(parts, 38, 40), -1)
    eq("going back to it is", SegmentAt(parts, 12, 40), 0)
    eq("a later ad still is", SegmentAt(parts, 510, 40), 1)
    eq("none", SegmentAt(invalid, 10, 0), -1)
    eq("names", [SkipName(parts[0]), SkipName(parts[1])], ["Skip intro", "Skip commercial"])
    eq("ads", [HasAds(parts), HasAds([parts[0]]), HasAds(invalid)], [true, false, false])
end sub

sub captionTest()
    lf = Chr(10)
    vtt = "WEBVTT" + Chr(13) + lf + lf + "1" + lf + "00:01.500 --> 00:03.000 align:start" + lf + "<i>Hello</i>" + lf + "{\an8}you &amp; me" + lf + lf + "NOTE nothing" + lf + lf + "01:00:02.000 --> 01:00:04.000" + lf + "Later" + lf + lf + "01:00:03.000 --> 01:00:05.000" + lf + "Both"
    cues = ParseVtt(vtt)
    eq("cues", cues.Count(), 3)
    eq("plain words", [cues[0].text, cues[0].from, cues[0].to], ["Hello" + lf + "you & me", 1.5, 3])
    eq("hours", cues[1].from, 3602)
    eq("nothing yet", CueText(cues, 1), "")
    eq("on time", CueText(cues, 1.5), "Hello" + lf + "you & me")
    eq("gone", CueText(cues, 3), "")
    eq("two at once", CueText(cues, 3603.5), "Later" + lf + "Both")
    eq("no file", CueText([], 10), "")
    eq("usual look", CaptionLook({ size: "normal", background: "translucent", position: "normal" }), { size: 33, back: "0x00000099", raise: 0 })
    eq("another look", CaptionLook({ size: "small", background: "none", position: "high" }), { size: 28, back: "0x00000000", raise: 104 })
end sub
