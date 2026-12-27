package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// nestedRepo makes a real git repo at h.env.Cwd (identity configured) so the
// nested CLI paths can run against it.
func (h *harness) nestedRepo(t *testing.T) string {
	t.Helper()
	repo := h.env.Cwd
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	h.git(t, repo, "init", "-q", "--initial-branch=main")
	h.git(t, repo, "config", "--local", "user.name", "CLI Bot")
	h.git(t, repo, "config", "--local", "user.email", "cli@example.invalid")
	return repo
}

func (h *harness) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// seedIssuesRemoteCLI creates a bare issues remote with a committed config.
func seedIssuesRemoteCLI(t *testing.T, root, name string) string {
	t.Helper()
	remote := filepath.Join(root, name+".git")
	gitInit := exec.Command("git", "init", "--bare", "-q", "--initial-branch=main", remote)
	if out, err := gitInit.CombinedOutput(); err != nil {
		t.Fatalf("git init bare: %v %s", err, out)
	}
	seed := filepath.Join(root, name+"-seed")
	if out, err := exec.Command("git", "clone", "-q", remote, seed).CombinedOutput(); err != nil {
		t.Fatalf("clone seed: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(seed, "config.json"),
		[]byte("{\"prefix\":\"bt\",\"track_memories\":false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for dir, args := range map[string][]string{
		seed: {"add", "-A"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	commit := exec.Command("git", "-C", seed, "commit", "-qm", "seed config")
	commit.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Seed", "GIT_AUTHOR_EMAIL=seed@example.invalid",
		"GIT_COMMITTER_NAME=Seed", "GIT_COMMITTER_EMAIL=seed@example.invalid")
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("seed commit: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", seed, "push", "-q", "origin", "main").CombinedOutput(); err != nil {
		t.Fatalf("seed push: %v %s", err, out)
	}
	return "file://" + remote
}

func TestNestedInitWhereDoctorContract(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	root := t.TempDir()
	remote := seedIssuesRemoteCLI(t, root, "issues")
	h := newHarness(t)
	h.nestedRepo(t)

	out := h.mustRun(t, "init", "--remote", remote)
	if !strings.Contains(out, "nested") {
		t.Fatalf("init output = %q, want nested mention", out)
	}
	if _, err := os.Stat(filepath.Join(h.env.Cwd, ".issues.json")); err != nil {
		t.Fatal("pointer not written at repo root")
	}
	if status := h.git(t, h.env.Cwd, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("code repo dirty after init: %q", status)
	}

	// where: JSON gains the mode field (alphabetical keys).
	w := h.mustRun(t, "--json", "where")
	if !strings.Contains(w, `"mode":"nested"`) {
		t.Fatalf("where json = %q, want nested mode", w)
	}
	human := h.mustRun(t, "where")
	if !strings.Contains(human, "mode: nested") {
		t.Fatalf("where human = %q", human)
	}

	// doctor: healthy, including the six nested checks.
	if code := h.run("doctor"); code != 0 {
		t.Fatalf("doctor exit %d, stderr=%s", code, h.err.String())
	}
	d := h.mustRun(t, "--json", "doctor")
	for _, name := range []string{"nested_pointer", "nested_ignore", "nested_checkout", "nested_origin", "nested_branch", "nested_sync"} {
		if !strings.Contains(d, name) {
			t.Fatalf("doctor json missing %s: %s", name, d)
		}
	}

	// An issue write commits inside the ISSUES repo; the code repo stays clean.
	h.mustRun(t, "create", "--title", "first nested issue")
	if status := h.git(t, h.env.Cwd, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("code repo dirty after create: %q", status)
	}
	log := h.git(t, filepath.Join(h.env.Cwd, ".issues"), "log", "--oneline")
	if !strings.Contains(log, "bleat: create") {
		t.Fatalf("issues repo log = %q, want a create commit", log)
	}
}

func TestNestedInitRecoveryContract(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	root := t.TempDir()
	remote := seedIssuesRemoteCLI(t, root, "issues")
	h := newHarness(t)
	h.nestedRepo(t)
	h.mustRun(t, "init", "--remote", remote)
	h.mustRun(t, "create", "--title", "survives")

	// git clean -ffdx wipes the ignored checkout; plain `bleat init`
	// (pointer present, no flags) restores it.
	h.git(t, h.env.Cwd, "clean", "-ffdx")
	if code := h.run("list"); code != 3 {
		t.Fatalf("list after wipe exit %d, want 3", code)
	}
	if !strings.Contains(h.err.String(), "Hint:") {
		t.Fatalf("wiped store stderr = %q", h.err.String())
	}
	h.mustRun(t, "init")
	h.mustRun(t, "init") // idempotent
	out := h.mustRun(t, "list")
	if !strings.Contains(out, "survives") {
		t.Fatalf("recovered list = %q", out)
	}
}

func TestNestedInitUsageAndRefusalContract(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	h := newHarness(t)
	h.nestedRepo(t)

	// --remote and --canonical are different modes.
	if code := h.run("init", "--remote", "https://x.invalid/y.git", "--canonical"); code != 2 {
		t.Fatalf("--remote --canonical exit %d, want 2", code)
	}
	// --dir cannot target nested materialization.
	if code := h.run("init", "--remote", "https://x.invalid/y.git", "--dir", "elsewhere"); code != 2 {
		t.Fatalf("--remote --dir exit %d, want 2", code)
	}
	// A non-empty existing .issues is the N3 migration, not init.
	h.mustRun(t, "init", "--prefix", "bt")
	if code := h.run("init", "--remote", "https://x.invalid/y.git"); code != 1 {
		t.Fatalf("conversion refusal exit %d, want 1", code)
	}
	if !strings.Contains(h.err.String(), "N3") {
		t.Fatalf("refusal stderr = %q, want N3 mention", h.err.String())
	}
}

func TestPlainInitStillFileOnly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	h := newHarness(t)
	h.nestedRepo(t)
	h.mustRun(t, "init", "--prefix", "bt") // no --remote, no pointer: unchanged
	w := h.mustRun(t, "--json", "where")
	if !strings.Contains(w, `"mode":"legacy"`) && !strings.Contains(w, `"mode":"file-only"`) {
		t.Fatalf("plain-init where = %q", w)
	}
	if strings.Contains(w, `"mode":"nested"`) {
		t.Fatalf("plain init switched to nested: %q", w)
	}
}

func TestNestedSyncMaterializesFreshClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	root := t.TempDir()
	remote := seedIssuesRemoteCLI(t, root, "issues")

	// Author clone: init --remote, create, push.
	author := newHarness(t)
	author.env.Cwd = filepath.Join(root, "author")
	author.nestedRepo(t)
	author.mustRun(t, "init", "--remote", remote)
	author.mustRun(t, "create", "--title", "synced issue")
	author.mustRun(t, "sync", "--push")

	// Fresh code clone: pointer only, no checkout. `bleat sync --pull`
	// materializes and pulls (sync is the second materializing verb).
	nestedGitClone(t, root, author.env.Cwd, "reader")
	reader := newHarness(t)
	reader.env.Cwd = filepath.Join(root, "reader")
	out := reader.mustRun(t, "sync", "--pull")
	if !strings.Contains(out, "pulled=true") {
		t.Fatalf("sync --pull output = %q", out)
	}
	list := reader.mustRun(t, "list")
	if !strings.Contains(list, "synced issue") {
		t.Fatalf("reader list = %q", list)
	}

	// The code repo is untouched by sync: worktree still clean.
	if st := reader.git(t, reader.env.Cwd, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("reader code repo dirty after sync: %q", st)
	}
}

func TestNestedSyncDryRunMaterializesAndPlans(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	root := t.TempDir()
	remote := seedIssuesRemoteCLI(t, root, "issues")

	author := newHarness(t)
	author.env.Cwd = filepath.Join(root, "author")
	author.nestedRepo(t)
	author.mustRun(t, "init", "--remote", remote)
	author.mustRun(t, "create", "--title", "planned")
	author.mustRun(t, "sync", "--push")

	nestedGitClone(t, root, author.env.Cwd, "dryrunner")
	dr := newHarness(t)
	dr.env.Cwd = filepath.Join(root, "dryrunner")

	// Dry-run on a pointer-only clone MATERIALIZES (sync always does) and
	// then plans: the materializing clone is already current, so there is
	// nothing to pull yet.
	out := dr.mustRun(t, "--json", "sync", "--dry-run", "--pull")
	if !strings.Contains(out, `"dry_run":true`) || !strings.Contains(out, `"pulled":false`) {
		t.Fatalf("dry-run after materialize = %q", out)
	}
	if _, err := os.Stat(filepath.Join(dr.env.Cwd, ".issues", "config.json")); err != nil {
		t.Fatal("sync --dry-run did not materialize the checkout")
	}

	// A later push by the author does NOT appear in the plan: dry-run reads
	// last-known tracking refs and fetches nothing (API.md: "pull first to
	// refresh behind counts"). The plan stays a no-op and applies nothing.
	author.mustRun(t, "create", "--title", "planned too")
	author.mustRun(t, "sync", "--push")
	out = dr.mustRun(t, "--json", "sync", "--dry-run", "--pull")
	if !strings.Contains(out, `"pulled":false`) {
		t.Fatalf("dry-run fetched (contract violation): %q", out)
	}
	if list := dr.mustRun(t, "list"); strings.Contains(list, "planned too") {
		t.Fatalf("dry-run applied the pull: %q", list)
	}
	// The real pull fetches and applies.
	dr.mustRun(t, "sync", "--pull")
	if list := dr.mustRun(t, "list"); !strings.Contains(list, "planned too") {
		t.Fatalf("real pull missed the planned issue: %q", list)
	}
}

func TestSyncWithoutStoreOrPointerExits3(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	h := newHarness(t) // plain dir: no store, no pointer, no repo
	h.nestedRepo(t)    // git repo, but no .issues and no pointer
	if code := h.run("sync", "--push"); code != 3 {
		t.Fatalf("sync without store exit %d, want 3", code)
	}
	if !strings.Contains(h.err.String(), "Hint:") {
		t.Fatalf("stderr = %q, want init hint", h.err.String())
	}
	// Usage errors still win over not-initialized.
	if code := h.run("sync"); code != 2 {
		t.Fatalf("sync without direction exit %d, want 2", code)
	}
}

func TestPrimeWordingIsModeAware(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	root := t.TempDir()
	remote := seedIssuesRemoteCLI(t, root, "issues")

	// File-only: git push IS the sync step; no nested wording.
	plain := newHarness(t)
	plain.env.Cwd = filepath.Join(root, "plain")
	plain.mustRun(t, "init", "--prefix", "bt")
	text := plain.mustRun(t, "prime")
	if !strings.Contains(text, "IS the sync step") {
		t.Fatalf("file-only prime lost the git-push wording: %q", firstLines(text))
	}
	if strings.Contains(text, "bleat sync") {
		t.Fatalf("file-only prime mentions nested sync: %q", firstLines(text))
	}

	// Nested: sync --push publishes issues, git push publishes code.
	nested := newHarness(t)
	nested.env.Cwd = filepath.Join(root, "nestedrepo")
	nested.nestedRepo(t)
	nested.mustRun(t, "init", "--remote", remote)
	text = nested.mustRun(t, "prime")
	if !strings.Contains(text, "Publish the issues repo: `bleat sync --push`") ||
		!strings.Contains(text, "INDEPENDENT") {
		t.Fatalf("nested prime close protocol = %q", firstLines(text))
	}
	if strings.Contains(text, "IS the sync step") {
		t.Fatalf("nested prime still says git push IS the sync: %q", firstLines(text))
	}
	if !strings.Contains(text, "mode: nested") {
		t.Fatalf("nested prime header lacks mode: %q", firstLines(text))
	}
}

func firstLines(s string) string {
	if len(s) > 400 {
		return s[:400]
	}
	return s
}

// nestedGitClone clones a finished code repo (pointer included) into a fresh
// directory, the "colleague's checkout" shape.
func nestedGitClone(t *testing.T, root, src, name string) string {
	t.Helper()
	dst := filepath.Join(root, name)
	if out, err := exec.Command("git", "clone", "-q", src, dst).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v %s", err, out)
	}
	return dst
}

