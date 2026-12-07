package bleat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/git"
)

func gitRepoStore(t *testing.T) (*Store, string, git.Git) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	g := git.ExecGit{}
	if err := g.Init(repo, false, "main"); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"user.name", "Seam Bot"}, {"user.email", "seam@example.invalid"}} {
		cmd := exec.Command("git", "-C", repo, "config", "--local", kv[0], kv[1])
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git config %s: %v: %s", kv[0], err, out)
		}
	}
	s, err := Init(filepath.Join(repo, ".issues"), "tst")
	if err != nil {
		t.Fatal(err)
	}
	return s, repo, g
}

func gitRaw(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func TestCommitOnWrite(t *testing.T) {
	s, repo, g := gitRepoStore(t)
	iss, err := s.Create(CreateSpec{Title: "committed issue"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	log := gitRaw(t, repo, "log", "--oneline")
	if !strings.Contains(log, "bleat: create "+iss.ID) {
		t.Fatalf("no create commit: %s", log)
	}
	st, err := g.Status(repo)
	if err != nil || !st.Clean {
		t.Fatalf("worktree dirty after write: %+v %v", st, err)
	}
	if tree := gitRaw(t, repo, "ls-tree", "-r", "--name-only", "HEAD"); !strings.Contains(tree, ".issues/"+iss.ID+".json") {
		t.Fatalf("issue not committed: %s", tree)
	}

	if _, err := s.AddComment(iss, "agent", "hello", time.Now()); err != nil {
		t.Fatal(err)
	}
	log = gitRaw(t, repo, "log", "--oneline")
	if !strings.Contains(log, "bleat: comment "+iss.ID) {
		t.Fatalf("no comment commit: %s", log)
	}
	if n := len(strings.Split(strings.TrimSpace(log), "\n")); n != 2 {
		t.Fatalf("want one commit per mutation, got %d: %s", n, log)
	}
}

func TestSyncPushPullAndDryRun(t *testing.T) {
	s, repo, g := gitRepoStore(t)
	// The first commit must exist before a branch can be pushed.
	if _, err := s.Create(CreateSpec{Title: "initial"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(filepath.Dir(repo), "remote.git")
	if err := g.Init(bare, true, "main"); err != nil {
		t.Fatal(err)
	}
	url := "file://" + bare
	gitRaw(t, repo, "remote", "add", "origin", url)
	if err := g.Push(repo, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	gitRaw(t, repo, "fetch", "origin")
	gitRaw(t, repo, "branch", "--set-upstream-to=origin/main", "main")

	// A second committed mutation leaves one commit to push.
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
	before := gitRaw(t, bare, "rev-parse", "HEAD")
	if strings.TrimSpace(before) != strings.TrimSpace(gitRaw(t, repo, "rev-parse", "HEAD~1")) {
		t.Fatal("dry run moved the remote")
	}

	res, err := s.Sync("push", "origin", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pushed || res.Direction != "push" || res.Remote != "origin" {
		t.Fatalf("push result = %+v", res)
	}
	clone := filepath.Join(filepath.Dir(repo), "clone")
	if err := g.Clone(url, clone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(clone, ".issues", iss.ID+".json")); err != nil {
		t.Fatalf("issue not in remote clone: %v", err)
	}

	// Another writer pushes a new issue; pull brings it into the store.
	other := filepath.Join(filepath.Dir(repo), "other")
	if err := g.Clone(url, other); err != nil {
		t.Fatal(err)
	}
	gitRaw(t, other, "config", "--local", "user.name", "Other Bot")
	gitRaw(t, other, "config", "--local", "user.email", "other@example.invalid")
	otherStore, err := Init(filepath.Join(other, ".issues"), "tst")
	if err != nil {
		t.Fatal(err)
	}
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
