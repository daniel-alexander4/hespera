package web

import "testing"

// TestSubtitleConvertArgsPinsTheDemuxer: a downloaded subtitle is third-party
// bytes, so ffmpeg must never auto-detect its format (a playlist demuxer would
// open further files and URLs). The input format is pinned from the declared
// name, else the link, else SRT; any other extension is refused.
func TestSubtitleConvertArgsPinsTheDemuxer(t *testing.T) {
	const link = "https://www.opensubtitles.com/download/abc/sub"
	cases := []struct {
		fileName, link, want string // want "" = refused
	}{
		{"Show.S01E01.srt", link, "srt"},
		{"Show.S01E01.SRT", link, "srt"},
		{"Show.vtt", link, "webvtt"},
		{"Show.ass", link, "ass"},
		{"Show.ssa", link, "ass"},
		{"", link + ".srt", "srt"},
		{"", link + ".vtt", "webvtt"},
		{"", link, "srt"},
		{"evil.m3u8", link, ""},
		{"evil.txt", link, ""},
		{"evil.sub", link, ""},
		{"", link + ".m3u8", ""},
	}
	for _, tc := range cases {
		args, err := subtitleConvertArgs("/tmp/raw", tc.fileName, tc.link)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%q / %q: accepted (%v), want refused", tc.fileName, tc.link, args)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q / %q: %v", tc.fileName, tc.link, err)
			continue
		}
		in := -1
		for i, a := range args {
			if a == "-i" {
				in = i
				break
			}
		}
		if in < 2 || args[in+1] != "/tmp/raw" {
			t.Fatalf("%q: no -i <raw> in %v", tc.fileName, args)
		}
		if args[in-2] != "-f" || args[in-1] != tc.want {
			t.Errorf("%q / %q: input format not pinned to %q: %v", tc.fileName, tc.link, tc.want, args)
		}
	}
}