func TestCanonicalModeRetired(t *testing.T) {
	// N2 (bleat-ppn0): the canonical store (--canonical, repo_id, registry,
	// D-read provenance) is gone, superseded by the nested issues repo.
	h := newHarness(t)
	h.nestedRepo(t)
	if code := h.run("init", "--canonical"); code != 2 {
		t.Fatalf("--canonical exit %d, want 2 (unknown flag)", code)
	}
	if code := h.run("init", "--prefix", "bt", "--canonical"); code != 2 {
		t.Fatalf("--canonical with prefix exit %d, want 2", code)
	}

	// A legacy config.json still carrying repo_id loads (unknown fields are
	// ignored) and a re-init drops the retired field.
	h.mustRun(t, "init", "--prefix", "bt")
	cfgPath := filepath.Join(h.env.Cwd, ".issues", "config.json")
	if err := os.WriteFile(cfgPath, []byte("{\"prefix\":\"bt\",\"repo_id\":\"legacy-uuid\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.mustRun(t, "init") // re-init: the store still loads (unknown field ignored)
	if b, err := os.ReadFile(cfgPath); err != nil || strings.Contains(string(b), "repo_id") {
		t.Fatalf("repo_id survived re-init: %s (%v)", b, err)
	}
}

func TestBLEATDirWinsOverPointerHijack(t *testing.T) {
	// The dogfood-migration bug: running `bleat init` from INSIDE a
	// nested-mode repo (pointer at the repo root) with BLEAT_DIR naming a
	// different store must target BLEAT_DIR, not re-materialize the cwd's
	// issues repo.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	t.Setenv("BLEAT_HOME", t.TempDir())
	root := t.TempDir()
	remote := seedIssuesRemoteCLI(t, root, "issues")

	// A nested-mode repo (pointer present).
	nested := newHarness(t)
	nested.env.Cwd = filepath.Join(root, "nestedrepo")
	nested.nestedRepo(t)
	nested.mustRun(t, "init", "--remote", remote)

	// A separate plain store, targeted via BLEAT_DIR from inside the nested
	// repo: init must NOT touch the nested checkout.
	target := filepath.Join(root, "elsewhere", ".issues")
	t.Setenv("BLEAT_DIR", target)
	plain := newHarness(t)
	plain.env.Cwd = nested.env.Cwd // same cwd as the nested harness
	plain.mustRun(t, "init", "--prefix", "bt")
	if _, err := os.Stat(filepath.Join(target, "config.json")); err != nil {
		t.Fatalf("BLEAT_DIR store not created: %v", err)
	}
	if out := plain.mustRun(t, "--json", "where"); !strings.Contains(out, `"prefix":"bt"`) {
		t.Fatalf("where = %q", out)
	}
	// --remote with BLEAT_DIR set is a usage error, not a silent redirect.
	if code := plain.run("init", "--remote", remote); code != 2 {
		t.Fatalf("--remote with BLEAT_DIR exit %d, want 2", code)
	}
}
