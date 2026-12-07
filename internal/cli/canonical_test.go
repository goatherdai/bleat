package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goatherdai/bleat/internal/cli"
	"github.com/goatherdai/bleat/internal/store"
)

func gitCLI(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func runCLI(t *testing.T, cwd string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := &cli.Env{Stdout: &out, Stderr: &errb, Cwd: cwd, Actor: "tester"}
	code := cli.Run(args, env)
	return code, out.String(), errb.String()
}

func TestInitCanonicalFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)

	// A git repo opts into canonical mode.
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCLI(t, repo, "init", "--initial-branch=main", "-q")
	gitCLI(t, repo, "config", "--local", "user.name", "CLI Bot")
	gitCLI(t, repo, "config", "--local", "user.email", "cli@example.invalid")

	code, out, errb := runCLI(t, repo, "init", "--canonical", "--prefix", "bt")
	if code != 0 {
		t.Fatalf("init --canonical exit %d: %s%s", code, out, errb)
	}
	cfgB, err := os.ReadFile(filepath.Join(repo, ".issues", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfgB), `"repo_id"`) {
		t.Fatalf("config lacks repo_id: %s", cfgB)
	}
	reg, err := store.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Repos) != 1 {
		t.Fatalf("registry = %d entries, want 1", len(reg.Repos))
	}

	// A non-git dir falls back to file-only without error.
	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errb = runCLI(t, plain, "init", "--canonical", "--prefix", "bt")
	if code != 0 {
		t.Fatalf("non-git --canonical exit %d: %s%s", code, out, errb)
	}
	if cfgB, _ := os.ReadFile(filepath.Join(plain, ".issues", "config.json")); strings.Contains(string(cfgB), `"repo_id"`) {
		t.Fatalf("non-git store got a repo_id: %s", cfgB)
	}
}
