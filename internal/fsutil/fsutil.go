// Package fsutil holds small filesystem helpers shared across packages.
package fsutil

import (
	"io"
	"os"
	"path/filepath"
)

// WriteFileAtomic writes data to path via a temp file in the same directory and
// an atomic rename, so a crash or partial write never leaves a truncated file at
// path (and never replaces a good file with a half-written one). The parent
// directory must already exist.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeAtomic(path, perm, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

// WriteReaderAtomic is WriteFileAtomic for a streamed source (e.g. an HTTP
// response body) — it copies r into the temp file then renames, avoiding
// buffering the whole payload in memory. Bound r (io.LimitReader) at the call site.
func WriteReaderAtomic(path string, r io.Reader, perm os.FileMode) error {
	return writeAtomic(path, perm, func(f *os.File) error {
		_, err := io.Copy(f, r)
		return err
	})
}

func writeAtomic(path string, perm os.FileMode, fill func(*os.File) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := fill(f); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	// Flush the bytes before the rename publishes them: without it a crash can
	// leave the new name pointing at a zero-length or partial file.
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	SyncDir(filepath.Dir(path))
	return nil
}

// SyncFile fsyncs an already-written file by path (e.g. one an external
// process such as ffmpeg produced) so its bytes are durable before a rename
// publishes it.
func SyncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	serr := f.Sync()
	if cerr := f.Close(); serr == nil {
		serr = cerr
	}
	return serr
}

// SyncDir fsyncs a directory so a rename inside it is durable. Best-effort:
// some platforms (Windows) cannot open or sync a directory, and the rename has
// already happened, so a failure here is not worth failing the write over.
func SyncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
