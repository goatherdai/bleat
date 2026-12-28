package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// nestedGit runs git -C dir, failing the test on error.
func nestedGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// nestedBleat runs the built binary with BLEAT_HOME isolated (so the nested
// git dirs land in the test home) and NO BLEAT_DIR (so real discovery runs,
// including the linked-worktree fallback).
func nestedBleat(t *testing.T, bin, home, cwd string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "BLEAT_HOME="+home)
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run %v: %v", args, err)
		}
	}
	return out.String(), errb.String(), code
}

// TestE2ENestedIssuesRepo drives the REAL binary through the N0 acceptance
// (epic bleat-me5n): init --remote materializes the issues repo, issue
// writes commit only there, a fresh code clone materializes from the pointer,
// git clean -ffdx is recovered by plain `bleat init`, a linked worktree
// resolves to the main store, and doctor flags a broken pointer.
func TestE2ENestedIssuesRepo(t *testing.T) {
	gitIdentity(t)
	bin := buildBinary(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	repo := filepath.Join(root, "code")
	remote := filepath.Join(root, "issues-remote.git")

	nestedGit(t, root, "init", "-q", "--initial-branch=main", repo)
	nestedGit(t, repo, "config", "--local", "user.name", "E2E Bot")
	nestedGit(t, repo, "config", "--local", "user.email", "e2e@example.invalid")
	nestedGit(t, root, "init", "--bare", "-q", "--initial-branch=main", remote)

	// Seed the issues remote with a config so init --remote has content.
	seed := filepath.Join(root, "seed")
	nestedGit(t, root, "clone", "-q", remote, seed)
	if err := os.WriteFile(filepath.Join(seed, "config.json"),
		[]byte("{\"prefix\":\"bt\",\"track_memories\":false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedGit(t, seed, "add", "-A")
	nestedGit(t, seed, "commit", "-qm", "seed config")
	nestedGit(t, seed, "push", "-q", "origin", "main")

	must := func(cwd string, args ...string) string {
		t.Helper()
		out, errb, code := nestedBleat(t, bin, home, cwd, args...)
		if code != 0 {
			t.Fatalf("bleat %v (cwd %s): exit %d\nstderr: %s", args, cwd, code, errb)
		}
		return out
	}
	issues := filepath.Join(repo, ".issues")

	// 1. init --remote materializes; pointer committed; worktree clean.
	out := must(repo, "init", "--remote", "file://"+remote, "--prefix", "bt")
	if !strings.Contains(out, "nested") {
		t.Fatalf("init output = %q", out)
	}
	if _, err := os.Stat(filepath.Join(issues, "config.json")); err != nil {
		t.Fatal("issues repo not materialized")
	}
	if _, err := os.Stat(filepath.Join(repo, ".issues.json")); err != nil {
		t.Fatal("pointer missing")
	}
	if st := nestedGit(t, repo, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("code repo dirty: %q", st)
	}

	// 2. Issue writes commit inside the ISSUES repo only; doctor healthy.
	must(repo, "create", "--title", "e2e nested issue")
	if st := nestedGit(t, repo, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("code repo dirty after create: %q", st)
	}
	if log := nestedGit(t, issues, "log", "--oneline"); !strings.Contains(log, "bleat: create") {
		t.Fatalf("issues log = %q", log)
	}
	if _, _, code := nestedBleat(t, bin, home, repo, "doctor"); code != 0 {
		t.Fatal("doctor not healthy after init")
	}
	must(repo, "sync", "--push") // publish to the seeded remote

	// 3. A second clone of the CODE repo materializes from the pointer.
	clone2 := filepath.Join(root, "code2")
	nestedGit(t, root, "clone", "-q", repo, clone2)
	if _, err := os.Stat(filepath.Join(clone2, ".issues")); !os.IsNotExist(err) {
		t.Fatal("fresh clone should not carry .issues/")
	}
	if _, errb, code := nestedBleat(t, bin, home, clone2, "list"); code != 3 || !strings.Contains(errb, "Hint:") {
		t.Fatalf("uninitialized clone: exit %d, stderr %q", code, errb)
	}
	must(clone2, "init") // pointer present: materialize without --remote
	if out = must(clone2, "--json", "where"); !strings.Contains(out, `"mode":"nested"`) {
		t.Fatalf("clone2 where = %q", out)
	}
	if out = must(clone2, "list"); !strings.Contains(out, "e2e nested issue") {
		t.Fatalf("clone2 missing the pushed issue: %q", out)
	}

	// 4. git clean -ffdx wipes the checkout; plain `bleat init` recovers.
	nestedGit(t, repo, "clean", "-ffdx")
	if _, errb, code := nestedBleat(t, bin, home, repo, "list"); code != 3 || !strings.Contains(errb, "Hint:") {
		t.Fatalf("after clean: exit %d, stderr %q", code, errb)
	}
	must(repo, "init")
	if out = must(repo, "list"); !strings.Contains(out, "e2e nested issue") {
		t.Fatalf("recovery lost the issue: %q", out)
	}

	// 5. A linked worktree resolves to the MAIN store; issue state is
	// branch-independent and the worktree stays clean.
	wt := filepath.Join(root, "wt")
	nestedGit(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	if out = must(wt, "--json", "where"); !strings.Contains(out, `"mode":"nested"`) {
		t.Fatalf("worktree where = %q", out)
	}
	must(wt, "create", "--title", "from worktree")
	if out = must(repo, "list"); !strings.Contains(out, "from worktree") {
		t.Fatalf("worktree write did not reach the main store: %q", out)
	}
	if st := nestedGit(t, wt, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("worktree dirty: %q", st)
	}

	// 6. Doctor flags a pointer whose remote no longer matches origin.
	if err := os.WriteFile(filepath.Join(repo, ".issues.json"),
		[]byte("{\"remote\":\"file:///elsewhere.git\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out2, _, code := nestedBleat(t, bin, home, repo, "doctor")
	if code != 1 || !strings.Contains(out2, "does not match") {
		t.Fatalf("doctor with mismatched pointer: exit %d, stdout %q", code, out2)
	}
}

// TestE2ENestedTwoClonesSync drives the N1 acceptance: two code clones share
// one issues repo through the remote — including the non-fast-forward retry
// (PushWithRetry fetches, rebases, pushes again).
func TestE2ENestedTwoClonesSync(t *testing.T) {
	gitIdentity(t)
	bin := buildBinary(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	remote := filepath.Join(root, "issues-remote.git")
	nestedGit(t, root, "init", "--bare", "-q", "--initial-branch=main", remote)
	url := "file://" + remote

	// Two independent code repos, both pointing at the same issues repo.
	mk := func(name string) string {
		t.Helper()
		repo := filepath.Join(root, name)
		nestedGit(t, root, "init", "-q", "--initial-branch=main", repo)
		nestedGit(t, repo, "config", "--local", "user.name", "E2E "+name)
		nestedGit(t, repo, "config", "--local", "user.email", name+"@example.invalid")
		must := func(args ...string) string {
			t.Helper()
			out, errb, code := nestedBleat(t, bin, home, repo, args...)
			if code != 0 {
				t.Fatalf("bleat %v (%s): exit %d\nstderr: %s", args, name, code, errb)
			}
			return out
		}
		must("init", "--remote", url, "--prefix", "bt")
		return repo
	}
	alice, bob := mk("alice"), mk("bob")
	listA := filepath.Join(alice, ".issues")
	listB := filepath.Join(bob, ".issues")

	// Alice files and publishes; Bob materializes+pulls and sees it. (A
	// never-pushed remote has no main to pull — the known empty-clone
	// gotcha — so publishing always comes first.)
	if _, errb, code := nestedBleat(t, bin, home, alice, "create", "--title", "alice files"); code != 0 {
		t.Fatalf("alice create: %s", errb)
	}
	if _, errb, code := nestedBleat(t, bin, home, alice, "sync", "--push"); code != 0 {
		t.Fatalf("alice push: %s", errb)
	}
	if _, errb, code := nestedBleat(t, bin, home, bob, "sync", "--pull"); code != 0 {
		t.Fatalf("bob pull: %s", errb)
	}
	if out, _, _ := nestedBleat(t, bin, home, bob, "list"); !strings.Contains(out, "alice files") {
		t.Fatalf("bob missed alice's issue: %q", out)
	}

	// Divergence: Bob files locally while Alice files and pushes first.
	if _, errb, _ := nestedBleat(t, bin, home, bob, "create", "--title", "bob files"); errb != "" {
		t.Log(errb)
	}
	if _, errb, _ := nestedBleat(t, bin, home, alice, "create", "--title", "alice again"); errb != "" {
		t.Log(errb)
	}
	if _, errb, code := nestedBleat(t, bin, home, alice, "sync", "--push"); code != 0 {
		t.Fatalf("alice push: %s", errb)
	}
	// Bob's push is non-fast-forward: PushWithRetry must fetch, rebase his
	// commit on top of Alice's and push — no conflict (different files).
	if _, errb, code := nestedBleat(t, bin, home, bob, "sync", "--push"); code != 0 {
		t.Fatalf("bob non-ff push: %s", errb)
	}
	// Alice catches up with Bob's rebased push; both repos converge to the
	// remote HEAD.
	if _, errb, code := nestedBleat(t, bin, home, alice, "sync", "--pull"); code != 0 {
		t.Fatalf("alice catch-up pull: %s", errb)
	}
	for _, dir := range []string{listA, listB} {
		if st := nestedGit(t, dir, "status", "--porcelain", "--branch"); !strings.Contains(st, "## main...origin/main") {
			t.Fatalf("issues repo not tracking main: %q", st)
		}
	}
	remoteHead := strings.TrimSpace(nestedGit(t, filepath.Dir(remote), "--git-dir", remote, "rev-parse", "main"))
	for _, dir := range []string{listA, listB} {
		if head := strings.TrimSpace(nestedGit(t, dir, "rev-parse", "HEAD")); head != remoteHead {
			t.Fatalf("%s HEAD %s != remote %s", dir, head, remoteHead)
		}
	}

	// Conflict at the binary level: both edit the SAME issue id, Alice
	// pushes, Bob's pull conflicts and aborts — his store is untouched.
	if _, errb, _ := nestedBleat(t, bin, home, alice, "create", "--id", "bt-clash", "--title", "alice clash"); errb != "" {
		t.Log(errb)
	}
	if _, errb, _ := nestedBleat(t, bin, home, bob, "create", "--id", "bt-clash", "--title", "bob clash"); errb != "" {
		t.Log(errb)
	}
	beforeClash := readFile(t, filepath.Join(listB, "bt-clash.json"))
	if _, errb, code := nestedBleat(t, bin, home, alice, "sync", "--push"); code != 0 {
		t.Fatalf("alice clash push: %s", errb)
	}
	_, errb, code := nestedBleat(t, bin, home, bob, "sync", "--pull")
	if code != 1 || !strings.Contains(errb, "conflict") {
		t.Fatalf("bob conflict pull: exit %d, stderr %q", code, errb)
	}
	// Content comparison (CR normalized): git's autocrlf rewrites worktree
	// bytes on windows while the committed content stays identical.
	if after := readFile(t, filepath.Join(listB, "bt-clash.json")); strings.ReplaceAll(after, "\r\n", "\n") != strings.ReplaceAll(beforeClash, "\r\n", "\n") {
		t.Fatal("aborted conflict pull mutated bob's store")
	}
	if st := nestedGit(t, listB, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("bob's issues repo dirty after abort: %q", st)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
