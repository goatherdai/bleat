package bleat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goatherdai/bleat/internal/git"
)

// gitRepo creates a real git repo with a configured identity, the base for
// git-aware tests (nested materialization, sync, worktrees).
func gitRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	g := git.ExecGit{}
	if err := g.Init(repo, false, "main"); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"user.name", "Init Bot"}, {"user.email", "init@example.invalid"}} {
		cmd := exec.Command("git", "-C", repo, "config", "--local", kv[0], kv[1])
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git config %s: %v %s", kv[0], err, out)
		}
	}
	return repo
}

// gitOut runs git -C dir, failing the test on error, and returns its output.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

var _ = os.Getenv // keep os linked while helpers evolve

// normEOL strips CR so content comparisons are independent of git's
// autocrlf worktree rewriting on windows.
func normEOL(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}
