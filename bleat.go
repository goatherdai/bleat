// Package bleat is the curated public facade over bleat's git-native issue
// store. It exists so external consumers — the yaah harness today, a future
// native MCP server, or any Go program — can embed the core as a library
// without reaching into internal/.
//
// The packaging rule is a CURATED WRAPPER, not wholesale promotion. internal/
// stays private: this package re-exports the data types as aliases (one schema,
// one definition) and forwards a hand-picked set of operations as methods on
// Store. The forwarded FUNCTIONS are curated; the aliased types, however,
// promote their entire exported field and method set, which is a permanent
// additive-only public contract (see docs/DESIGN.md). The facade is
// stdlib-only: its sole non-stdlib import is internal/store itself, so an
// embedding consumer inherits zero third-party dependencies.
//
// The typical lifecycle (discover or init, create, claim, close) is shown as
// a compile-checked Example in facade_test.go.
//
// Verb-level composition that once lived only in internal/cli now lives
// here too: Create/Update (the CLI's defaults and validation policy),
// AddDep/RemoveDep achieved-semantics, filter defaults, the ready/search
// default-limit policy, Where assembly, the shared --deps parse step
// (DepSpec/ParseDepSpec) and the close/reopen gather (StateChangeIssues).
// The MCP server (internal/mcp) consumes exactly this composed surface;
// the facade stays stdlib-only. docs/DESIGN.md carries the full inventory.
package bleat

import (
	"sync"

	"github.com/goatherdai/bleat/internal/store"
)

// Store wraps the file-per-issue database. The field is unexported so callers
// hold the facade, never the concrete store, keeping internal/ an
// implementation detail. It is SAFE FOR CONCURRENT USE: mu serializes whole
// operations (see concurrency.go for the full contract).
type Store struct {
	mu sync.RWMutex
	s  *store.Store
}

// Discover locates an existing store: BLEAT_DIR names it directly, otherwise
// walk up from start; when the walk finds nothing, a linked worktree resolves
// to its MAIN worktree's .issues/ (nested mode keeps one shared store,
// branch-independent). It returns ErrNotInitialized when no store is found.
func Discover(start string) (*Store, error) {
	s, err := Resolve(start)
	if err != nil {
		return nil, err
	}
	return &Store{s: s}, nil
}

// DefaultDir is where Init creates a database when no directory is given.
func DefaultDir(start string) string { return store.DefaultDir(start) }

// Init creates or reuses a database directory with default options.
func Init(dir, prefix string) (*Store, error) {
	s, err := store.Init(dir, prefix)
	if err != nil {
		return nil, err
	}
	return &Store{s: s}, nil
}

// InitWith creates or reuses a database, optionally tracking memories in git.
// Memory tracking can only be opted IN for an existing store, never turned
// off: a re-init with trackMemories=false preserves an existing opt-in.
func InitWith(dir, prefix string, trackMemories bool) (*Store, error) {
	s, err := store.InitWith(dir, prefix, trackMemories)
	if err != nil {
		return nil, err
	}
	return &Store{s: s}, nil
}

// Dir is the .issues directory backing the store.
func (s *Store) Dir() string { return s.s.Dir }

// NewIndex derives the read-time index from a set of issues. It mirrors the
// store constructor, so a caller already holding loaded issues avoids a
// re-scan; the returned *Index carries Ready/Blocked/List/Search/ComputeStats.
func NewIndex(issues []*Issue) *Index { return store.NewIndex(issues) }

// Index loads every issue and returns the read-time index used for ready,
// blocked, list, search and stats derivation. A canonical-managed store (with
// a repo_id + registry entry) merges the canonical clone with provenance
// (location/needs_sync); file-only stores return a plain index.
func (s *Store) Index() (*Index, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.index()
}

// Ready returns open, unblocked issues in the default (priority, then age)
// sort. It is UNCAPPED (the CLI's ready defaults to 100 rows; this does not).
// Each call rescans the store via Index; reuse Index for repeated queries.
func (s *Store) Ready() ([]*Issue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ix, err := s.index()
	if err != nil {
		return nil, err
	}
	return ix.Ready(), nil
}

// Blocked returns open issues that still have at least one open blocker.
// It is UNCAPPED and rescans the store via Index on every call; reuse Index
// for repeated queries.
func (s *Store) Blocked() ([]*Issue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ix, err := s.index()
	if err != nil {
		return nil, err
	}
	return ix.Blocked(), nil
}

// List applies f to every issue, then sorts and truncates per the filter
// (f.Limit is the only cap; 0 means all). It rescans the store via Index on
// every call; reuse Index for repeated queries.
func (s *Store) List(f Filter) ([]*Issue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ix, err := s.index()
	if err != nil {
		return nil, err
	}
	return ix.List(f), nil
}

// Search matches query against issue titles and ids (never descriptions),
// applies f, then sorts and truncates to limit (0 means no cap — unlike the
// CLI's search default of 50 rows, nothing is capped unless the caller asks).
// It rescans the store via Index on every call; reuse Index for repeated
// queries.
func (s *Store) Search(query string, f Filter, limit int) ([]*Issue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ix, err := s.index()
	if err != nil {
		return nil, err
	}
	return ix.Search(query, f, limit), nil
}

// Stats derives the UNCAPPED summary counts for the whole store. It rescans
// via Index on every call; reuse Index for repeated queries.
func (s *Store) Stats() (Stats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ix, err := s.index()
	if err != nil {
		return Stats{}, err
	}
	return ix.ComputeStats(), nil
}
