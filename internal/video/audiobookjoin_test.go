package video

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestFFMetaEscape(t *testing.T) {
	if got := ffmetaEscape("a=b;c#d\\e\nf\rg"); got != `a\=b\;c\#d\\e\`+"\n"+`fg` {
		t.Fatalf("escaped = %q", got)
	}
}

func TestCheckJoinedRefusesLostChaptersOrLength(t *testing.T) {
	two := []ProbeChapter{{}, {}}
	ok := &ProbeResult{Format: ProbeFormat{Duration: "1000.0"}, Chapters: two}
	if err := checkJoined(ok, 2, 1005); err != nil {
		t.Fatalf("a good join was refused: %v", err)
	}
	// The concat demuxer's failure: every chapter gone.
	if err := checkJoined(&ProbeResult{Format: ProbeFormat{Duration: "1000.0"}}, 2, 1000); err == nil {
		t.Fatal("a join that lost its chapters was accepted")
	}
	if err := checkJoined(ok, 2, 1020); err == nil {
		t.Fatal("a join 20 s short of its parts was accepted")
	}
}

// makePart writes a sine-tone m4a of secs seconds, with the given chapter
// titles splitting it evenly (none → no chapters).
func makePart(t *testing.T, dir, name string, secs int, chapters ...string) string {
	t.Helper()
	out := filepath.Join(dir, name)
	args := []string{"-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=frequency=440:duration=" + strconv.Itoa(secs)}
	if len(chapters) > 0 {
		meta := ";FFMETADATA1\n"
		step := secs * 1000 / len(chapters)
		for i, c := range chapters {
			meta += "[CHAPTER]\nTIMEBASE=1/1000\nSTART=" + strconv.Itoa(i*step) + "\nEND=" + strconv.Itoa((i+1)*step) + "\ntitle=" + c + "\n"
		}
		mp := filepath.Join(dir, name+".meta")
		if err := os.WriteFile(mp, []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-i", mp, "-map", "0:a", "-map_chapters", "1")
	}
	args = append(args, "-c:a", "aac", "-f", "mp4", out)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("make %s: %v %s", name, err, b)
	}
	return out
}

func TestJoinAudiobookKeepsEveryChapterTagsAndCover(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	p1 := makePart(t, dir, "Part1.m4b", 4, "Opening", "Second")
	p2 := makePart(t, dir, "Part2.m4b", 3)
	cover := filepath.Join(dir, "cover.jpg")
	if b, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=64x64", "-frames:v", "1", cover).CombinedOutput(); err != nil {
		t.Fatalf("cover: %v %s", err, b)
	}
	dst := filepath.Join(dir, "joined.m4b")
	if err := JoinAudiobook(context.Background(), []string{p1, p2}, BookTags{Title: "A = B; #1", Author: "Ann Author", Cover: cover}, dst); err != nil {
		t.Fatal(err)
	}
	pr, err := Probe(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	p1pr, _ := Probe(context.Background(), p1)
	p1dur, _ := strconv.ParseFloat(p1pr.Format.Duration, 64)
	if len(pr.Chapters) != 3 {
		t.Fatalf("chapters = %+v", pr.Chapters)
	}
	if pr.Chapters[0].Title != "Opening" || pr.Chapters[2].Title != "Part 2" {
		t.Fatalf("chapter titles = %+v", pr.Chapters)
	}
	if math.Abs(pr.Chapters[2].StartSec-p1dur) > 0.05 {
		t.Fatalf("part 2 starts at %.3f, want %.3f", pr.Chapters[2].StartSec, p1dur)
	}
	tags, hasArt, err := ProbeTags(context.Background(), dst)
	if err != nil || tags["album"] != "A = B; #1" || tags["artist"] != "Ann Author" || !hasArt {
		t.Fatalf("tags = %v art %v err %v", tags, hasArt, err)
	}
	art := filepath.Join(dir, "art.jpg")
	if b, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-i", dst, "-an", "-map", "0:v", "-frames:v", "1", "-c", "copy", art).CombinedOutput(); err != nil {
		t.Fatalf("no cover in the joined book: %v %s", err, b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".join-meta.txt")); !os.IsNotExist(err) {
		t.Fatal("the metadata temp was left behind")
	}
}

func TestJoinAudiobookOnePartNoCover(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	p := makePart(t, dir, "only.m4b", 3, "One", "Two", "Three")
	dst := filepath.Join(dir, "book.m4b")
	if err := JoinAudiobook(context.Background(), []string{p}, BookTags{Title: "Solo"}, dst); err != nil {
		t.Fatal(err)
	}
	pr, err := Probe(context.Background(), dst)
	if err != nil || len(pr.Chapters) != 3 {
		t.Fatalf("probe = %+v %v", pr, err)
	}
	if err := JoinAudiobook(context.Background(), nil, BookTags{}, dst); err == nil {
		t.Fatal("joining nothing succeeded")
	}
}

// makeMP3 writes a sine-tone MP3 of secs seconds with an ID3 title, like an
// Open Yale lecture.
func makeMP3(t *testing.T, dir, name string, secs int) string {
	t.Helper()
	out := filepath.Join(dir, name)
	if b, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=frequency=330:duration="+strconv.Itoa(secs),
		"-c:a", "libmp3lame", "-b:a", "64k", "-metadata", "title=tag title", "-f", "mp3", out).CombinedOutput(); err != nil {
		t.Skipf("no mp3 encoder: %v %s", err, b)
	}
	return out
}

// An Open Yale course: MP3 lectures copied (not re-encoded) into one m4b,
// one chapter per lecture named by the caller, whatever the parts carry.
func TestJoinAudiobookCopiesMP3PartsOneChapterEach(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	p1 := makeMP3(t, dir, "01.mp3", 3)
	p2 := makeMP3(t, dir, "02.mp3", 2)
	p3 := makeMP3(t, dir, "03.mp3", 2)
	dst := filepath.Join(dir, "course.m4b")
	titles := []string{"Why Finance?", "Utilities: Endowments", "Yield"}
	if err := JoinAudiobook(context.Background(), []string{p1, p2, p3}, BookTags{Title: "Financial Theory", Author: "Yale University", PartTitles: titles}, dst); err != nil {
		t.Fatal(err)
	}
	pr, err := Probe(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.Chapters) != 3 {
		t.Fatalf("chapters = %+v", pr.Chapters)
	}
	for i, c := range pr.Chapters {
		if c.Title != titles[i] {
			t.Fatalf("chapter %d is %q, want %q", i+1, c.Title, titles[i])
		}
	}
	codec := ""
	for _, s := range pr.Streams {
		if s.CodecType == "audio" {
			codec = s.CodecName
		}
	}
	if codec != "mp3" {
		t.Fatalf("the joined book's audio is %q, want the lectures' mp3 copied", codec)
	}
	if err := JoinAudiobook(context.Background(), []string{p1, p2}, BookTags{PartTitles: titles}, dst); err == nil {
		t.Fatal("a join with more titles than parts succeeded")
	}
}
