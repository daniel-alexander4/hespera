package textbooks

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// Store holds the OpenStax catalog: the parsed books, saved at path in
// Hespera's own form (a few dozen KB), re-read at startup.
type Store struct {
	path string

	mu        sync.RWMutex
	books     []Book
	refreshed time.Time
}

// OpenStore loads a saved catalog if there is one; a missing or unreadable
// file leaves the store empty (the tab shows Set up).
func OpenStore(path string) *Store {
	s := &Store{path: path}
	if data, err := os.ReadFile(path); err == nil {
		var books []Book
		if json.Unmarshal(data, &books) == nil && len(books) > 0 {
			s.books = books
			if st, err := os.Stat(path); err == nil {
				s.refreshed = st.ModTime()
			}
		}
	}
	return s
}

// Ready reports whether a catalog is loaded.
func (s *Store) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.books) > 0
}

// Books returns the catalog, by title. The slice is shared: callers must not
// change it.
func (s *Store) Books() []Book {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.books
}

// Book finds one by slug.
func (s *Store) Book(slug string) (Book, bool) {
	for _, b := range s.Books() {
		if b.Slug == slug {
			return b, true
		}
	}
	return Book{}, false
}

// RefreshedAt is when the saved catalog was written.
func (s *Store) RefreshedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.refreshed
}

// Replace parses OpenStax's answer first and only then saves the result
// (through a temp renamed into place) and swaps it in, so a bad download
// leaves the old catalog serving.
func (s *Store) Replace(data []byte) (int, error) {
	books, err := ParseCatalog(data)
	if err != nil {
		return 0, err
	}
	out, err := json.Marshal(books)
	if err != nil {
		return 0, err
	}
	tmp := s.path + ".building"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	s.mu.Lock()
	s.books, s.refreshed = books, time.Now()
	s.mu.Unlock()
	return len(books), nil
}
