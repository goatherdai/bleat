package bleat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// Regression for bleat-wa4q: in canonical mode, sync must push/pull the
// canonical clone (where writes commit), not the local checkout.
func TestCanonicalSyncTargetsClone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)

	repo := gitRepo(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	if out, err := exec.Command("git", "init", "--bare", "--initial-branch=main", "-q", bare).CombinedOutput(); err != nil {
		t.Fatalf("bare init: %v %s", err, out)
	}
	gitRaw(t, repo, "remote", "add", "origin", "file://"+bare)

	s, err := InitCanonical(filepath.Join(repo, ".issues"), "bt", false)
	if err != nil {
		t.Fatal(err)
	}
	iss, err := s.Create(CreateSpec{Title: "synced from canonical"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reg, err := store.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	var cloneRoot string
	for _, e := range reg.Repos {
		cloneRoot = e.Path
	}
	if got := gitRaw(t, cloneRoot, "log", "--oneline"); !strings.Contains(got, "bleat: create "+iss.ID) {
		t.Fatalf("canonical clone lacks the create commit:\n%s", got)
	}

	res, err := s.Sync("push", "origin", false)
	if err != nil || !res.Pushed || res.Direction != "push" {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	if got := gitRaw(t, bare, "log", "--oneline"); !strings.Contains(got, "bleat: create "+iss.ID) {
		t.Fatalf("bare remote did not receive the canonical commit:\n%s", got)
	}

	second := filepath.Join(t.TempDir(), "second")
	if out, err := exec.Command("git", "clone", "-q", "-b", "main", "file://"+bare, second).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(second, ".issues", iss.ID+".json")); err != nil {
		t.Fatalf("second clone missing issue: %v", err)
	}
	if st := gitRaw(t, repo, "status", "--porcelain"); st != "" {
		t.Fatalf("local worktree dirty: %q", st)
	}
}
