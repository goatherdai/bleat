package store

import (
	"errors"
	"os"
	"path/filepath"
)

// EnsureRepoID returns the store's repo_id, generating and persisting one when
// absent. Empty repo_id means file-only; setting it is the gate into canonical
// mode. Idempotent: a re-init never regenerates an existing id.
func (s *Store) EnsureRepoID() (string, error) {
	cfg, err := s.Config()
	if err != nil {
		return "", err
	}
	if cfg.RepoID != "" {
		return cfg.RepoID, nil
	}
	cfg.RepoID = NewUUID()
	if err := s.writeConfig(cfg); err != nil {
		return "", err
	}
	return cfg.RepoID, nil
}

// WriteStore returns the store writes should target: the canonical store when
// this store is canonical-managed, else s itself. Reads stay local (Index
// merges); writes go here so a canonical-managed store never dirties its local
// checkout.
func (s *Store) WriteStore() (*Store, error) {
	canon, managed, err := s.Canonical()
	if err != nil {
		return nil, err
	}
	if !managed {
		return s, nil
	}
	return canon, nil
}

// Canonical resolves the canonical store for s: if s carries a repo_id and the
// central registry has an entry for it, it returns the canonical store (rooted
// at <entry.Path>/.issues) and true. File-only stores (no repo_id) or an
// unregistered repo_id return false, never an error — that is the safe
// file-only fallback.
func (s *Store) Canonical() (*Store, bool, error) {
	cfg, err := s.Config()
	if err != nil {
		return nil, false, err
	}
	if cfg.RepoID == "" {
		return nil, false, nil
	}
	reg, err := LoadRegistry()
	if err != nil {
		return nil, false, err
	}
	entry, ok := reg.Repos[cfg.RepoID]
	if !ok {
		return nil, false, nil
	}
	return &Store{Dir: filepath.Join(entry.Path, DirName)}, true, nil
}

// Index loads the whole database and derives the read-time index, merging the
// canonical store when this store is canonical-managed. File-only stores return
// a plain index (no location/needs_sync provenance). This is the ONE read path
// shared by the facade, the CLI, and (through the facade) MCP.
func (s *Store) Index() (*Index, error) {
	local, err := s.LoadAll()
	if err != nil {
		return nil, err
	}
	canon, managed, err := s.Canonical()
	if err != nil {
		return nil, err
	}
	if !managed {
		return NewIndex(local), nil
	}
	canonAll, err := canon.LoadAllOrEmpty()
	if err != nil {
		return nil, err
	}
	return NewMergedIndex(local, canonAll), nil
}

// LoadAllOrEmpty is LoadAll, but a missing directory is treated as an empty
// store (useful for a canonical store not yet materialized on this machine).
func (s *Store) LoadAllOrEmpty() ([]*Issue, error) {
	issues, err := s.LoadAll()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return issues, nil
}
