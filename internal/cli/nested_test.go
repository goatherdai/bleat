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
