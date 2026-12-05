package sheetmusic

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Store is the local copy of Mutopia's catalog: the catalog file as
// downloaded, kept in the data directory and parsed into memory. Unlike
// Gutenberg's 78k books there is nothing to index — the whole catalog is a
// 1 MB file of 2k pieces — so it is a file, not a database.
type Store struct {
	path string
	mu   sync.RWMutex
	cat  *Catalog // nil until a catalog exists
}

// OpenStore loads the catalog at path if one has been downloaded. A file that
// no longer parses is ignored (the page offers Set up again), never fatal.
func OpenStore(path string) *Store {
	s := &Store{path: path}
	if data, err := os.ReadFile(path); err == nil {
		if pieces, _, err := ParseCatalog(data); err == nil {
			s.cat = NewCatalog(pieces)
		}
	}
	return s
}

// Ready reports whether a catalog is loaded.
func (s *Store) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cat != nil
}

// Catalog is the current catalog (nil before one exists). It is immutable, so
// a caller may keep using it after a refresh swaps in another.
func (s *Store) Catalog() *Catalog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cat
}

// RefreshedAt is when the current catalog was downloaded (zero if none).
func (s *Store) RefreshedAt() time.Time {
	st, err := os.Stat(s.path)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// Replace parses a freshly downloaded catalog and, only if it parses, writes
// it over the old file and swaps it in. A failed download or parse leaves the
// previous catalog serving.
func (s *Store) Replace(data []byte) (pieces, skipped int, err error) {
	parsed, skipped, err := ParseCatalog(data)
	if err != nil {
		return 0, skipped, err
	}
	tmp := s.path + ".building"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return 0, skipped, err
	}
	defer os.Remove(tmp) // a no-op once renamed
	cat := NewCatalog(parsed)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(tmp, s.path); err != nil {
		return 0, skipped, fmt.Errorf("save the Mutopia catalog: %w", err)
	}
	s.cat = cat
	return cat.Len(), skipped, nil
}
