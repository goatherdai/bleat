package bleat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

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

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

func TestInitCanonical(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)

	// Non-git dir -> file-only.
	plain := filepath.Join(t.TempDir(), "plain", ".issues")
	s, err := InitCanonical(plain, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _ := s.Config(); cfg.RepoID != "" {
		t.Fatalf("non-git repo_id = %q, want empty", cfg.RepoID)
	}

	// Git repo -> canonical.
	repo := gitRepo(t)
	dir := filepath.Join(repo, ".issues")
	s, err = InitCanonical(dir, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RepoID == "" {
		t.Fatal("git repo got no repo_id")
	}

	reg, err := store.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := reg.Repos[cfg.RepoID]
	if !ok {
		t.Fatalf("repo-id %s not registered", cfg.RepoID)
	}
	cloneRoot := filepath.Join(home, ".bleat", "stores", cfg.RepoID)
	if entry.Path != cloneRoot {
		t.Fatalf("entry path = %s, want %s", entry.Path, cloneRoot)
	}
	if _, err := os.Stat(cloneRoot); err != nil {
		t.Fatalf("canonical clone missing: %v", err)
	}
	if !git.IsRepo(cloneRoot) {
		t.Fatal("canonical clone is not a git repo")
	}

	// config committed, worktree clean.
	if log := gitOut(t, repo, "log", "--oneline"); !strings.Contains(log, "bleat: init") {
		t.Fatalf("no init commit:\n%s", log)
	}
	if st := gitOut(t, repo, "status", "--porcelain"); st != "" {
		t.Fatalf("worktree dirty: %q", st)
	}

	// Re-init idempotent.
	s2, err := InitCanonical(dir, "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2, _ := s2.Config(); cfg2.RepoID != cfg.RepoID {
		t.Fatalf("repo_id changed: %s -> %s", cfg.RepoID, cfg2.RepoID)
	}
	if reg2, _ := store.LoadRegistry(); len(reg2.Repos) != 1 {
		t.Fatalf("registry grew to %d entries", len(reg2.Repos))
	}
}
