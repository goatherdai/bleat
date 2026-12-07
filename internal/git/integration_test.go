package git

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var bot = Author{Name: "bleat seam bot", Email: "seam@example.invalid"}

// Real-git integration tests. Every repo lives under t.TempDir(), i.e.
// outside the working tree, so running these never dirties the source repo.

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	// Test repos are fresh and do not inherit the repo's .gitattributes.
	// Windows defaults to core.autocrlf=true, which rewrites the LF issue
	// files to CRLF on checkout and breaks byte-exact assertions. Force LF
	// for every git command in this test (adapter AND rawGit helpers).
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
}

func rawGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := rawGitErr(dir, args...)
	if err != nil {
		t.Fatalf("raw git %v in %s: %v\n%s", args, dir, err, out)
	}
	return out
}

func rawGitErr(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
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

// seedRemote creates a bare remote plus a canonical clone whose first commit
// carries .issues/config.json. It returns the file:// URL and clone path.
func seedRemote(t *testing.T, g Git, root string) (string, string) {
	t.Helper()
	bare := filepath.Join(root, "remote.git")
	if err := g.Init(bare, true, "main"); err != nil {
		t.Fatal(err)
	}
	url := "file://" + bare
	canonical := filepath.Join(root, "central", "clone")
	if err := g.Clone(url, canonical); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(canonical, ".issues", "config.json"),
		"{\"prefix\":\"tst\",\"repo_id\":\"uuid-1\"}\n")
	if sha, err := g.CommitAll(canonical, "init: config", bot); err != nil || sha == "" {
		t.Fatalf("init commit sha=%q err=%v", sha, err)
	}
	if err := g.Push(canonical, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	return url, canonical
}

func TestExecGitOpsIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}

	bare := filepath.Join(root, "remote.git")
	if err := g.Init(bare, true, "main"); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, "work")
	if err := g.Init(work, false, "main"); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(work, "a.txt"), "one\n")
	sha1, err := g.CommitAll(work, "first", bot)
	if err != nil || sha1 == "" {
		t.Fatalf("CommitAll = %q, %v", sha1, err)
	}
	got, err := g.RevParse(work, "HEAD")
	if err != nil || got != sha1 {
		t.Fatalf("RevParse = %q, want %q (%v)", got, sha1, err)
	}
	br, err := g.CurrentBranch(work)
	if err != nil || br != "main" {
		t.Fatalf("CurrentBranch = %q, %v", br, err)
	}
	st, err := g.Status(work)
	if err != nil || !st.Clean || st.HasUpstream {
		t.Fatalf("Status = %+v, %v", st, err)
	}

	// Idempotent no-op: message is on stdout, must still be ("", nil).
	sha, err := g.CommitAll(work, "empty", bot)
	if err != nil || sha != "" {
		t.Fatalf("no-op CommitAll = %q, %v", sha, err)
	}

	url := "file://" + bare
	if err := g.Push(work, url, "main"); err != nil {
		t.Fatal(err)
	}
	rawGit(t, work, "remote", "add", "origin", url)
	rawGit(t, work, "fetch", "origin")
	rawGit(t, work, "branch", "--set-upstream-to=origin/main", "main")
	st, err = g.Status(work)
	if err != nil || !st.HasUpstream || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("Status after push = %+v, %v", st, err)
	}

	writeFile(t, filepath.Join(work, "a.txt"), "two\n")
	sha2, err := g.CommitAll(work, "second", bot)
	if err != nil {
		t.Fatal(err)
	}
	st, _ = g.Status(work)
	if st.Ahead != 1 || st.Behind != 0 {
		t.Fatalf("ahead/behind = %d/%d, want 1/0", st.Ahead, st.Behind)
	}
	if err := g.Push(work, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	st, _ = g.Status(work)
	if st.Ahead != 0 {
		t.Fatalf("ahead after push = %d, want 0", st.Ahead)
	}

	// A second clone advances the remote; behind is stale until Fetch.
	other := filepath.Join(root, "other")
	if err := g.Clone(url, other); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(other, "b.txt"), "bee\n")
	if _, err := g.CommitAll(other, "other commit", bot); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(other, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if err := g.Fetch(work, "origin"); err != nil {
		t.Fatal(err)
	}
	st, _ = g.Status(work)
	if st.Behind != 1 || st.Ahead != 0 {
		t.Fatalf("after Fetch ahead/behind = %d/%d, want 0/1", st.Ahead, st.Behind)
	}

	rawGit(t, work, "checkout", "--detach")
	if _, err := g.CurrentBranch(work); !isKind(err, KindDetachedHead) {
		t.Fatalf("CurrentBranch detached error = %v, want KindDetachedHead", err)
	}
	st, err = g.Status(work)
	if err != nil || !st.Detached || st.Branch != "" {
		t.Fatalf("detached Status = %+v, %v", st, err)
	}
	got, err = g.RevParse(work, "HEAD")
	if err != nil || got != sha2 {
		t.Fatalf("detached RevParse = %q, want %q (%v)", got, sha2, err)
	}
}

