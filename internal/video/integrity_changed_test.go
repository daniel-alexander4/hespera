package video

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRepairFileRefusesChangedOriginal: a file rewritten while its remux ran
// (tag edit, a new copy dropped over it) must never be replaced by a remux of
// the OLD bytes. Each case changes exactly one of size / mtime / identity, so
// every conjunct of the check is exercised on its own.
func TestRepairFileRefusesChangedOriginal(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		change func(t *testing.T, path string) string // mutates path, returns its new content
	}{
		{"size", func(t *testing.T, path string) string {
			c := "ORIGINAL-corrupt+appended"
			if err := os.WriteFile(path, []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, base, base); err != nil {
				t.Fatal(err)
			}
			return c
		}},
		{"mtime", func(t *testing.T, path string) string {
			c := "ORIGINAL-CORRUPT" // same length, new bytes
			if err := os.WriteFile(path, []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, base.Add(time.Hour), base.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			return c
		}},
		{"inode", func(t *testing.T, path string) string {
			c := "ORIGINAL-CORRUPT" // same length and mtime, a different file
			other := path + ".new"
			if err := os.WriteFile(other, []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(other, base, base); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(other, path); err != nil {
				t.Fatal(err)
			}
			return c
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			orig := filepath.Join(dir, "foo.mkv")
			if err := os.WriteFile(orig, []byte("ORIGINAL-corrupt"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(orig, base, base); err != nil {
				t.Fatal(err)
			}
			var want string
			swapRepairSeams(t,
				func(_ context.Context, path string, _ bool) (int, error) {
					if strings.Contains(path, repairTempPrefix) {
						return 0, nil
					}
					return 3, nil
				},
				func(_ context.Context, _, dst string) error {
					want = tc.change(t, orig) // the original changes while the remux runs
					return os.WriteFile(dst, []byte("REMUXED-clean"), 0o644)
				},
				func(context.Context, string) (*ProbeResult, error) { return twoStream("100.0"), nil },
			)
			out, err := RepairFile(context.Background(), orig, true)
			if err != nil {
				t.Fatalf("RepairFile: %v", err)
			}
			if out.Replaced || out.Status != "flagged" {
				t.Fatalf("got %+v, want flagged/not-replaced when the original changed mid-repair", out)
			}
			if b, _ := os.ReadFile(orig); string(b) != want {
				t.Fatalf("original overwritten: %q, want the concurrent write %q", b, want)
			}
			if _, err := os.Stat(filepath.Join(dir, repairTempPrefix+"foo.mkv")); !os.IsNotExist(err) {
				t.Fatal("temp must be discarded when the replace is refused")
			}
		})
	}
}
