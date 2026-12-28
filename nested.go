package bleat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// Nested mode (docs/ISSUES-REPO.md, epic bleat-me5n N0): .issues/ is a
// checkout of its OWN git repository, materialized with a separate git dir
// under ~/.bleat/stores/<hash>/git, named by the committed code-repo pointer
// .issues.json = {"remote": "<url>"}. The code repo never tracks issue files
// and its git history stops carrying issue churn. This file is the git-aware
// orchestration; internal/store/pointer.go holds the git-free primitives.

// StoreMode names how a discovered store relates to its code repo.
type StoreMode string

const (
	// ModeNested: a pointer names the issues repo; .issues/ is its checkout.
	ModeNested StoreMode = "nested"
	// ModeLegacy: the code repo still tracks .issues/ files in-repo (mode
	// removed in N4; converting to nested is the N3 migration).
	ModeLegacy StoreMode = "legacy"
	// ModeFileOnly: plain directory store, no git involvement.
	ModeFileOnly StoreMode = "file-only"
)

// NormalizeRemote canonicalizes an issues-repo URL so the store hash and the
// origin-match doctor check are stable across spellings of the same remote.
func NormalizeRemote(url string) string {
	u := strings.TrimSpace(url)
	u = strings.TrimSuffix(u, "/")
	u = strings.TrimSuffix(u, ".git")
	return u
}

// nestedHash derives the per-checkout git dir name: the first 16 hex chars of
// sha256(normalized remote + abs main worktree). Stable for one checkout,
// independent between two clones of the same code repo, so two clones never
// share a HEAD or index (docs/ISSUES-REPO.md topology).
func nestedHash(remote, mainWorktree string) string {
	abs, err := filepath.Abs(mainWorktree)
	if err != nil {
		abs = mainWorktree
	}
	sum := sha256.Sum256([]byte(NormalizeRemote(remote) + "\x00" + abs))
	return hex.EncodeToString(sum[:])[:16]
}

// nestedGitDir is where the issues repo's git dir lives for the checkout of
// repoRoot whose issues remote is remote.
func nestedGitDir(repoRoot, remote string) (string, error) {
	root, err := store.StoresRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, nestedHash(remote, repoRoot), "git"), nil
}

// DetectMode classifies a discovered store: the nearest ancestor carrying a
// pointer switches nested mode (the pointer IS the mode switch, D2); failing
// that, a code repo that still tracks .issues/ files is legacy; anything
// else is file-only. repoRoot is the pointer's directory when nested, else
// the empty string.
func DetectMode(storeDir string) (StoreMode, string) {
	for dir := storeDir; ; dir = filepath.Dir(dir) {
		if store.PointerExists(dir) {
			if p, err := store.ReadPointer(dir); err == nil && p.Remote != "" {
				return ModeNested, dir
			}
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	parent := filepath.Dir(storeDir)
	if len(git.Tracked(parent, store.DirName)) > 0 {
		return ModeLegacy, ""
	}
	return ModeFileOnly, ""
}

// Resolve discovers the store directory with nested fallbacks: BLEAT_DIR and
// the walk-up behave as always; when no .issues/ sits on the path, a linked
// worktree resolves to its MAIN worktree's .issues/ (the single shared
// store, branch-independent — D5). It returns *store.Store for the CLI (which
// is git-aware); the facade's Discover wraps it into a *Store.
func Resolve(start string) (*store.Store, error) {
	if strings.TrimSpace(os.Getenv("BLEAT_DIR")) != "" {
		return store.Discover(start) // BLEAT_DIR names the store directly, fallbacks off
	}
	s, err := store.Discover(start)
	if err == nil {
		return s, nil
	}
	if !errors.Is(err, store.ErrNotInitialized) {
		return nil, err
	}
	if main := git.MainWorktree(start); main != "" {
		cand := filepath.Join(main, store.DirName)
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
			return &store.Store{Dir: cand}, nil
		}
	}
	// A pointer with no checkout stays "not initialized": every verb then
	// exits 3 with the init hint, and `bleat init` materializes it (D4).
	return nil, store.ErrNotInitialized
}

// cloneSeparateFn is a seam for tests: the offline-fallback branch is
// exercised by injecting a network error, never live DNS.
var cloneSeparateFn = git.CloneSeparate

// nestedGit is the one-shot exec adapter for init/doctor/where edge ops.
var nestedGit = git.ExecGit{}

// materializeNested brings the issues repo checkout at issuesDir into being
// using gitDir as its git dir. Three paths: already materialized (idempotent
// no-op); git dir present but worktree wiped (gitfile rewrite + reset --hard
// recovery, e.g. after `git clean -fdx`); fresh clone — falling back to a
// local init + origin ONLY when the remote is unreachable (KindNetwork), so
// a typo'd or unauthorized URL errors instead of silently forking nothing.
func materializeNested(issuesDir, gitDir, remote string) error {
	if target := git.GitfileTarget(issuesDir); target != "" {
		if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
			return fmt.Errorf(".issues/ points at a missing git dir (%s): the issues repo's history is gone; remove .issues/ and run 'bleat init' to re-clone", target)
		}
		return nil // materialized; doctor verifies origin and branch
	}
	if fi, err := os.Stat(gitDir); err == nil && fi.IsDir() {
		// Recovery: the git dir survived the wipe; rebuild the worktree.
		if err := git.InitSeparate(gitDir, issuesDir); err != nil {
			return err
		}
		if _, err := nestedGit.RevParse(issuesDir, "HEAD"); err == nil {
			return git.HardReset(issuesDir)
		}
		return nil // unborn HEAD (fresh offline repo): nothing to restore
	}
	if fi, err := os.Stat(issuesDir); err == nil && fi.IsDir() && !issuesDirEmpty(issuesDir) {
		return fmt.Errorf(".issues/ already holds a store; converting it to the nested issues repo is the N3 migration (bleat-hwg5), not init")
	}
	if err := cloneSeparateFn(remote, issuesDir, gitDir); err != nil {
		var ge *git.Error
		if errors.As(err, &ge) && ge.Kind == git.KindNetwork {
			// D4 offline start: git init + origin; the first sync --push
			// publishes. Any other failure (auth, not-found) errors out.
			if err := git.InitSeparate(gitDir, issuesDir); err != nil {
				return err
			}
			return git.RemoteAdd(issuesDir, "origin", remote)
		}
		return err
	}
	return nil
}

