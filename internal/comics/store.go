package comics

import (
	"os"
	"sync"
	"time"
)

// Store holds Pepper&Carrot's episode list: the file as downloaded, at path,
// and its parse. Small enough (35 KB) that it is simply re-read at startup.
type Store struct {
	path string

	mu        sync.RWMutex
	episodes  []Episode
	refreshed time.Time
}

// OpenStore loads a saved list if there is one; a missing or unreadable file
// leaves the store empty (the tab shows Set up).
func OpenStore(path string) *Store {
	s := &Store{path: path}
	if data, err := os.ReadFile(path); err == nil {
		if eps, err := ParseEpisodes(data); err == nil {
			s.episodes = eps
			if st, err := os.Stat(path); err == nil {
				s.refreshed = st.ModTime()
			}
		}
	}
	return s
}

// Ready reports whether an episode list is loaded.
func (s *Store) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.episodes) > 0
}

// Episodes returns the episodes, oldest first. The slice is shared: callers
// must not change it.
func (s *Store) Episodes() []Episode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.episodes
}

// Episode finds one by number.
func (s *Store) Episode(n int) (Episode, bool) {
	for _, e := range s.Episodes() {
		if e.Number == n {
			return e, true
		}
	}
	return Episode{}, false
}

// RefreshedAt is when the saved list was written.
func (s *Store) RefreshedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.refreshed
}

// Replace parses data first and only then saves it (through a temp renamed
// into place) and swaps it in, so a bad download leaves the old list serving.
func (s *Store) Replace(data []byte) (int, error) {
	eps, err := ParseEpisodes(data)
	if err != nil {
		return 0, err
	}
	tmp := s.path + ".building"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	s.mu.Lock()
	s.episodes, s.refreshed = eps, time.Now()
	s.mu.Unlock()
	return len(eps), nil
}
