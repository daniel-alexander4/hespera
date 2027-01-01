package photoscan

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// putFFmpeg makes ffmpeg on PATH a script that prints version and, when works
// is set, "makes" every thumbnail; version "" leaves none on PATH.
func putFFmpeg(t *testing.T, version string, works bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if version == "" {
		return
	}
	run := "exit 1"
	if works {
		run = `for a in "$@"; do out="$a"; done; echo x > "$out"`
	}
	script := "#!/bin/sh\nif [ \"$2\" = -version ]; then echo 'ffmpeg version " + version + " Copyright'; exit 0; fi\n" + run + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// ffprobe describes a HEIC with one plain picture.
	probe := "#!/bin/sh\necho '{\"streams\":[{\"index\":0,\"codec_type\":\"video\",\"disposition\":{\"default\":1}}]}'\n"
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(probe), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestThumbsRetriedAfterFFmpegChanges: a picture that failed under one ffmpeg
// is tried again when another is installed, and only then.
func TestThumbsRetriedAfterFFmpegChanges(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	lib := seedLibrary(t, db, "Pics", "home_media", root)
	s := newTestScanner(t, db, root)
	job := seedScanJob(t, db, lib)
	heic, err := os.ReadFile("../video/testdata/iphone_grid.heic")
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a.heic", "b.jpg"} {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, heic, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO photos (id, library_id, abs_path, kind, container) VALUES (?, ?, ?, 'photo', ?)",
			i+1, lib, p, filepath.Ext(name)[1:]); err != nil {
			t.Fatal(err)
		}
	}
	run := func(step string, wantHEIC, wantJPG bool) {
		t.Helper()
		if err := s.GenerateThumbsMissing(ctx, job, lib); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		for id, want := range map[int]bool{1: wantHEIC, 2: wantJPG} {
			var thumb string
			if err := db.QueryRow("SELECT thumb_path FROM photos WHERE id=?", id).Scan(&thumb); err != nil {
				t.Fatal(err)
			}
			if got := thumb != "" && thumb != thumbUnavailable; got != want {
				t.Fatalf("%s: photo %d thumb_path = %q, want made = %v", step, id, thumb, want)
			}
		}
	}
	blocked := func(step, version string, want bool) {
		t.Helper()
		if v, got := HEICBlockedBy(ctx, db, lib); got != want || (want && v != version) {
			t.Fatalf("%s: HEICBlockedBy = %q, %v; want %q, %v", step, v, got, version, want)
		}
	}

	putFFmpeg(t, "", false)
	run("no ffmpeg", false, false)
	blocked("no ffmpeg", "", true)
	// Still none: nothing is tried (each try is a warning in the log).
	if _, err := db.Exec("UPDATE scan_jobs SET progress_total=0"); err != nil {
		t.Fatal(err)
	}
	run("still no ffmpeg", false, false)
	var tried int
	if err := db.QueryRow("SELECT progress_total FROM scan_jobs WHERE id=?", job).Scan(&tried); err != nil || tried != 0 {
		t.Fatalf("still no ffmpeg: %d files tried again (%v)", tried, err)
	}
	putFFmpeg(t, "6.1.1-3ubuntu5", false)
	run("old ffmpeg", false, false)
	blocked("old ffmpeg", "6.1.1", true)
	// The same version again: left alone, though this one would work.
	putFFmpeg(t, "6.1.1-3ubuntu5", true)
	run("same version", false, false)
	putFFmpeg(t, "7.1.1", true)
	run("upgraded", true, true)
	blocked("upgraded", "", false)
}

// TestWrongThumbsRedoneOnce: thumbnails an earlier thumbMaker made may show one
// tile of a HEIC or a turned picture on its side, so they and the large renditions are made
// again, once, and other pictures are left alone.
func TestWrongThumbsRedoneOnce(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	lib := seedLibrary(t, db, "Pics", "home_media", root)
	s := newTestScanner(t, db, root)
	job := seedScanJob(t, db, lib)
	heic, err := os.ReadFile("../video/testdata/iphone_grid.heic")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.thumbsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a.heic", "b.jpg", "c.jpg"} {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, heic, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO photos (id, library_id, abs_path, kind, container, thumb_path) VALUES (?, ?, ?, 'photo', ?, 'old')",
			i+1, lib, p, filepath.Ext(name)[1:]); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.thumbsDir(), ThumbFileNames(int64(i + 1))[1]), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step string, id int64, wantThumb, wantFull bool) {
		t.Helper()
		var thumb string
		if err := db.QueryRow("SELECT thumb_path FROM photos WHERE id=?", id).Scan(&thumb); err != nil {
			t.Fatal(err)
		}
		full, _ := os.ReadFile(filepath.Join(s.thumbsDir(), ThumbFileNames(id)[1]))
		if (thumb == "old") != wantThumb || (string(full) == "old") != wantFull {
			t.Fatalf("%s: photo %d thumb %q rendition %q", step, id, thumb, full)
		}
	}
	if _, err := db.Exec("UPDATE photos SET orientation=CASE id WHEN 2 THEN 1 WHEN 3 THEN 6 ELSE 0 END"); err != nil {
		t.Fatal(err)
	}
	// What v0.91.13 to v0.98.0 left behind.
	if _, err := db.Exec("INSERT INTO app_settings (key, value) VALUES (?, '2 7.1.1')", ThumbStateKey(lib)); err != nil {
		t.Fatal(err)
	}
	// With no ffmpeg nothing can be remade, so nothing is thrown away.
	putFFmpeg(t, "", false)
	if err := s.GenerateThumbsMissing(ctx, job, lib); err != nil {
		t.Fatal(err)
	}
	check("no ffmpeg", 1, true, true)
	check("no ffmpeg", 3, true, true)
	putFFmpeg(t, "7.1.1", true)
	if err := s.GenerateThumbsMissing(ctx, job, lib); err != nil {
		t.Fatal(err)
	}
	check("remade", 1, false, false)
	check("remade", 2, true, true)
	check("remade", 3, false, false)
	if _, err := db.Exec("UPDATE photos SET thumb_path='old'"); err != nil {
		t.Fatal(err)
	}
	putFFmpeg(t, "7.1.2", true)
	if err := s.GenerateThumbsMissing(ctx, job, lib); err != nil {
		t.Fatal(err)
	}
	check("second time", 1, true, false)
	check("second time", 3, true, false)
}
