package git

import (
	"os"
	"path/filepath"
	"strings"
)

// This file holds the nested-issues-repo operations (docs/ISSUES-REPO.md):
// exec-backed, backend-neutral helpers in the IsRepo/RemoteURL style. They
// are package functions, not Git-port methods: they run only in init/doctor/
// where — single-shot edge operations, not the lock-held write path the port
// and its fakes exist for.

// CloneSeparate clones url into dir while keeping the git dir at gitDir
// (`git clone --separate-git-dir`), so the issues repo survives `git clean
// -fdx` and code-repo checkouts. dir must be absent or empty.
func CloneSeparate(url, dir, gitDir string) error {
	if err := os.MkdirAll(filepath.Dir(gitDir), 0o755); err != nil {
		return err
	}
	// No --initial-branch here: clone rejects it, and a non-empty remote's
	// HEAD wins anyway. An empty remote can still default to a non-main
	// unborn branch; InitNested renames that via RenameBranch.
	_, err := ExecGit{}.run("", "clone", "clone", "--separate-git-dir="+gitDir, url, dir)
	return err
}

// RenameBranch renames the current branch (works on an unborn HEAD: the
// symbolic ref moves, no commit needed).
func RenameBranch(dir, name string) error {
	_, err := ExecGit{}.run(dir, "branch", "branch", "-m", name)
	return err
}

// InitSeparate lays out a NEW issues repo whose git dir lives at gitDir with
// its working tree at dir — the manual equivalent of clone --separate-git-dir
// for when the remote is unreachable (D4 offline fallback): git init has no
// --separate-git-dir, so bare-init the git dir, un-bare it, point it at the
// worktree, and write the gitfile. dir must exist or be creatable-empty.
func InitSeparate(gitDir, dir string) error {
	g := ExecGit{}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := g.Init(gitDir, true, "main"); err != nil {
		return err
	}
	if err := ConfigSetLocal(gitDir, "core.bare", "false"); err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := ConfigSetLocal(gitDir, "core.worktree", abs); err != nil {
		return err
	}
	return writeGitfile(dir, gitDir)
}

// writeGitfile points dir's .git at gitDir (the same gitfile layout
// clone --separate-git-dir produces).
func writeGitfile(dir, gitDir string) error {
	abs, err := filepath.Abs(gitDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+abs+"\n"), 0o644)
}

// GitfileTarget returns the git dir dir's .git gitfile names, or "" when dir
// is not a separate-git-dir worktree (no .git file or a real .git directory).
func GitfileTarget(dir string) string {
	path := filepath.Join(dir, ".git")
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	const p = "gitdir: "
	if strings.HasPrefix(line, p) {
		// git writes forward slashes even on windows; Clean normalizes the
		// spelling so callers can compare against filepath.Join paths.
		return filepath.Clean(strings.TrimSpace(strings.TrimPrefix(line, p)))
	}
	return ""
}

// MainWorktree returns the absolute path of the main worktree of the git repo
// containing dir: `git rev-parse --git-common-dir` prints an absolute path in
// a linked worktree and a cwd-relative one (".git", "../.git") in the main
// worktree, so relative output resolves against dir; the main worktree is the
// common dir's parent. "" outside any git repo. Nested discovery and init use
// it so issues resolve branch-independently to the single shared store (D5).
func MainWorktree(dir string) string {
	out, err := ExecGit{}.run(dir, "rev-parse", "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	c := strings.TrimSpace(out)
	if c == "" {
		return ""
	}
	if !filepath.IsAbs(c) {
		c = filepath.Join(dir, c)
	}
	c, err = filepath.Abs(c)
	if err != nil {
		return ""
	}
	main := filepath.Dir(c)
	if fi, err := os.Stat(main); err != nil || !fi.IsDir() {
		return ""
	}
	return main
}

// HardReset restores a worktree to its committed state (`git reset --hard`).
// Nested init uses it after rewriting the gitfile to recover a checkout wiped
// by `git clean -fdx`: the git dir under ~/.bleat/stores still holds the
// commits, so tracked files come straight back.
func HardReset(dir string) error {
	_, err := ExecGit{}.run(dir, "reset", "reset", "--hard")
	return err
}

// CheckIgnored reports whether path (relative to repo) is ignored by repo's
// gitignore rules (`git check-ignore`). Trailing-slash patterns match only
// real directories, so callers pass an existing path.
func CheckIgnored(repo, path string) bool {
	_, err := ExecGit{}.run(repo, "check-ignore", "check-ignore", "-q", path)
	return err == nil
}

// Tracked lists the files git tracks under path (relative to repo), or nil
// when none or repo is not a git repo. Legacy mode detection uses it: a code
// repo that still tracks .issues/ files is the in-repo legacy store (N4).
func Tracked(repo, path string) []string {
	out, err := ExecGit{}.run(repo, "ls-files", "ls-files", "--", path)
	if err != nil {
		return nil
	}
	var files []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files
}

// RemoteAdd records name -> url in dir's config.
func RemoteAdd(dir, name, url string) error {
	_, err := ExecGit{}.run(dir, "remote", "remote", "add", name, url)
	return err
}

// DirtyPaths reports whether any of paths (relative to dir) have uncommitted
// changes (staged, unstaged or untracked). Nested init uses it to commit the
// pointer and .gitignore it wrote, and only those.
func DirtyPaths(dir string, paths []string) bool {
	args := append([]string{"status", "--porcelain", "--"}, paths...)
	out, err := ExecGit{}.run(dir, "status", args...)
	return err == nil && strings.TrimSpace(out) != ""
}

// IsOwnRepo reports whether dir is the ROOT of its own git repository
// (rev-parse --show-toplevel from dir resolves to dir itself) — the nested
// checkout shape. A store that merely sits INSIDE a bigger repo (the removed
// legacy in-repo layout) or outside any repo is not its own.
func IsOwnRepo(dir string) bool {
	out, err := ExecGit{}.run(dir, "rev-parse", "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	top := strings.TrimSpace(out)
	if top == "" {
		return false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	// git prints a canonical (symlink-resolved) path; compare both spellings.
	// On windows git prints forward slashes while filepath uses backslashes,
	// so equality is separator-insensitive.
	if pathEqual(top, abs) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && pathEqual(top, resolved) {
		return true
	}
	return false
}

// pathEqual compares two absolute paths ignoring the separator spelling:
// git prints forward slashes on every platform, while filepath.Join spells
// backslashes on windows. Clean+ToSlash makes both sides canonical.
func pathEqual(a, b string) bool {
	return filepath.Clean(filepath.ToSlash(a)) == filepath.Clean(filepath.ToSlash(b))
}
