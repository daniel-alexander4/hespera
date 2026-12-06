package web

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hespera/internal/opencourses"
	"hespera/internal/playback"
	"hespera/internal/video"
)

// Open Yale's audio lectures, tested against the real template with the
// fixed list swapped for one course whose lectures are real MP3s made here.

func ffmpegBytes(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), name)
	args = append([]string{"-nostdin", "-v", "error", "-y"}, append(args, out)...)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make %s: %v %s", name, err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func sha1Hex(b []byte) string {
	s := sha1.Sum(b)
	return hex.EncodeToString(s[:])
}

// yaleTestCourse swaps the list for one three-lecture course whose files
// fake serves, each pinned to its real size and SHA-1.
func yaleTestCourse(t *testing.T, fake *fakeLibrivox) opencourses.AudioCourse {
	t.Helper()
	c := opencourses.AudioCourse{ID: "oyc_Test_Course", Title: "Financial Theory", Seconds: 7}
	fake.bodies = map[string][]byte{}
	for i, title := range []string{"Why Finance?", "Utilities: Endowments", "Yield"} {
		name := "0" + strconv.Itoa(i+1) + " - lecture.mp3"
		body := ffmpegBytes(t, "l.mp3", "-f", "lavfi", "-i", "sine=frequency=330:duration="+strconv.Itoa(3-i/2),
			"-c:a", "libmp3lame", "-b:a", "64k", "-f", "mp3")
		fake.bodies[name] = body
		c.Lectures = append(c.Lectures, opencourses.Lecture{N: i + 1, Title: title, File: name, SHA1: sha1Hex(body), Size: int64(len(body))})
	}
	cover := ffmpegBytes(t, "c.jpg", "-f", "lavfi", "-i", "color=c=blue:s=64x64", "-frames:v", "1")
	fake.bodies["__ia_thumb.jpg"] = cover
	c.Cover = opencourses.CoverFile{Name: "__ia_thumb.jpg", SHA1: sha1Hex(cover), Size: int64(len(cover))}
	saved := opencourses.YaleAudio
	opencourses.YaleAudio = []opencourses.AudioCourse{c}
	t.Cleanup(func() { opencourses.YaleAudio = saved })
	return c
}

func newYaleAudioHandler(t *testing.T) (*Handler, *fakeLibrivox, string, opencourses.AudioCourse) {
	t.Helper()
	h, fake, root := newLibrivoxHandler(t, true)
	h.yaleSrc = fake
	return h, fake, root, yaleTestCourse(t, fake)
}

func postYaleAdd(t *testing.T, h *Handler, id string) (int, addResult) {
	t.Helper()
	return postJSONAdd(t, h, context.Background(), "/audiobooks/free/yale/add", id)
}

