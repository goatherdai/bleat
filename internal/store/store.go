package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DirName is the tracked directory holding the whole database.
const DirName = ".issues"

// ConfigName is the tracked config file inside the database directory.
const ConfigName = "config.json"

// ErrNotInitialized means no .issues directory was found.
var ErrNotInitialized = errors.New("no bleat store found")

// ErrNotFound means the requested issue has no file.
var ErrNotFound = errors.New("issue not found")

// Config is .issues/config.json.
type Config struct {
	Prefix string `json:"prefix"`
	// TrackMemories opts memories INTO git; they are gitignored by default.
	TrackMemories bool `json:"track_memories,omitempty"`
}

// Store is a file-per-issue database rooted at a .issues directory.
type Store struct {
	Dir string
	// Writes counts atomic file writes; tests use it to prove single-write ops.
	Writes int
	// SuffixGen overrides random id suffixes; tests inject collisions.
	SuffixGen func(n int) string
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// Discover resolves the database directory: BLEAT_DIR names the .issues
// directory directly, otherwise walk up from start looking for .issues.
// The walk STOPS at a directory carrying the nested pointer (.issues.json):
// that repo opted into nested mode, so without a checkout there is no store
// — and never a fallback to some ancestor's store (D4: only init and sync
// materialize; every other verb errors with the init hint).
func Discover(start string) (*Store, error) {
	if start == "" {
		start = "."
	}
	for _, name := range []string{"BLEAT_DIR"} {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			continue
		}
		abs, err := filepath.Abs(v)
		if err != nil {
			return nil, err
		}
		if !isDir(abs) {
			return nil, fmt.Errorf("%s=%s: %w", name, v, ErrNotInitialized)
		}
		return &Store{Dir: abs}, nil
	}
	dir, err := filepath.Abs(start)
	if err != nil {
		return nil, err
	}
	for {
		if cand := filepath.Join(dir, DirName); isDir(cand) {
			return &Store{Dir: cand}, nil
		}
		if _, err := os.Stat(filepath.Join(dir, PointerName)); err == nil {
			return nil, ErrNotInitialized
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, ErrNotInitialized
		}
		dir = parent
	}
}

// DefaultDir is where `bleat init` creates the database for a working dir.
func DefaultDir(start string) string {
	for _, name := range []string{"BLEAT_DIR"} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			abs, err := filepath.Abs(v)
			if err == nil {
				return abs
			}
			return v
		}
	}
	if start == "" {
		start = "."
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		abs = start
	}
	return filepath.Join(abs, DirName)
}

func validPrefix(p string) bool {
	if p == "" || len(p) > 32 {
		return false
	}
	for _, r := range p {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return !strings.HasPrefix(p, "-") && !strings.HasSuffix(p, "-")
}

// gitignoreBytes is the .issues/.gitignore init writes: memories/ is ignored
// by default (config track_memories opts back in) and the atomic-write temp
// files are always ignored.
func gitignoreBytes(trackMemories bool) []byte {
	var b strings.Builder
	if !trackMemories {
		b.WriteString("memories/\n")
	}
	b.WriteString(".*.tmp\n")
	return []byte(b.String())
}

// Init creates (or reuses) a database directory with memories gitignored.
func Init(dir, prefix string) (*Store, error) { return InitWith(dir, prefix, false) }

// InitWith creates (or reuses) a database directory: config.json plus the
// .issues/.gitignore that keeps memories out of git unless trackMemories opts
// in. An existing .gitignore is never overwritten. A re-init PRESERVES values
// already on disk unless a flag overrides them — silently flipping config back
// would detach track_memories from a .gitignore that was already written.
func InitWith(dir, prefix string, trackMemories bool) (*Store, error) {
	explicitPrefix := prefix != ""
	if prefix == "" {
		prefix = "bleat"
	}
	s := &Store{Dir: dir}
	existing, exists, err := s.readConfigIfExists()
	if err != nil {
		return nil, err
	}
	if exists {
		if !explicitPrefix && existing.Prefix != "" {
			prefix = existing.Prefix
		}
		if !trackMemories {
			trackMemories = existing.TrackMemories
		}
	}
	if !validPrefix(prefix) {
		return nil, fmt.Errorf("invalid prefix %q: use lowercase letters, digits and dashes", prefix)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := s.writeConfig(Config{Prefix: prefix, TrackMemories: trackMemories}); err != nil {
		return nil, err
	}
	gi := filepath.Join(dir, GitignoreName)
	if _, err := os.Stat(gi); errors.Is(err, os.ErrNotExist) {
		if err := writeFileAtomic(gi, gitignoreBytes(trackMemories)); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// readConfigIfExists reads config.json without applying the missing-file
// default, so callers can tell "absent" from "present with defaults".
func (s *Store) readConfigIfExists() (Config, bool, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, ConfigName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, false, nil
		}
		return Config{}, false, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, false, err
	}
	return c, true, nil
}

// writeFileAtomic writes data to path via a same-directory temp file, fsyncs
// both the file and the directory, and renames into place. A unique temp name
// (os.CreateTemp) lets concurrent writers — e.g. two inits racing on
// config.json — proceed without clobbering each other's temp file.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	// fsync the directory so the rename itself is durable across a crash.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func (s *Store) writeConfig(c Config) error {
	var o []kv
	o = addKV(o, "prefix", jsonStr(c.Prefix), true)
	o = addKV(o, "track_memories", jsonBool(c.TrackMemories), c.TrackMemories)
	data := []byte(renderObject(o, true, 0) + "\n")
	return writeFileAtomic(filepath.Join(s.Dir, ConfigName), data)
}

// Config reads config.json; a missing file falls back to the default prefix.
func (s *Store) Config() (Config, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, ConfigName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{Prefix: "bleat"}, nil
		}
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, err
	}
	if c.Prefix == "" {
		c.Prefix = "bleat"
	}
	return c, nil
}

