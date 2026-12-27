package bleat

import "github.com/goatherdai/bleat/internal/git"

// seamGit is the git backend used by the facade's git-aware operations. It is
// a package-level seam so tests can swap in a fake; production uses ExecGit
// (stdlib os/exec), preserving the facade's zero-dep guarantee.
var seamGit git.Git = git.ExecGit{}

// commitWrite commits the .issues/ directory after a successful facade write.
// Owner decisions (docs/GIT-SEAM.md): ONE commit per user mutation (never
// per internal file write), stage ONLY .issues/ via CommitPaths, and take the
// author from git config at the edge (ErrNoIdentity surfaces when unset).
//
// A store outside a git working tree skips the commit: that is file-only mode.
// Called while the facade lock is held, so a commit cannot race an issue write.
func (s *Store) commitWrite(message string) error {
	ws, err := s.writeStore()
	if err != nil {
		return err
	}
	return Commit(ws.Dir, message)
}

// Commit commits .issues/ once, for both the facade and the CLI (which uses
// internal/store directly). A store outside a git working tree is file-only
// and skips the commit.
func Commit(dir, message string) error {
	return CommitPaths(dir, []string{"."}, message)
}

// CommitPaths stages ONLY paths (relative to dir) and commits once — nested
// init's code-repo side (pointer + .gitignore) and any future scoped commit
// use it so unrelated files can never enter a bleat commit. A dir outside a
// git working tree skips the commit (file-only).
func CommitPaths(dir string, paths []string, message string) error {
	if !git.IsRepo(dir) {
		return nil
	}
	author, err := git.LoadAuthor(dir)
	if err != nil {
		return err
	}
	_, err = seamGit.CommitPaths(dir, paths, message, author)
	return err
}

// Sync is the package-level git sync operation used by both the CLI and the
// facade. Callers that mutate issues must serialize it with the facade lock
// (Store.Sync does); the CLI is single-threaded.
func Sync(dir, direction, remote string, dryRun bool) (SyncResult, error) {
	return git.Sync(seamGit, dir, direction, remote, dryRun)
}

// Sync is the facade form: it runs the whole push/pull under the same RWMutex
// as issue writes and commits, so a sync cannot race a mutation. In canonical
// mode it targets the canonical clone (the write store), not the local checkout.
func (s *Store) Sync(direction, remote string, dryRun bool) (SyncResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, err := s.writeStore()
	if err != nil {
		return SyncResult{}, err
	}
	return Sync(ws.Dir, direction, remote, dryRun)
}