// issuesDirEmpty reports whether dir holds nothing but a .git marker; a
// dangling checkout skeleton does not block a re-materialization.
func issuesDirEmpty(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != ".git" {
			return false
		}
	}
	return true
}

// ensureMainBranch renames an unborn HEAD to main so a fresh empty-repo clone
// lands on the branch sync and doctor expect. A repo with commits keeps the
// remote's branch (doctor warns when it is not main).
func ensureMainBranch(issuesDir string) {
	branch, err := nestedGit.CurrentBranch(issuesDir)
	if err != nil || branch == "main" {
		return
	}
	if _, rerr := nestedGit.RevParse(issuesDir, "HEAD"); rerr == nil {
		return
	}
	_ = git.RenameBranch(issuesDir, "main")
}

// InitNested materializes (or verifies) the nested issues repo for the code
// repo containing cwd. With remote set it is `bleat init --remote <url>`:
// write the pointer, ignore .issues/ in the code repo, clone. Without remote
// an existing pointer governs: `bleat init` restores a missing checkout from
// the pointer's remote (or its surviving git dir after a clean -fdx). It is
// idempotent: re-init never re-clones a healthy checkout and never
// overwrites a pointer with a conflicting remote (D3: the URL is identity).
func InitNested(cwd, remote, prefix string, trackMemories bool) (*Store, error) {
	repoRoot := git.MainWorktree(cwd)
	if repoRoot == "" {
		return nil, fmt.Errorf("nested init requires a git repository: the pointer %s lives at the code repo root", store.PointerName)
	}
	pointer, perr := store.ReadPointer(repoRoot)
	switch {
	case perr == nil:
		if remote != "" && NormalizeRemote(remote) != NormalizeRemote(pointer.Remote) {
			return nil, fmt.Errorf("pointer %s already names remote %q; --remote %q conflicts — edit %s to change the issues repo",
				store.PointerName, pointer.Remote, remote, store.PointerName)
		}
		remote = pointer.Remote
	case errors.Is(perr, os.ErrNotExist):
		if remote == "" {
			return nil, fmt.Errorf("no %s pointer at %s: run init --remote <url> first", store.PointerName, repoRoot)
		}
	default:
		return nil, perr // malformed pointer: doctor names the file; init refuses
	}

	issuesDir := filepath.Join(repoRoot, store.DirName)
	gitDir, err := nestedGitDir(repoRoot, remote)
	if err != nil {
		return nil, err
	}
	if err := materializeNested(issuesDir, gitDir, remote); err != nil {
		return nil, err
	}
	ensureMainBranch(issuesDir)
	if err := inheritIdentity(repoRoot, issuesDir); err != nil {
		return nil, err
	}

	s, err := store.InitWith(issuesDir, prefix, trackMemories)
	if err != nil {
		return nil, err
	}
	// D7: the issues repo carries a generated README (what it is, the
	// format, how to bootstrap). Written only when absent — never over a
	// hand-tuned one — and it rides the init commit.
	readme := filepath.Join(issuesDir, "README.md")
	if _, err := os.Stat(readme); os.IsNotExist(err) {
		cfg, err := s.Config()
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(readme, store.IssuesREADME(cfg.Prefix), 0o644); err != nil {
			return nil, err
		}
	}
	st := &Store{s: s}
	if err := Commit(issuesDir, "bleat: init"); err != nil {
		return nil, err
	}

	// Code-repo side: pointer + ignore line, committed scoped so the code
	// worktree stays clean (bf4z D5). Nothing to commit when already there.
	freshPointer := errors.Is(perr, os.ErrNotExist)
	if freshPointer {
		if err := store.WritePointer(repoRoot, &store.Pointer{Remote: remote}); err != nil {
			return nil, err
		}
	}
	if _, err := store.EnsureGitignoreLine(repoRoot, store.DirName+"/"); err != nil {
		return nil, err
	}
	if git.DirtyPaths(repoRoot, []string{store.PointerName, ".gitignore"}) {
		if err := CommitPaths(repoRoot, []string{store.PointerName, ".gitignore"}, "bleat: init nested issues repo"); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// inheritIdentity copies user.name/user.email from the code repo into the
// issues repo (local config), so commit-on-write there carries the same
// author identity.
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

// LegacyCheck is the single doctor finding for a legacy in-repo store (the
// mode N4 removed): it FAILS loudly with the migration pointer so an
// unmigrated repo sees a clear signal instead of silently uncommitted issue
// writes.
func LegacyCheck() store.Check {
	return store.Check{
		Name:    "legacy_store",
		Status:  store.CheckFail,
		Details: "the in-repo .issues mode is removed: the code repo still tracks .issues/ — migrate to the nested issues repo (docs/ISSUES-REPO.md, Migration)",
	}
}

// NestedChecks runs the doctor checks for a nested-mode store (the plain
// store doctor runs first; these are appended). Pointer, ignore line,
// checkout, origin and a detached HEAD fail; a non-main branch, no upstream
// or a behind count warn. Ahead/behind come from the last-known tracking
// refs, like `sync --dry-run` (no fetch here).
func NestedChecks(storeDir string) ([]store.Check, error) {
	mode, repoRoot := DetectMode(storeDir)
	if mode != ModeNested {
		return nil, nil
	}
	var checks []store.Check
	add := func(name, status, details string) {
		checks = append(checks, store.Check{Name: name, Status: status, Details: details})
	}

	pointer, perr := store.ReadPointer(repoRoot)
	switch {
	case perr != nil:
		add("nested_pointer", store.CheckFail, store.PointerName+": "+perr.Error())
	case pointer.Remote == "":
		add("nested_pointer", store.CheckFail, store.PointerName+" has an empty remote")
	default:
		add("nested_pointer", store.CheckOK, "remote "+pointer.Remote)
	}

	if git.CheckIgnored(repoRoot, store.DirName) {
		add("nested_ignore", store.CheckOK, ".issues/ is gitignored in the code repo")
	} else {
		add("nested_ignore", store.CheckFail, ".issues/ is NOT gitignored in the code repo; add '"+store.DirName+"/' to .gitignore")
	}

	gitdir := git.GitfileTarget(storeDir)
	switch {
	case gitdir == "":
		add("nested_checkout", store.CheckFail, ".issues/ is not a separate-git-dir checkout; run 'bleat init' to materialize")
	default:
		if fi, err := os.Stat(gitdir); err != nil || !fi.IsDir() {
			add("nested_checkout", store.CheckFail, "issues git dir is missing: "+gitdir)
		} else {
			add("nested_checkout", store.CheckOK, "materialized (git dir "+gitdir+")")
		}
	}

	if perr == nil && pointer.Remote != "" {
		if origin := git.RemoteURL(storeDir, "origin"); origin == "" {
			add("nested_origin", store.CheckFail, "issues repo has no origin remote")
		} else if NormalizeRemote(origin) != NormalizeRemote(pointer.Remote) {
			add("nested_origin", store.CheckFail, fmt.Sprintf("origin %q does not match pointer %q", origin, pointer.Remote))
		} else {
			add("nested_origin", store.CheckOK, "origin matches the pointer")
		}
	}

	if git.IsRepo(storeDir) {
		if branch, err := nestedGit.CurrentBranch(storeDir); err != nil {
			add("nested_branch", store.CheckFail, "detached HEAD; sync needs a branch")
		} else if branch == "main" {
			add("nested_branch", store.CheckOK, "on main")
		} else {
			add("nested_branch", store.CheckWarn, "on branch "+branch+" (nested issues repos use main)")
		}
		if st, err := nestedGit.Status(storeDir); err == nil {
			switch {
			case !st.HasUpstream:
				add("nested_sync", store.CheckWarn, "no upstream; run 'bleat sync --push' to publish")
			case st.Behind > 0:
				add("nested_sync", store.CheckWarn, fmt.Sprintf("behind by %d (ahead %d); run 'bleat sync --pull'", st.Behind, st.Ahead))
			default:
				add("nested_sync", store.CheckOK, fmt.Sprintf("ahead %d, behind %d", st.Ahead, st.Behind))
			}
		}
	}
	return checks, nil
}
