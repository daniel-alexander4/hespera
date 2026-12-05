package video

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// lectureClip writes a 4 s H.264/AAC MP4 with a cover picture, the shape
// of MIT's lecture uploads.
func lectureClip(t *testing.T, dir string, withSubs bool) string {
	t.Helper()
	p := filepath.Join(dir, "lecture.mp4")
	cover := filepath.Join(dir, "cover.jpg")
	if b, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=64x64", "-frames:v", "1", cover).CombinedOutput(); err != nil {
		t.Fatalf("cover: %v %s", err, b)
	}
	args := []string{"-nostdin", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=4",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-i", cover}
	if withSubs {
		args = append(args, "-i", writeSRT(t, dir))
	}
	args = append(args, "-map", "0", "-map", "1", "-map", "2")
	if withSubs {
		args = append(args, "-map", "3", "-c:s", "mov_text")
	}
	args = append(args, "-c:v:0", "libx264", "-c:v:1", "copy", "-disposition:v:1", "attached_pic", "-c:a", "aac", p)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("clip: %v %s", err, b)
	}
	return p
}

func writeSRT(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "lecture.srt")
	if err := os.WriteFile(p, []byte("1\n00:00:00,500 --> 00:00:02,000\nLinear algebra.\n\n2\n00:00:02,500 --> 00:00:03,500\nMatrices.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMuxCaptionsAddsTheSRTAsATextTrack(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := lectureClip(t, dir, false)
	dst := filepath.Join(dir, "captioned.mp4")
	if err := MuxCaptions(context.Background(), src, writeSRT(t, dir), "eng", dst); err != nil {
		t.Fatal(err)
	}
	out, err := Probe(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	var subs, pics int
	for _, s := range out.Streams {
		if s.CodecType == "subtitle" && s.CodecName == "mov_text" && s.Language == "eng" {
			subs++
		}
		if s.AttachedPic {
			pics++
		}
	}
	if subs != 1 || pics != 1 {
		t.Fatalf("streams %+v", out.Streams)
	}
}

func TestMuxCaptionsLeavesAVideoWithSubtitlesAlone(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := lectureClip(t, dir, true)
	dst := filepath.Join(dir, "captioned.mp4")
	if err := MuxCaptions(context.Background(), src, writeSRT(t, dir), "eng", dst); !errors.Is(err, ErrHasSubtitles) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatal("wrote a second copy of a captioned video")
	}
}

func TestCheckCaptionedRefusesALostTrackOrLength(t *testing.T) {
	in := &ProbeResult{Format: ProbeFormat{Duration: "100"}, Streams: []ProbeStream{{CodecType: "video"}, {CodecType: "audio"}}}
	good := &ProbeResult{Format: ProbeFormat{Duration: "100.5"}, Streams: []ProbeStream{{CodecType: "video"}, {CodecType: "audio"}, {CodecType: "subtitle"}}}
	if err := checkCaptioned(in, good); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]*ProbeResult{
		"no subtitles": {Format: ProbeFormat{Duration: "100"}, Streams: []ProbeStream{{CodecType: "video"}, {CodecType: "audio"}}},
		"lost audio":   {Format: ProbeFormat{Duration: "100"}, Streams: []ProbeStream{{CodecType: "video"}, {CodecType: "subtitle"}}},
		"short":        {Format: ProbeFormat{Duration: "90"}, Streams: []ProbeStream{{CodecType: "video"}, {CodecType: "audio"}, {CodecType: "subtitle"}}},
	} {
		if checkCaptioned(in, out) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