// Path is the file holding id.
func (s *Store) Path(id string) string { return filepath.Join(s.Dir, id+".json") }

// Exists reports whether id already has a file.
func (s *Store) Exists(id string) bool {
	fi, err := os.Stat(s.Path(id))
	return err == nil && !fi.IsDir()
}

// Load reads one issue.
func (s *Store) Load(id string) (*Issue, error) {
	b, err := os.ReadFile(s.Path(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return nil, err
	}
	var i Issue
	if err := json.Unmarshal(b, &i); err != nil {
		return nil, fmt.Errorf("%s: %w", s.Path(id), err)
	}
	if i.ID == "" {
		i.ID = id
	}
	i.Normalize()
	return &i, nil
}

// Save writes one issue atomically (temp file + fsync + rename + dir fsync).
func (s *Store) Save(i *Issue) error {
	i.Normalize()
	if err := writeFileAtomic(s.Path(i.ID), StoredBytes(i)); err != nil {
		return err
	}
	s.Writes++
	return nil
}

// LoadAll reads every issue file, sorted by id. Full scan is deliberate: the
// spike measures whether a cache is needed at all. A file that vanishes between
// ReadDir and Load is skipped, not fatal.
func (s *Store) LoadAll() ([]*Issue, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	out := make([]*Issue, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || name == ConfigName || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		i, err := s.Load(strings.TrimSuffix(name, ".json"))
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue // vanished between ReadDir and Load
			}
			return nil, err
		}
		out = append(out, i)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

// Index loads the whole database and derives the read-time index. This is
// the ONE read path shared by the facade, the CLI, and (through the facade)
// MCP. One store, one source of truth: there is nothing to merge (the
// canonical local-vs-remote read model was retired with the nested issues
// repo, docs/ISSUES-REPO.md D6).
func (s *Store) Index() (*Index, error) {
	local, err := s.LoadAll()
	if err != nil {
		return nil, err
	}
	return NewIndex(local), nil
}

// NewID allocates <prefix>-<4 base36 chars>, reserving the id atomically with
// O_CREATE|O_EXCL so two concurrent creates cannot pick the same id, and
// retrying on collision.
func (s *Store) NewID(prefix string) (string, error) {
	for attempt := 0; attempt < 100; attempt++ {
		id := prefix + "-" + s.nextSuffix(4)
		path := s.Path(id)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		if err := f.Close(); err != nil {
			os.Remove(path)
			return "", err
		}
		return id, nil
	}
	return "", errors.New("could not allocate a unique issue id")
}

// SuggestID mints a candidate id in the store's shape WITHOUT reserving it
// on disk — for planning that must stay write-free (M7 pull adoption). The
// caller that later SAVES under this id must guard the collision itself
// (Exists), since Save overwrites.
func (s *Store) SuggestID(prefix string) string {
	return prefix + "-" + s.nextSuffix(4)
}

func (s *Store) nextSuffix(n int) string {
	if s.SuffixGen != nil {
		return s.SuffixGen(n)
	}
	return randomBase36(n)
}

const base36 = "0123456789abcdefghijklmnopqrstuvwxyz"

// randomBase36 draws uniform base36 digits, reject-sampling any byte >= 252
// (the largest multiple of 36 that fits in a byte) so low digits are not
// favoured by the modulo.
func randomBase36(n int) string {
	out := make([]byte, 0, n)
	buf := make([]byte, 1)
	const limit = 252 // 36 * 7
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		if int(buf[0]) >= limit {
			continue
		}
		out = append(out, base36[int(buf[0])%len(base36)])
	}
	return string(out)
}

// Claim takes ownership in ONE atomic write: assignee + status + started_at.
// started_at is refreshed to the claim time so a RE-CLAIM restarts the
// in-progress clock rather than preserving a stale earlier claim.
func (s *Store) Claim(i *Issue, actor string, now time.Time) error {
	if i.Assignee == "" && actor != "" {
		i.Assignee = actor
	}
	i.Status = StatusInProgress
	i.StartedAt = NewT(now)
	i.UpdatedAt = NewT(now)
	return s.Save(i)
}

// CloseIssue closes in one atomic write.
func (s *Store) CloseIssue(i *Issue, reason string, now time.Time) error {
	if strings.TrimSpace(reason) == "" {
		reason = "Closed"
	}
	i.Status = StatusClosed
	i.ClosedAt = NewT(now)
	i.CloseReason = reason
	i.UpdatedAt = NewT(now)
	return s.Save(i)
}

// Reopen returns an issue to the open state in one atomic write.
func (s *Store) Reopen(i *Issue, now time.Time) error {
	i.Status = StatusOpen
	i.ClosedAt = T{}
	i.CloseReason = ""
	i.UpdatedAt = NewT(now)
	return s.Save(i)
}
