package bleat

import (
	"os"
	"path/filepath"

	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// InitCanonical creates (or reuses) a canonical-managed store. It initializes
// .issues/ as usual, then — when dir sits inside a git repo — assigns a
// repo_id, materializes the canonical clone under ~/.bleat/stores/<repo-id>,
// and registers repo-id -> {path, remote} in the central registry. Non-git
// directories remain file-only. Idempotent on re-init: an existing repo_id is
// never regenerated, an existing clone/entry is never overwritten.
//
// This is the canonical-mode constructor; it is NOT wired into `bleat init`
// until the P4 opt-in cutover.
func InitCanonical(dir, prefix string, trackMemories bool) (*Store, error) {
	s, err := store.InitWith(dir, prefix, trackMemories)
	if err != nil {
		return nil, err
	}
	st := &Store{s: s}
	return st, st.setupCanonical(dir)
}

// setupCanonical wires canonical mode when dir sits inside a git repo.
func (s *Store) setupCanonical(dir string) error {
	repo := filepath.Dir(dir)
	if !git.IsRepo(repo) {
		return nil // file-only
	}
	repoID, err := s.s.EnsureRepoID()
	if err != nil {
		return err
	}

	registryPath, err := store.RegistryPath()
	if err != nil {
		return err
	}
	cloneRoot := filepath.Join(filepath.Dir(registryPath), "stores", repoID)
	if err := materializeClone(repo, cloneRoot); err != nil {
		return err
	}

	reg, err := store.LoadRegistry()
	if err != nil {
		return err
	}
	if _, exists := reg.Repos[repoID]; !exists {
		reg.Repos[repoID] = store.RepoEntry{Path: cloneRoot, Remote: git.RemoteURL(repo, "origin")}
		if err := reg.Save(); err != nil {
			return err
		}
	}

	// The repo_id travels with the repo: commit the config locally.
	return Commit(dir, "bleat: init")
}

// materializeClone creates the canonical clone at cloneRoot if it does not
// exist (cloning origin when possible, else a fresh git init), ensures the
// canonical .issues/ directory exists, and copies the dev repo's git identity
// into it so commit-on-write there has an author.
func materializeClone(repo, cloneRoot string) error {
	if _, err := os.Stat(cloneRoot); os.IsNotExist(err) {
		g := git.ExecGit{}
		if url := git.RemoteURL(repo, "origin"); url == "" || g.Clone(url, cloneRoot) != nil {
			if err := g.Init(cloneRoot, false, "main"); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Join(cloneRoot, store.DirName), 0o755); err != nil {
		return err
	}
	return inheritIdentity(repo, cloneRoot)
}

// inheritIdentity copies user.name/user.email from the dev repo to the
// canonical clone, so commits there carry the same author identity.
func inheritIdentity(from, to string) error {
	for _, key := range []string{"user.name", "user.email"} {
		v, err := git.ConfigGet(from, key)
		if err != nil {
			return err
		}
		if v == "" {
			continue
		}
		if err := git.ConfigSetLocal(to, key, v); err != nil {
			return err
		}
	}
	return nil
}
