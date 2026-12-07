// Package git provides the backend-neutral port for the git operations bleat
// needs, plus a stdlib os/exec adapter. It deliberately knows nothing about
// issues or storage: internal/store stays the git-free file-per-issue primitive.
//
// The contract and semantics decisions live in docs/GIT-SEAM.md.
package git

// Git is the port. An os/exec-backed adapter (ExecGit) implements it today; a
// go-git adapter can implement the same subset later without changing callers.
// No backend-specific type or output appears in any signature or error.
type Git interface {
	// Init creates a repo at dir (created if missing). branch is the initial
	// branch name; bare creates a bare repo.
	Init(dir string, bare bool, branch string) error

	// Clone clones url into dir (dir must not exist yet).
	Clone(url, dir string) error

	// CommitAll stages all changes and commits. It returns the new HEAD sha,
	// or "" with nil error when there was nothing to commit (idempotent).
	CommitAll(dir, message string, author Author) (sha string, err error)

	// CommitPaths stages ONLY paths (relative to dir) and commits. Issue
	// writes use []string{".issues/"} so unrelated files can never enter a
	// tracker commit. Same sha/no-op contract as CommitAll.
	CommitPaths(dir string, paths []string, message string, author Author) (sha string, err error)

	// Push pushes branch to remote (name or URL). A rejected non-fast-forward
	// update returns *Error with KindNonFastForward.
	Push(dir, remote, branch string) error

	// Fetch updates remote-tracking refs without touching the worktree.
	Fetch(dir, remote string) error

	// PullRebase fetches and rebases the current branch onto remote/branch.
	// A rebase conflict returns *Error KindConflict (rebase left in progress);
	// a dirty worktree returns KindDirty.
	PullRebase(dir, remote, branch string, author Author) error

	// AbortRebase aborts an in-progress rebase, restoring the pre-rebase HEAD.
	AbortRebase(dir string) error

	// Status reports worktree cleanliness and ahead/behind vs the configured
	// upstream (if any). It does NOT fetch: ahead/behind reflect the last
	// known remote-tracking refs.
	Status(dir string) (Status, error)

	// RevParse resolves ref to a full sha.
	RevParse(dir, ref string) (string, error)

	// CurrentBranch returns the branch name, or *Error KindDetachedHead.
	CurrentBranch(dir string) (string, error)
}

// Author is the commit identity, passed per-call so the adapter never depends
// on ambient git config. The source of this value is an open decision in
// docs/GIT-SEAM.md; the port stays agnostic.
type Author struct {
	Name  string
	Email string
}

// Status is a neutral snapshot of a working tree.
type Status struct {
	Clean       bool     // no porcelain entries at all (tracked or untracked)
	Entries     []string // porcelain v1 entries: "XY path" (renames: "XY old -> new")
	Branch      string   // empty when detached
	Detached    bool
	HasUpstream bool
	Ahead       int // commits HEAD has that upstream lacks (last-known refs)
	Behind      int // commits upstream has that HEAD lacks (last-known refs)
}
