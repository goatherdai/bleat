package bleat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// nestedRepoStore builds the N4+ git-native shape: a code repo whose .issues/
// is a checkout of its own seeded issues repo. Returns the facade store, the
// code repo path, the exec adapter and the issues bare remote's file:// URL.
func nestedRepoStore(t *testing.T) (*Store, string, git.Git, string) {
	t.Helper()
	t.Setenv("BLEAT_HOME", t.TempDir())
	root := t.TempDir()
	g := git.ExecGit{}

	// A bare issues remote seeded with a config commit (so clones track main).
	bare := filepath.Join(root, "issues.git")
	if err := g.Init(bare, true, "main"); err != nil {
		t.Fatal(err)
	}
	url := "file://" + bare
	seed := filepath.Join(root, "seed")
	if err := g.Clone(url, seed); err != nil {
		t.Fatal(err)
	}
	bot := git.Author{Name: "Seed Bot", Email: "seed@example.invalid"}
	if err := os.WriteFile(filepath.Join(seed, "config.json"),
		[]byte("{\n  \"prefix\": \"tst\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CommitAll(seed, "seed config", bot); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(seed, "origin", "main"); err != nil {
		t.Fatal(err)
	}

	repo := gitRepo(t)
	s, err := InitNested(repo, url, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return s, repo, g, url
}

func gitRaw(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

// TestCommitOnWrite: one scoped commit per mutation, inside the ISSUES repo —
// never the code repo.
func TestCommitOnWrite(t *testing.T) {
	s, repo, _, _ := nestedRepoStore(t)
	issues := s.Dir()

	iss, err := s.Create(CreateSpec{Title: "committed issue"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	log := gitRaw(t, issues, "log", "--oneline")
	if !strings.Contains(log, "bleat: create "+iss.ID) {
		t.Fatalf("no create commit: %s", log)
	}
	if st := gitRaw(t, issues, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("issues worktree dirty after write: %q", st)
	}
	if tree := gitRaw(t, issues, "ls-tree", "-r", "--name-only", "HEAD"); !strings.Contains(tree, iss.ID+".json") {
		t.Fatalf("issue not committed: %s", tree)
	}
	// The CODE repo never sees issue churn.
	if st := gitRaw(t, repo, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("code repo dirty after issue write: %q", st)
	}

	if _, err := s.AddComment(iss, "agent", "hello", time.Now()); err != nil {
		t.Fatal(err)
	}
	log = gitRaw(t, issues, "log", "--oneline")
	if !strings.Contains(log, "bleat: comment "+iss.ID) {
		t.Fatalf("no comment commit: %s", log)
	}
	creates := strings.Count(log, "bleat: create ") + strings.Count(log, "bleat: comment ")
	if creates != 2 {
		t.Fatalf("want one commit per mutation, got %d: %s", creates, log)
	}
}

// TestSyncPushPullAndDryRun: sync moves the ISSUES repo only; a second
// checkout of the same issues repo is the "other writer".
func TestSyncPushPullAndDryRun(t *testing.T) {
	s, repo, g, url := nestedRepoStore(t)
	issues := s.Dir()
	preCreate := strings.TrimSpace(gitRaw(t, issues, "rev-parse", "origin/main"))

	iss, err := s.Create(CreateSpec{Title: "pushed issue"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Dry run reports the pending push but changes nothing.
	dry, err := s.Sync("push", "origin", true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || !dry.Pushed || dry.Before != dry.After {
		t.Fatalf("dry run = %+v", dry)
	}
	if got := strings.TrimSpace(gitRaw(t, issues, "rev-parse", "origin/main")); got != preCreate {
		t.Fatalf("dry run moved the remote: %s != %s", got, preCreate)
	}

	res, err := s.Sync("push", "origin", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pushed || res.Direction != "push" || res.Remote != "origin" {
		t.Fatalf("push result = %+v", res)
	}
	// A fresh clone of the ISSUES repo sees the issue file.
	clone := filepath.Join(filepath.Dir(repo), "issues-clone")
	if err := g.Clone(url, clone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(clone, iss.ID+".json")); err != nil {
		t.Fatalf("issue not in remote clone: %v", err)
	}
	if st := gitRaw(t, repo, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("code repo dirty after sync: %q", st)
	}

	// Another checkout of the same issues repo pushes a new issue; pull
	// brings it into the store.
	other := filepath.Join(filepath.Dir(repo), "other")
	if err := g.Clone(url, other); err != nil {
		t.Fatal(err)
	}
	gitRaw(t, other, "config", "--local", "user.name", "Other Bot")
	gitRaw(t, other, "config", "--local", "user.email", "other@example.invalid")
	otherStore := &Store{s: &store.Store{Dir: other}}
	otherIss, err := otherStore.Create(CreateSpec{Title: "from other"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherStore.Sync("push", "origin", false); err != nil {
		t.Fatal(err)
	}
	pull, err := s.Sync("pull", "origin", false)
	if err != nil {
		t.Fatal(err)
	}
	if !pull.Pulled {
		t.Fatalf("pull result = %+v", pull)
	}
	got, err := s.Load(otherIss.ID)
	if err != nil || got.Title != "from other" {
		t.Fatalf("pulled issue = %+v, %v", got, err)
	}
}

func TestSyncEnvelopeAndDirection(t *testing.T) {
	r := SyncResult{
		After: "a", Before: "b", Branch: "main", Direction: "push",
		DryRun: true, Pushed: true, Remote: "origin",
	}
	want := `{"after":"a","before":"b","branch":"main","direction":"push","dry_run":true,"pulled":false,"pushed":true,"remote":"origin"}`
	if got := SyncJSON(r); got != want {
		t.Fatalf("SyncJSON = %s, want %s", got, want)
	}
	if _, err := Sync("/nonexistent", "", "", false); err == nil {
		t.Fatal("empty direction accepted")
	}
}