func TestYaleLecturesListRendersWithNoRequest(t *testing.T) {
	h, fake, _, c := newYaleAudioHandler(t)
	code, body := getPage(t, h, "/audiobooks/free?src=yale")
	if code != 200 {
		t.Fatalf("page answered %d", code)
	}
	for _, want := range []string{
		c.Title, "3 lectures", `src="https://archive.org/services/img/oyc_Test_Course"`, `referrerpolicy="no-referrer"`,
		`aria-current="page">Open Yale lectures</a>`, `action="/audiobooks/free/yale/add"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
	if len(fake.searches) != 0 || len(fake.lookups) != 0 || fake.downloadCount() != 0 {
		t.Fatalf("the list contacted the archive: %v %v %v", fake.searches, fake.lookups, fake.downloads)
	}
	// LibriVox's page is unchanged at its old address.
	if _, body := getPage(t, h, "/audiobooks/free"); !strings.Contains(body, "The Art of War") || !strings.Contains(body, `aria-current="page">LibriVox</a>`) {
		t.Fatal("LibriVox's page lost its books or its tab")
	}
}

func TestYaleLecturesAddJoinsOneChapterPerLecture(t *testing.T) {
	h, fake, root, c := newYaleAudioHandler(t)
	code, res := postYaleAdd(t, h, c.ID)
	if code != 200 || !res.OK || res.State != "adding" {
		t.Fatalf("add answered %d %+v", code, res)
	}
	h.freeWG.Wait()
	if st := h.courseState(yaleAudioStateKey(c.ID)); st.Running || st.Err != "" {
		t.Fatalf("add ended %+v", st)
	}
	dst := filepath.Join(root, opencourses.AudioFolder, "Financial Theory [oyc_Test_Course].m4b")
	var id int64
	var title, author string
	var chapters int
	if err := h.db.QueryRow(`SELECT id, title, author, chapter_count FROM audiobooks WHERE abs_path=?`, dst).Scan(&id, &title, &author, &chapters); err != nil {
		t.Fatalf("no row for %s: %v", dst, err)
	}
	if title != c.Title || author != "Yale University" || chapters != 3 {
		t.Fatalf("row = %q %q %d chapters", title, author, chapters)
	}
	pr, err := video.Probe(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	for i, ch := range pr.Chapters {
		if ch.Title != c.Lectures[i].Title {
			t.Fatalf("chapter %d is %q, want %q", i+1, ch.Title, c.Lectures[i].Title)
		}
	}
	if got := strings.Join(fake.downloads, ","); got != "01 - lecture.mp3,02 - lecture.mp3,03 - lecture.mp3,__ia_thumb.jpg" {
		t.Fatalf("downloads = %s", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(dst)); len(entries) != 1 {
		t.Fatalf("the course folder holds %v (the lectures should be gone)", entries)
	}
	// The book plays without a transcode in Chrome (the lectures' MP3 is
	// copied into the m4b).
	st, _ := os.Stat(dst)
	chrome, _ := playback.Profile("web-chrome", "")
	out := playback.Decide(chrome, playback.FromProbe(pr, "m4b", st.Size(), 0, 0), "")
	if out.Decision == playback.Transcode {
		t.Fatalf("the joined course would transcode: %+v", out)
	}
	t.Logf("chrome plays the joined course as %s (audio re-encoded: %v)", out.Decision, out.AudioTranscode)
	// Adding it again finds it and downloads nothing.
	n := fake.downloadCount()
	if code, again := postYaleAdd(t, h, c.ID); code != 200 || again.State != "present" || again.BookID != id || fake.downloadCount() != n {
		t.Fatalf("second add %d %+v", code, again)
	}
	if _, body := getPage(t, h, "/audiobooks/free?src=yale"); !strings.Contains(body, `href="/audiobook/player?file=`+strconv.FormatInt(id, 10)+`"`) {
		t.Fatal("the card doesn't link to the added course")
	}
}

func TestYaleLecturesAddRefusesALectureThatDoesntMatchThePin(t *testing.T) {
	h, fake, root, c := newYaleAudioHandler(t)
	// The archive's second lecture is not the file the list pinned.
	fake.bodies[c.Lectures[1].File] = append([]byte("x"), fake.bodies[c.Lectures[1].File][1:]...)
	if code, res := postYaleAdd(t, h, c.ID); code != 200 || res.State != "adding" {
		t.Fatalf("add answered %d %+v", code, res)
	}
	h.freeWG.Wait()
	st := h.courseState(yaleAudioStateKey(c.ID))
	if st.Running || !strings.Contains(st.Err, "doesn't match") {
		t.Fatalf("add ended %+v", st)
	}
	if got := strings.Join(fake.downloads, ","); got != "01 - lecture.mp3,02 - lecture.mp3" {
		t.Fatalf("downloads = %s (nothing after the bad lecture)", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, opencourses.AudioFolder)); len(entries) != 0 {
		t.Fatalf("the course folder holds %v", entries)
	}
	var n int
	_ = h.db.QueryRow(`SELECT COUNT(*) FROM audiobooks`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d audiobooks listed", n)
	}
	if _, body := getPage(t, h, "/audiobooks/free?src=yale"); !strings.Contains(body, "doesn&#39;t match") || !strings.Contains(body, "Try again") {
		t.Fatal("the card doesn't say why the add failed")
	}
}

func TestYaleLecturesSecondAddWhileOneRunsIsRefused(t *testing.T) {
	h, fake, _, c := newYaleAudioHandler(t)
	fake.started = make(chan struct{})
	gate := make(chan struct{})
	fake.gate = gate
	started := fake.started
	// Open the gate however the test ends: a failed assertion must not leave
	// the add blocked, or Shutdown (an earlier cleanup, so it runs after this
	// one) waits on it forever.
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	if code, res := postYaleAdd(t, h, c.ID); code != 200 || res.State != "adding" {
		t.Fatalf("add answered %d %+v", code, res)
	}
	<-started
	if code, res := postYaleAdd(t, h, c.ID); code != http.StatusConflict {
		t.Fatalf("second add answered %d %+v", code, res)
	}
	if _, body := getPage(t, h, "/audiobooks/free?src=yale"); !strings.Contains(body, `data-free-pending="/audiobooks/free/yale/status?id=oyc_Test_Course"`) || !strings.Contains(body, "Downloading lecture 1 of 3…") {
		t.Fatal("the card doesn't show the add in progress")
	}
	if _, body := getPage(t, h, "/audiobooks/free/yale/status?id="+c.ID); !strings.Contains(body, `"pending":true`) {
		t.Fatalf("status = %s", body)
	}
	release()
	h.freeWG.Wait()
	if _, body := getPage(t, h, "/audiobooks/free/yale/status?id="+c.ID); !strings.Contains(body, `"pending":false`) {
		t.Fatalf("status after = %s", body)
	}
}

func TestYaleLecturesAddRefusesWhatTheListDoesntName(t *testing.T) {
	h, fake, _, _ := newYaleAudioHandler(t)
	for _, id := range []string{"oyc_Not_Listed", "art_of_war_librivox", ""} {
		if code, res := postYaleAdd(t, h, id); code != http.StatusNotFound || res.OK {
			t.Fatalf("add %q answered %d %+v", id, code, res)
		}
	}
	if fake.downloadCount() != 0 {
		t.Fatalf("downloaded %v", fake.downloads)
	}
}

func TestYaleLecturesAddRefusesWhenTheDiskIsShort(t *testing.T) {
	h, fake, _, c := newYaleAudioHandler(t)
	need := uint64(2*c.Size()) + yaleJoinMargin
	h.diskFreeSrc = func(string) (uint64, bool) { return need - 1, true }
	code, res := postYaleAdd(t, h, c.ID)
	if code != http.StatusInsufficientStorage || !strings.Contains(res.Message, "Not enough free space") {
		t.Fatalf("add answered %d %+v", code, res)
	}
	if fake.downloadCount() != 0 || h.freeAddBusy(filepath.Join(h.cfg.MediaRoot, "Audiobooks", opencourses.AudioFolder, "Financial Theory [oyc_Test_Course].m4b")) {
		t.Fatal("a refused add started anyway")
	}
	// Exactly enough is enough.
	h.diskFreeSrc = func(string) (uint64, bool) { return need, true }
	if code, res := postYaleAdd(t, h, c.ID); code != 200 || res.State != "adding" {
		t.Fatalf("add with room answered %d %+v", code, res)
	}
	h.freeWG.Wait()
}
