package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MemoriesDirName is the subdirectory holding one JSON file per memory.
const MemoriesDirName = "memories"

// GitignoreName is the ignore file billy writes inside the database directory.
const GitignoreName = ".gitignore"

const (
	maxSlugLen = 64
	maxKeyLen  = 128
)

// ErrMemoryNotFound means the requested memory key has no file.
var ErrMemoryNotFound = errors.New("memory not found")

// Memory is one stored memory: a key, its text, and both timestamps.
type Memory struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	CreatedAt T      `json:"created_at"`
	UpdatedAt T      `json:"updated_at"`
}

// MemoriesDir is the directory holding memory files.
func (s *Store) MemoriesDir() string { return filepath.Join(s.Dir, MemoriesDirName) }

// MemoryPath is the file holding key.
func (s *Store) MemoryPath(key string) string {
	return filepath.Join(s.MemoriesDir(), key+".json")
}

// Slugify lowercases text, folds every run of non-alphanumeric characters into
// a single dash and trims leading/trailing dashes. ASCII only, capped at 64
// characters so the derived filename stays well inside filesystem limits.
func Slugify(text string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(text) {
		alnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if alnum {
			if b.Len() >= maxSlugLen {
				break
			}
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			if b.Len() >= maxSlugLen {
				break
			}
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// validMemoryKey keeps a key usable as a filename inside memories/.
func validMemoryKey(k string) bool {
	if k == "" || len(k) > maxKeyLen || strings.HasPrefix(k, ".") || strings.Contains(k, "..") {
		return false
	}
	for _, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// memoryBytes is the deterministic stored form of a memory.
func memoryBytes(m *Memory) []byte {
	var o []kv
	o = addKV(o, "key", jsonStr(m.Key), true)
	o = addKV(o, "value", jsonStr(m.Value), true)
	o = addKV(o, "created_at", jsonStr(m.CreatedAt.Nano()), !m.CreatedAt.IsZero())
	o = addKV(o, "updated_at", jsonStr(m.UpdatedAt.Nano()), !m.UpdatedAt.IsZero())
	return []byte(renderObject(o, true, 0) + "\n")
}

// LoadMemory reads one memory; the bool reports whether it existed.
func (s *Store) LoadMemory(key string) (*Memory, bool, error) {
	if !validMemoryKey(key) {
		return nil, false, nil
	}
	b, err := os.ReadFile(s.MemoryPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var m Memory
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, false, fmt.Errorf("%s: %w", s.MemoryPath(key), err)
	}
	if m.Key == "" {
		m.Key = key
	}
	return &m, true, nil
}

// Remember stores text under key, deriving the key by slugifying text when key
// is empty. The bool reports whether the key already existed (an update).
// created_at is preserved across updates.
func (s *Store) Remember(text, key string, now time.Time) (*Memory, bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false, errors.New("memory text cannot be empty")
	}
	if key == "" {
		key = Slugify(text)
		if key == "" {
			return nil, false, errors.New("cannot derive a memory key from that text; pass --key=<key>")
		}
	}
	if !validMemoryKey(key) {
		return nil, false, fmt.Errorf("invalid memory key %q: use letters, digits, dash, underscore and dot", key)
	}
	prev, existed, err := s.LoadMemory(key)
	if err != nil {
		return nil, false, err
	}
	m := &Memory{Key: key, Value: text, CreatedAt: NewT(now), UpdatedAt: NewT(now)}
	if existed && prev != nil && !prev.CreatedAt.IsZero() {
		m.CreatedAt = prev.CreatedAt
	}
	if err := os.MkdirAll(s.MemoriesDir(), 0o755); err != nil {
		return nil, false, err
	}
	if err := writeFileAtomic(s.MemoryPath(key), memoryBytes(m)); err != nil {
		return nil, false, err
	}
	return m, existed, nil
}

// ListMemories reads every memory file, sorted by key.
func (s *Store) ListMemories() ([]*Memory, error) {
	entries, err := os.ReadDir(s.MemoriesDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]*Memory, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		m, ok, err := s.LoadMemory(strings.TrimSuffix(name, ".json"))
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Key < out[b].Key })
	return out, nil
}

// SearchMemories lists memories whose key or value contains keyword
// case-insensitively. An empty keyword lists everything.
func (s *Store) SearchMemories(keyword string) ([]*Memory, error) {
	all, err := s.ListMemories()
	if err != nil {
		return nil, err
	}
	if keyword == "" {
		return all, nil
	}
	needle := strings.ToLower(keyword)
	out := make([]*Memory, 0, len(all))
	for _, m := range all {
		if strings.Contains(strings.ToLower(m.Key), needle) ||
			strings.Contains(strings.ToLower(m.Value), needle) {
			out = append(out, m)
		}
	}
	return out, nil
}

// Forget deletes a memory; the bool reports whether a file was removed.
func (s *Store) Forget(key string) (bool, error) {
	if !validMemoryKey(key) {
		return false, fmt.Errorf("invalid memory key %q: use letters, digits, dash, underscore and dot", key)
	}
	err := os.Remove(s.MemoryPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// MemoriesIgnored reports whether .issues/.gitignore keeps memories out of git.
func (s *Store) MemoriesIgnored() bool {
	b, err := os.ReadFile(filepath.Join(s.Dir, GitignoreName))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		// Normalise the common spellings an ignore line may take so a broader
		// pattern still counts. Negation ("!") lines and globs beyond these are
		// not handled — a documented limit.
		l = strings.TrimPrefix(l, "./")
		l = strings.TrimPrefix(l, "/")
		l = strings.TrimSuffix(l, "/")
		if l == "memories" || l == "memories/*" || l == "memories/**" {
			return true
		}
	}
	return false
}
