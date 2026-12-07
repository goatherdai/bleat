package bleat

import "time"

// MemoriesDir is the directory holding one file per memory.
func (s *Store) MemoriesDir() string { return s.s.MemoriesDir() }

// MemoryPath is the file that holds key.
func (s *Store) MemoryPath(key string) string { return s.s.MemoryPath(key) }

// LoadMemory reads one memory; the bool reports whether it existed. This is the
// primitive behind `bleat recall`.
func (s *Store) LoadMemory(key string) (*Memory, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.s.LoadMemory(key)
}

// Remember stores text under key, deriving the key from text when key is empty.
// The bool reports whether the key already existed (an update); created_at is
// preserved across updates.
func (s *Store) Remember(text, key string, now time.Time) (*Memory, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s.Remember(text, key, now)
}

// ListMemories reads every memory, sorted by key.
func (s *Store) ListMemories() ([]*Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.s.ListMemories()
}

// SearchMemories lists memories whose key or value contains keyword
// case-insensitively; an empty keyword lists everything.
func (s *Store) SearchMemories(keyword string) ([]*Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.s.SearchMemories(keyword)
}

// Forget deletes a memory; the bool reports whether a file was removed.
func (s *Store) Forget(key string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s.Forget(key)
}

// MemoriesIgnored reports whether .issues/.gitignore keeps memories out of git.
func (s *Store) MemoriesIgnored() bool { return s.s.MemoriesIgnored() }