func isKind(err error, want Kind) bool {
	var ge *Error
	return errors.As(err, &ge) && ge.Kind == want
}

func TestNeutralErrorMappingIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}

	// Must be OUTSIDE any repo: git status succeeds in a subdirectory of a repo.
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Status(plain); !isKind(err, KindNotARepo) {
		t.Fatalf("plain dir Status error = %v, want KindNotARepo", err)
	}

	url, _ := seedRemote(t, g, root)
	clone := filepath.Join(root, "clone")
	if err := g.Clone(url, clone); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(clone, "no-such-remote", "main"); !isKind(err, KindNoRemote) {
		t.Fatalf("bad remote error = %v, want KindNoRemote", err)
	}

	lonely := filepath.Join(root, "lonely")
	if err := g.Init(lonely, false, "main"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(lonely, "x"), "x")
	if _, err := g.CommitAll(lonely, "x", bot); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(lonely, "", ""); !isKind(err, KindNoRemote) {
		t.Fatalf("empty destination error = %v, want KindNoRemote", err)
	}

	writeFile(t, filepath.Join(clone, ".issues", "config.json"),
		readFile(t, filepath.Join(clone, ".issues", "config.json"))+" ")
	if err := g.PullRebase(clone, "origin", "main", bot); !isKind(err, KindDirty) {
		t.Fatalf("dirty rebase error = %v, want KindDirty", err)
	}

	// No *exec.ExitError may escape the seam.
	var ee *exec.ExitError
	err := g.Push(clone, "no-such-remote", "main")
	if errors.As(err, &ee) {
		t.Fatalf("exec.ExitError leaked: %v", err)
	}
}

func TestCanonicalNoDirtyFlowIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}
	url, canonical := seedRemote(t, g, root)

	// Dev clone = a session checkout. All writes go to the canonical clone.
	dev := filepath.Join(root, "dev")
	if err := g.Clone(url, dev); err != nil {
		t.Fatal(err)
	}
	issue := "{\n  \"id\": \"tst-aaaa\",\n  \"status\": \"open\",\n  \"title\": \"from dev\"\n}\n"
	writeFile(t, filepath.Join(canonical, ".issues", "tst-aaaa.json"), issue)
	if sha, err := g.CommitAll(canonical, "create tst-aaaa", bot); err != nil || sha == "" {
		t.Fatalf("canonical commit sha=%q err=%v", sha, err)
	}

	st, err := g.Status(dev)
	if err != nil || !st.Clean {
		t.Fatalf("dev not clean: %+v, %v", st, err)
	}
	if porcelain := rawGit(t, dev, "status", "--porcelain"); porcelain != "" {
		t.Fatalf("NO-DIRTY VIOLATION: dev porcelain %q", porcelain)
	}

	if err := g.Push(canonical, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	clone2 := filepath.Join(root, "clone2")
	if err := g.Clone(url, clone2); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(clone2, ".issues", "tst-aaaa.json")); got != issue {
		t.Fatalf("clone2 issue mismatch: %q", got)
	}
	if err := g.PullRebase(dev, "origin", "main", bot); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dev, ".issues", "tst-aaaa.json")); got != issue {
		t.Fatalf("dev did not see issue after pull: %q", got)
	}
	st, _ = g.Status(dev)
	if !st.Clean {
		t.Fatalf("dev dirty after pull: %+v", st)
	}
}

func TestConcurrentWritersNoLossIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}
	url, _ := seedRemote(t, g, root)

	a, b := filepath.Join(root, "writerA"), filepath.Join(root, "writerB")
	for _, d := range []string{a, b} {
		if err := g.Clone(url, d); err != nil {
			t.Fatal(err)
		}
	}
	jsonA := "{\"id\":\"tst-aaaa\",\"title\":\"from A\"}\n"
	jsonB := "{\"id\":\"tst-bbbb\",\"title\":\"from B\"}\n"
	writeFile(t, filepath.Join(a, ".issues", "tst-aaaa.json"), jsonA)
	if _, err := g.CommitAll(a, "create A", bot); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(b, ".issues", "tst-bbbb.json"), jsonB)
	shaB, err := g.CommitAll(b, "create B", bot)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Push(a, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(b, "origin", "main"); !isKind(err, KindNonFastForward) {
		t.Fatalf("second push error = %v, want KindNonFastForward", err)
	}

	sha2, err := PushWithRetry(g, b, "origin", "main", bot)
	if err != nil || sha2 == shaB {
		t.Fatalf("PushWithRetry = %q, %v (original %q)", sha2, err, shaB)
	}

	check := filepath.Join(root, "check")
	if err := g.Clone(url, check); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(check, ".issues", "tst-aaaa.json")); got != jsonA {
		t.Fatalf("issue A lost: %q", got)
	}
	if got := readFile(t, filepath.Join(check, ".issues", "tst-bbbb.json")); got != jsonB {
		t.Fatalf("issue B lost: %q", got)
	}
	log := rawGit(t, check, "log", "--oneline")
	if lines := strings.Split(strings.TrimSpace(log), "\n"); len(lines) != 3 {
		t.Fatalf("want 3 linear commits, got:\n%s", log)
	}
	if err := g.PullRebase(a, "origin", "main", bot); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(a, ".issues", "tst-bbbb.json")); got != jsonB {
		t.Fatalf("writer A did not converge: %q", got)
	}
}

func TestConflictAbortNoLossIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}
	url, _ := seedRemote(t, g, root)

	a, b := filepath.Join(root, "writerA"), filepath.Join(root, "writerB")
	for _, d := range []string{a, b} {
		if err := g.Clone(url, d); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(a, ".issues", "tst-same.json"), "{\"v\":\"A\"}\n")
	if _, err := g.CommitAll(a, "A edits same", bot); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(b, ".issues", "tst-same.json"), "{\"v\":\"B\"}\n")
	shaB, err := g.CommitAll(b, "B edits same", bot)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Push(a, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(b, "origin", "main"); !isKind(err, KindNonFastForward) {
		t.Fatalf("push error = %v, want KindNonFastForward", err)
	}
	if err := g.PullRebase(b, "origin", "main", bot); !isKind(err, KindConflict) {
		t.Fatalf("rebase error = %v, want KindConflict", err)
	}
	if err := g.AbortRebase(b); err != nil {
		t.Fatal(err)
	}
	st, err := g.Status(b)
	if err != nil || !st.Clean {
		t.Fatalf("post-abort status = %+v, %v", st, err)
	}
	got, err := g.RevParse(b, "HEAD")
	if err != nil || got != shaB {
		t.Fatalf("post-abort HEAD = %q, want %q (%v)", got, shaB, err)
	}
	if content := readFile(t, filepath.Join(b, ".issues", "tst-same.json")); content != "{\"v\":\"B\"}\n" {
		t.Fatalf("B's content lost after abort: %q", content)
	}
}

func TestCommitPathsScopedAndLoadAuthorIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}
	repo := filepath.Join(root, "repo")
	if err := g.Init(repo, false, "main"); err != nil {
		t.Fatal(err)
	}

	// Empty LOCAL values override any global git identity for this repo.
	rawGit(t, repo, "config", "--local", "user.name", "")
	rawGit(t, repo, "config", "--local", "user.email", "")
	if _, err := LoadAuthor(repo); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("LoadAuthor with no identity = %v, want ErrNoIdentity", err)
	}

	const name, email = "Seam Bot", "seam@example.invalid"
	rawGit(t, repo, "config", "--local", "user.name", name)
	rawGit(t, repo, "config", "--local", "user.email", email)
	author, err := LoadAuthor(repo)
	if err != nil || author.Name != name || author.Email != email {
		t.Fatalf("LoadAuthor = %+v, %v", author, err)
	}

	writeFile(t, filepath.Join(repo, ".issues", "tst-aaaa.json"), "{\"id\":\"tst-aaaa\"}\n")
	writeFile(t, filepath.Join(repo, "unrelated.txt"), "must not be committed\n")
	sha, err := g.CommitPaths(repo, []string{".issues/"}, "scoped commit", author)
	if err != nil || sha == "" {
		t.Fatalf("CommitPaths = %q, %v", sha, err)
	}

	st, err := g.Status(repo)
	if err != nil {
		t.Fatal(err)
	}
	untracked := false
	for _, entry := range st.Entries {
		if entry == "?? unrelated.txt" {
			untracked = true
		}
	}
	if !untracked {
		t.Fatalf("unrelated file was staged/committed: entries %q", st.Entries)
	}
	tree := rawGit(t, repo, "ls-tree", "-r", "--name-only", "HEAD")
	if !strings.Contains(tree, ".issues/tst-aaaa.json") || strings.Contains(tree, "unrelated.txt") {
		t.Fatalf("committed tree = %q", tree)
	}
}

func TestEmptyClonePullIntegration(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	g := ExecGit{}
	bare := filepath.Join(root, "remote.git")
	if err := g.Init(bare, true, "main"); err != nil {
		t.Fatal(err)
	}
	url := "file://" + bare
	dev := filepath.Join(root, "dev")
	if err := g.Clone(url, dev); err != nil {
		t.Fatal(err)
	}
	canonical := filepath.Join(root, "canonical")
	if err := g.Clone(url, canonical); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(canonical, ".issues", "config.json"), "{\"prefix\":\"tst\"}\n")
	if _, err := g.CommitAll(canonical, "init", bot); err != nil {
		t.Fatal(err)
	}
	if err := g.Push(canonical, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if err := g.PullRebase(dev, "origin", "main", bot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dev, ".issues", "config.json")); err != nil {
		t.Fatalf("pull reported success but config missing: %v", err)
	}
}
