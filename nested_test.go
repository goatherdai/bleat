package bleat

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// seedIssuesRemote creates a bare issues-repo remote holding one committed
// config.json, and returns its URL. This is what a fresh `bleat init
// --remote` clones from.
func seedIssuesRemote(t *testing.T, root string) string {
	t.Helper()
	remote := filepath.Join(root, "issues-remote.git")
	if out, err := exec.Command("git", "init", "--bare", "-q", "--initial-branch=main", remote).CombinedOutput(); err != nil {
		t.Fatalf("git init bare: %v %s", err, out)
	}
	seed := filepath.Join(root, "seed")
	g := git.ExecGit{}
	if err := g.Clone(remote, seed); err != nil {
		t.Fatalf("clone seed: %v", err)
	}
	cfgPath := filepath.Join(seed, "config.json")
	if err := os.WriteFile(cfgPath, []byte("{\"prefix\":\"bt\",\"track_memories\":false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CommitAll(seed, "seed config", git.Author{Name: "Seed", Email: "seed@example.invalid"}); err != nil {
		t.Fatalf("seed commit: %v", err)
	}
	if err := g.Push(seed, "origin", "main"); err != nil {
		t.Fatalf("seed push: %v", err)
	}
	return "file://" + remote
}

func TestNormalizeRemote(t *testing.T) {
	for in, want := range map[string]string{
		"  https://x/y.git ": "https://x/y",
		"git@x:y/z.git/":     "git@x:y/z",
		"file:///a/b/":       "file:///a/b",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPointerRoundTrip(t *testing.T) {
	root := t.TempDir()
	if _, err := store.ReadPointer(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing pointer err = %v, want os.ErrNotExist", err)
	}
	if err := store.WritePointer(root, &store.Pointer{Remote: "https://x/y.git"}); err != nil {
		t.Fatal(err)
	}
	p, err := store.ReadPointer(root)
	if err != nil || p.Remote != "https://x/y.git" {
		t.Fatalf("read back = %+v, %v", p, err)
	}
	if err := os.WriteFile(filepath.Join(root, store.PointerName), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadPointer(root); err == nil {
		t.Fatal("malformed pointer should error")
	}
	if !store.PointerExists(root) {
		t.Fatal("PointerExists after malformed write")
	}
}

func TestEnsureGitignoreLine(t *testing.T) {
	root := t.TempDir()
	if changed, err := store.EnsureGitignoreLine(root, ".issues/"); err != nil || !changed {
		t.Fatalf("first add = %v, %v", changed, err)
	}
	if changed, err := store.EnsureGitignoreLine(root, ".issues/"); err != nil || changed {
		t.Fatalf("idempotent add = %v, %v", changed, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, ".gitignore"))
	if !strings.Contains(string(data), ".issues/") {
		t.Fatalf("gitignore = %q", data)
	}
	// A pre-existing .gitignore keeps its lines and gains the new one at the end.
	pre := filepath.Join(t.TempDir(), "pre")
	if err := os.MkdirAll(pre, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pre, ".gitignore"), []byte("/build\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := store.EnsureGitignoreLine(pre, ".issues/"); err != nil || !changed {
		t.Fatalf("append = %v, %v", changed, err)
	}
	data, _ = os.ReadFile(filepath.Join(pre, ".gitignore"))
	if string(data) != "/build\n.issues/\n" {
		t.Fatalf("gitignore = %q, want /build + .issues/", data)
	}
}

func TestNestedHashStableAndPathIndependent(t *testing.T) {
	h1 := nestedHash("https://x/y.git", "/a/b")
	h2 := nestedHash("https://x/y", "/a/b")
	if h1 != h2 {
		t.Fatalf("hash not normalization-stable: %s vs %s", h1, h2)
	}
	if len(h1) != 16 {
		t.Fatalf("hash len = %d, want 16", len(h1))
	}
	if nestedHash("https://x/y", "/a/c") == h1 {
		t.Fatal("hash must differ across worktree paths (independent clones)")
	}
	if nestedHash("https://x/z", "/a/b") == h1 {
		t.Fatal("hash must differ across remotes")
	}
}

func TestDetectModes(t *testing.T) {
	// file-only: plain dir, no git.
	fo := filepath.Join(t.TempDir(), store.DirName)
	if err := os.MkdirAll(fo, 0o755); err != nil {
		t.Fatal(err)
	}
	if mode, root := DetectMode(fo); mode != ModeFileOnly || root != "" {
		t.Fatalf("file-only detect = %q, %q", mode, root)
	}

	// legacy: code repo TRACKS .issues/.
	legacy := gitRepo(t)
	dir := filepath.Join(legacy, store.DirName)
	if _, err := store.InitWith(dir, "bt", false); err != nil {
		t.Fatal(err)
	}
	if out := gitOut(t, legacy, "add", ".issues"); out != "" {
		t.Log(out)
	}
	if mode, _ := DetectMode(dir); mode != ModeLegacy {
		t.Fatalf("legacy detect = %q, want legacy", mode)
	}

	// nested: pointer above the store.
	if err := store.WritePointer(legacy, &store.Pointer{Remote: "https://x/y"}); err != nil {
		t.Fatal(err)
	}
	mode, root := DetectMode(dir)
	if mode != ModeNested || root != legacy {
		t.Fatalf("nested detect = %q, %q, want nested, %s", mode, root, legacy)
	}
}

func TestInitNestedMaterializesAndKeepsCodeRepoClean(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)
	repo := gitRepo(t)
	cwd := filepath.Join(repo, "sub")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := InitNested(cwd, remote, "", false)
	if err != nil {
		t.Fatal(err)
	}
	issuesDir := filepath.Join(repo, store.DirName)
	if st.Dir() != issuesDir {
		t.Fatalf("store dir = %s, want %s", st.Dir(), issuesDir)
	}
	// Pointer + ignore line committed; code worktree clean (bf4z D5).
	p, err := store.ReadPointer(repo)
	if err != nil || p.Remote != remote {
		t.Fatalf("pointer = %+v, %v", p, err)
	}
	if out := gitOut(t, repo, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("code repo dirty after init: %q", out)
	}
	if !git.CheckIgnored(repo, store.DirName) {
		t.Fatal(".issues/ not ignored in code repo")
	}
	if gitOut(t, repo, "log", "--oneline") == "" {
		t.Fatal("pointer commit missing")
	}
	// The checkout is a separate-git-dir worktree whose git dir is keyed by
	// hash under BLEAT_HOME and survives a worktree wipe.
	gitDir := git.GitfileTarget(issuesDir)
	evalHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		evalHome = home
	}
	want := filepath.Join(evalHome, ".bleat", "stores")
	if !strings.HasPrefix(gitDir, want) || !strings.HasSuffix(gitDir, "git") {
		t.Fatalf("git dir = %s, want under %s .../git", gitDir, want)
	}
	cfg, err := st.Config()
	if err != nil || cfg.Prefix != "bt" {
		t.Fatalf("cloned config = %+v, %v", cfg, err)
	}
	if branch := gitOut(t, issuesDir, "branch", "--show-current"); strings.TrimSpace(branch) != "main" {
		t.Fatalf("issues branch = %q, want main", branch)
	}

	// Idempotent re-init: no re-clone, no error, config preserved (an
	// explicit --prefix would override — InitWith's existing contract).
	if _, err := InitNested(repo, "", "", false); err != nil {
		t.Fatal(err)
	}
	cfg, _ = st.Config()
	if cfg.Prefix != "bt" {
		t.Fatalf("re-init rewrote prefix: %+v", cfg)
	}
}

func TestInitNestedRecoversAfterCleanFDX(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)
	repo := gitRepo(t)

	st, err := InitNested(repo, remote, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	iss, err := st.Create(CreateSpec{Title: "survives clean"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	issuesDir := filepath.Join(repo, store.DirName)
	sha := gitOut(t, issuesDir, "rev-parse", "HEAD")

	// `git clean -ffdx` from the code repo wipes the ignored checkout (plain
	// -fdx skips .issues/ as a nested git repo — a nicety, not a guarantee).
	if out := gitOut(t, repo, "clean", "-ffdx"); out != "" {
		t.Log(out)
	}
	if _, err := os.Stat(issuesDir); !os.IsNotExist(err) {
		t.Fatal("clean -fdx left .issues behind")
	}

	// `bleat init` (pointer present) restores it from the surviving git dir.
	st2, err := InitNested(repo, "", "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Load(iss.ID); err != nil {
		t.Fatalf("recovered store lost issue %s: %v", iss.ID, err)
	}
	if got := strings.TrimSpace(gitOut(t, issuesDir, "rev-parse", "HEAD")); got != strings.TrimSpace(sha) {
		t.Fatalf("recovered HEAD = %s, want %s", got, sha)
	}
	if out := gitOut(t, issuesDir, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("recovered issues repo dirty: %q", out)
	}
}

func TestInitNestedRefusals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)

	t.Run("outside a git repo", func(t *testing.T) {
		if _, err := InitNested(t.TempDir(), remote, "bt", false); err == nil {
			t.Fatal("want error outside a git repo")
		}
	})
	t.Run("existing non-empty .issues", func(t *testing.T) {
		repo := gitRepo(t)
		dir := filepath.Join(repo, store.DirName)
		if _, err := store.InitWith(dir, "bt", false); err != nil {
			t.Fatal(err)
		}
		if _, err := InitNested(repo, remote, "bt", false); err == nil ||
			!strings.Contains(err.Error(), "N3") {
			t.Fatalf("want N3-migration refusal, got %v", err)
		}
	})
	t.Run("remote conflicts with pointer", func(t *testing.T) {
		repo := gitRepo(t)
		if _, err := InitNested(repo, remote, "bt", false); err != nil {
			t.Fatal(err)
		}
		if _, err := InitNested(repo, "file://"+filepath.Join(root, "other.git"), "bt", false); err == nil ||
			!strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("want conflict error, got %v", err)
		}
	})
	t.Run("no pointer, no remote", func(t *testing.T) {
		repo := gitRepo(t)
		if _, err := InitNested(repo, "", "bt", false); err == nil ||
			!strings.Contains(err.Error(), "pointer") {
			t.Fatalf("want pointer-required error, got %v", err)
		}
	})
	t.Run("non-network clone failure is not swallowed", func(t *testing.T) {
		repo := gitRepo(t)
		if _, err := InitNested(repo, "file://"+filepath.Join(root, "no-such-repo.git"), "bt", false); err == nil {
			t.Fatal("not-found remote must error, not fall back to a local fork")
		}
	})
}

func TestInitNestedOfflineFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	repo := gitRepo(t)
	remote := "https://issues.invalid/bleat-issues.git"

	// Simulate an unreachable remote (no live DNS in tests).
	old := cloneSeparateFn
	cloneSeparateFn = func(url, dir, gitDir string) error {
		return &git.Error{Kind: git.KindNetwork, Op: "clone", Stderr: "could not resolve host"}
	}
	t.Cleanup(func() { cloneSeparateFn = old })

	st, err := InitNested(repo, remote, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	issuesDir := filepath.Join(repo, store.DirName)
	if origin := git.RemoteURL(issuesDir, "origin"); origin != remote {
		t.Fatalf("offline origin = %q, want %q", origin, remote)
	}
	// The local repo is usable: writes commit on main and can later publish.
	if _, err := st.Create(CreateSpec{Title: "offline issue"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if branch := gitOut(t, issuesDir, "branch", "--show-current"); strings.TrimSpace(branch) != "main" {
		t.Fatalf("offline branch = %q, want main", branch)
	}
	if out := gitOut(t, issuesDir, "log", "--oneline"); !strings.Contains(out, "offline issue") &&
		!strings.Contains(out, "bleat") {
		t.Fatalf("offline history = %q", out)
	}
}

func TestResolveLinkedWorktreeFallsBackToMain(t *testing.T) {
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)
	repo := gitRepo(t)
	t.Setenv("BLEAT_HOME", t.TempDir())
	if _, err := InitNested(repo, remote, "bt", false); err != nil {
		t.Fatal(err)
	}

	wt := filepath.Join(root, "wt")
	gitOut(t, repo, "worktree", "add", "-b", "feature", wt)
	if err := os.MkdirAll(filepath.Join(wt, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	// From inside the linked worktree (no .issues/ of its own), discovery
	// resolves to the MAIN worktree's store.
	s, err := Resolve(filepath.Join(wt, "deep"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(repo, store.DirName))
	if err != nil {
		t.Fatal(err)
	}
	if s.Dir != want {
		t.Fatalf("resolved = %s, want %s", s.Dir, want)
	}
	evalRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		evalRepo = repo
	}
	if mode, r := DetectMode(s.Dir); mode != ModeNested || r != evalRepo {
		t.Fatalf("mode from worktree = %q, %q", mode, r)
	}
	// Facade Discover behaves identically.
	f, err := Discover(filepath.Join(wt, "deep"))
	if err != nil || f.Dir() != want {
		t.Fatalf("facade discover = %s, want %s (%v)", f.Dir(), want, err)
	}
}

func TestResolveBLEATDirWinsAbsolutely(t *testing.T) {
	// BLEAT_DIR naming an absent directory is an error even when a perfectly
	// good store sits in the enclosing repo: BLEAT_DIR is not a hint.
	repo := gitRepo(t)
	dir := filepath.Join(repo, store.DirName)
	if _, err := store.InitWith(dir, "bt", false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLEAT_DIR", filepath.Join(t.TempDir(), "absent", store.DirName))
	if _, err := Resolve(repo); !errors.Is(err, store.ErrNotInitialized) {
		t.Fatalf("absent BLEAT_DIR err = %v, want ErrNotInitialized", err)
	}
}

func TestNestedChecksHealthyAndFailures(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)
	repo := gitRepo(t)
	st, err := InitNested(repo, remote, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	issuesDir := st.Dir()

	checks, err := NestedChecks(issuesDir)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]store.Check{}
	for _, c := range checks {
		by[c.Name] = c
	}
	for _, name := range []string{"nested_pointer", "nested_ignore", "nested_checkout", "nested_origin", "nested_branch", "nested_sync"} {
		c, ok := by[name]
		if !ok {
			t.Fatalf("missing check %s in %+v", name, checks)
		}
		if c.Status == store.CheckFail {
			t.Fatalf("%s = fail: %s", name, c.Details)
		}
	}

	// Point the pointer at a different remote: origin check fails.
	if err := store.WritePointer(repo, &store.Pointer{Remote: "https://elsewhere/y"}); err != nil {
		t.Fatal(err)
	}
	checks, err = NestedChecks(issuesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checks {
		if c.Name == "nested_origin" && c.Status != store.CheckFail {
			t.Fatalf("origin mismatch not failed: %+v", c)
		}
	}

	// A wiped checkout reports missing materialization.
	if err := os.RemoveAll(issuesDir); err != nil {
		t.Fatal(err)
	}
	checks, err = NestedChecks(issuesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checks {
		if c.Name == "nested_checkout" && c.Status != store.CheckFail {
			t.Fatalf("wiped checkout not failed: %+v", c)
		}
	}

	// Non-nested stores get no nested checks.
	plain := filepath.Join(t.TempDir(), store.DirName)
	if _, err := store.InitWith(plain, "bt", false); err != nil {
		t.Fatal(err)
	}
	if checks, err = NestedChecks(plain); err != nil || checks != nil {
		t.Fatalf("plain store checks = %+v, %v", checks, err)
	}
}

func TestFacadeDoctorAppendsNestedChecks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)
	repo := gitRepo(t)
	st, err := InitNested(repo, remote, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := st.Doctor()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Healthy {
		for _, c := range rep.Checks {
			t.Logf("%s %s %s", c.Status, c.Name, c.Details)
		}
		t.Fatal("nested doctor unhealthy")
	}
	found := false
	for _, c := range rep.Checks {
		if c.Name == "nested_origin" {
			found = true
		}
	}
	if !found {
		t.Fatalf("nested checks missing from facade doctor: %+v", rep.Checks)
	}
}

func TestDiscoverStopsAtPointerNoAncestorFallback(t *testing.T) {
	// A parent directory holds a perfectly good store; a nested-mode repo
	// below it has only a pointer. Verbs from the nested repo must error
	// with the init hint — never silently operate on the parent's store.
	root := t.TempDir()
	parentIssues := filepath.Join(root, store.DirName)
	if _, err := store.InitWith(parentIssues, "parent", false); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t)
	if err := store.WritePointer(repo, &store.Pointer{Remote: "https://issues.invalid/x.git"}); err != nil {
		t.Fatal(err)
	}
	// repo is nested inside t.TempDir()'s tree: the walk-up would reach the
	// parent store without the pointer boundary.
	if _, err := store.Discover(filepath.Join(repo, "src")); !errors.Is(err, store.ErrNotInitialized) {
		t.Fatalf("discover through pointer = %v, want ErrNotInitialized", err)
	}
	if _, err := Resolve(filepath.Join(repo, "src")); !errors.Is(err, store.ErrNotInitialized) {
		t.Fatalf("resolve through pointer = %v, want ErrNotInitialized", err)
	}
	// The parent store itself is still discoverable from above the repo.
	s, err := store.Discover(root)
	if err != nil || s.Dir != parentIssues {
		t.Fatalf("parent store = %v, %v", s, err)
	}
}

func TestSyncPullConflictAbortsLosslessly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)

	repoA, repoB := gitRepo(t), gitRepo(t)
	if _, err := InitNested(repoA, remote, "bt", false); err != nil {
		t.Fatal(err)
	}
	if _, err := InitNested(repoB, remote, "bt", false); err != nil {
		t.Fatal(err)
	}
	issuesA := filepath.Join(repoA, store.DirName)
	issuesB := filepath.Join(repoB, store.DirName)

	// Both sides write the SAME issue id with DIFFERENT content, from a
	// shared base (the seeded empty repo) — a guaranteed rebase conflict.
	// (Identical content would merge cleanly: git treats same-blob adds as
	// a trivial merge.)
	now := time.Now()
	for i, repo := range []string{repoA, repoB} {
		s, err := Discover(repo)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Create(CreateSpec{Title: fmt.Sprintf("side %d", i), ID: "bt-clash"}, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
	}

	// A publishes; B's pull then rebases its own bt-clash onto A's —
	// conflict — and must abort, leaving B exactly as it was.
	if _, err := Sync(issuesA, "push", "origin", false); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(issuesB, "bt-clash.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Sync(issuesB, "pull", "origin", false)
	if err == nil || !strings.Contains(err.Error(), string(git.KindConflict)) {
		t.Fatalf("conflict pull err = %v, want KindConflict", err)
	}
	// Lossless: B's file content unchanged, worktree clean, no rebase left.
	// Line endings are normalized for the comparison: git's autocrlf (windows
	// default) rewrites worktree bytes on checkout while the committed
	// content stays identical — the abort guarantee is about CONTENT.
	after, err := os.ReadFile(filepath.Join(issuesB, "bt-clash.json"))
	if err != nil || normEOL(string(before)) != normEOL(string(after)) {
		t.Fatalf("store mutated by aborted pull: %v / %q vs %q", err, before, after)
	}
	if out := gitOut(t, issuesB, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("issues repo dirty after abort: %q", out)
	}
	branch := gitOut(t, issuesB, "status", "--porcelain", "--branch")
	if strings.Contains(branch, "rebase in progress") {
		t.Fatalf("rebase left in progress: %q", branch)
	}
	// Pushing the unresolved divergence fails the same way (PushWithRetry
	// rebases, hits the conflict, aborts): the user must resolve bt-clash
	// deliberately. Store still untouched afterwards.
	if _, err := Sync(issuesB, "push", "origin", false); err == nil ||
		!strings.Contains(err.Error(), string(git.KindConflict)) {
		t.Fatalf("push over conflict err = %v, want KindConflict", err)
	}
	after2, err := os.ReadFile(filepath.Join(issuesB, "bt-clash.json"))
	if err != nil || normEOL(string(before)) != normEOL(string(after2)) {
		t.Fatalf("store mutated by aborted push: %v", err)
	}
	if out := gitOut(t, issuesB, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("issues repo dirty after aborted push: %q", out)
	}
}

func TestInitNestedGeneratesREADME(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemote(t, root)
	repo := gitRepo(t)

	st, err := InitNested(repo, remote, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(st.Dir(), "README.md")
	b, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal("init did not generate the issues-repo README")
	}
	for _, want := range []string{"# bt issues", "bleat sync --push", "One JSON file per issue"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("README missing %q:\n%s", want, b)
		}
	}
	// The README rides the init commit (or the store's history).
	if out := gitOut(t, st.Dir(), "log", "--oneline"); !strings.Contains(out, "bleat") {
		t.Fatalf("issues log = %q", out)
	}
	// A hand-tuned README survives re-init (written only when absent).
	custom := []byte("# hand tuned\n")
	if err := os.WriteFile(readme, custom, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InitNested(repo, "", "", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(readme); string(got) != string(custom) {
		t.Fatal("re-init overwrote a hand-tuned README")
	}
}

func TestLegacyInRepoModeRemoved(t *testing.T) {
	// N4 (bleat-2dso): a tracked in-repo .issues/ is no longer a supported
	// mode — no commit-on-write into the code repo, no sync, doctor fails
	// with the migration pointer.
	repo := gitRepo(t)
	dir := filepath.Join(repo, store.DirName)
	if _, err := store.InitWith(dir, "bt", false); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", ".issues")
	gitOut(t, repo, "commit", "-qm", "legacy store")
	before := gitOut(t, repo, "rev-parse", "HEAD")

	s, err := Discover(repo)
	if err != nil {
		t.Fatal(err)
	}
	if mode, _ := DetectMode(s.Dir()); mode != ModeLegacy {
		t.Fatalf("mode = %q, want legacy", mode)
	}
	// Writes still work but never commit into the code repo.
	if _, err := s.Create(CreateSpec{Title: "legacy write"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, repo, "rev-parse", "HEAD"); got != before {
		t.Fatal("legacy write committed into the code repo")
	}
	if st := gitOut(t, repo, "status", "--porcelain"); !strings.Contains(st, ".issues/") {
		t.Fatalf("write should sit untracked in the code repo: %q", st)
	}
	// Sync is refused with the migration pointer.
	if _, err := s.Sync("push", "origin", false); err == nil ||
		!strings.Contains(err.Error(), "removed") {
		t.Fatalf("legacy sync err = %v, want removed-mode error", err)
	}
	// Doctor fails with the legacy finding.
	rep, err := s.Doctor()
	if err != nil {
		t.Fatal(err)
	}
	if rep.Healthy {
		t.Fatal("legacy store reported healthy")
	}
	found := false
	for _, c := range rep.Checks {
		if c.Name == "legacy_store" && c.Status == store.CheckFail {
			found = true
		}
	}
	if !found {
		t.Fatalf("no legacy_store check: %+v", rep.Checks)
	}
}
