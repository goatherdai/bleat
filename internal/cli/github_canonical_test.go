package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// --- canonical-mode push fixtures ------------------------------------------

// runGit executes git in dir; any failure fails the test. Returns stdout.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v %s", args, dir, err, errb.String())
	}
	return out.String()
}

// canonGHEnv is a canonical-managed push world: a dev checkout (a git repo
// whose committed .issues/ carries a repo_id), a canonical clone registered
// under BLEAT_HOME (built the way setupCanonical's fresh-init path builds it:
// git init + .issues/ + inherited identity), one local-only and one
// canonical-only issue, and the fake GitHub API.
type canonGHEnv struct {
	f         *fakeGH
	e         *Env
	local     *store.Store // the dev checkout's store (canonical-managed)
	canon     *store.Store // handle on the canonical clone's store
	devDir    string
	canonRoot string
}

func newCanonGHEnv(t *testing.T) *canonGHEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	f := newFakeGH(t)

	devDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, devDir, "init", "--initial-branch=main", "-q")
	runGit(t, devDir, "config", "user.name", "CLI Bot")
	runGit(t, devDir, "config", "user.email", "cli@example.invalid")

	local, err := store.Init(filepath.Join(devDir, store.DirName), "bt")
	if err != nil {
		t.Fatalf("init dev store: %v", err)
	}
	// Seed the local-only issue while the store is still file-only: once the
	// repo_id + registry entry exist, Save redirects to the canonical clone.
	seedGH(t, local, "bt-local", "Local only", nil)
	repoID, err := local.EnsureRepoID()
	if err != nil {
		t.Fatalf("ensure repo_id: %v", err)
	}

	// Canonical clone, built the way materializeClone does when the repo has
	// no origin remote: a fresh git init plus an empty .issues/ (ExecGit.Init
	// creates the directory before `git init`).
	canonRoot := filepath.Join(home, "stores", repoID)
	if err := os.MkdirAll(canonRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, canonRoot, "init", "--initial-branch=main", "-q")
	runGit(t, canonRoot, "config", "user.name", "CLI Bot")
	runGit(t, canonRoot, "config", "user.email", "cli@example.invalid")
	canonIssues := filepath.Join(canonRoot, store.DirName)
	if err := os.MkdirAll(canonIssues, 0o755); err != nil {
		t.Fatal(err)
	}
	canon, err := store.Init(canonIssues, "bt")
	if err != nil {
		t.Fatalf("init canonical store: %v", err)
	}
	seedGH(t, canon, "bt-canonical", "Canonical only", nil)

	reg := &store.Registry{Repos: map[string]store.RepoEntry{repoID: {Path: canonRoot}}}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}

	// The repo_id travels with the repo: commit the dev checkout's initial
	// .issues/ so the clean-worktree assertions below are meaningful.
	runGit(t, devDir, "add", "-A")
	runGit(t, devDir, "commit", "-q", "-m", "bleat: init")

	e := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Cwd: devDir, Actor: "tester", Store: local}
	return &canonGHEnv{f: f, e: e, local: local, canon: canon, devDir: devDir, canonRoot: canonRoot}
}

// changedNames diffs a dirSnapshot against the current directory, returning
// the names of new, modified, or removed files.
func changedNames(t *testing.T, dir string, before map[string]time.Time) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	seen := map[string]bool{}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		seen[e.Name()] = true
		if mt, ok := before[e.Name()]; !ok || !fi.ModTime().Equal(mt) {
			out = append(out, e.Name())
		}
	}
	for name := range before {
		if !seen[name] {
			out = append(out, name)
		}
	}
	return out
}

// TestGithubCanonicalDryRun: the merged read puts the canonical-only issue in
// the plan, and --dry-run still writes NOTHING anywhere — no mutating GitHub
// request, no local store file, no canonical store file.
func TestGithubCanonicalDryRun(t *testing.T) {
	ce := newCanonGHEnv(t)
	localWrites, canonWrites := ce.local.Writes, ce.canon.Writes
	localSnap := dirSnapshot(t, filepath.Join(ce.devDir, store.DirName))
	canonSnap := dirSnapshot(t, filepath.Join(ce.canonRoot, store.DirName))

	if code := driveGH(t, ce.e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, ce.e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(ce.e.Stdout.(*bytes.Buffer).String()))
	if rep["dry_run"] != true {
		t.Fatalf("census = %v", rep)
	}
	kinds := actionKinds(t, rep)
	if len(kinds) != 2 || kinds["bt-local"] != "create" || kinds["bt-canonical"] != "create" {
		t.Fatalf("plan = %v, want both issues planned as create", kinds)
	}
	if rep["would_create"] != float64(2) {
		t.Fatalf("would_create = %v", rep["would_create"])
	}
	if ce.f.mutating != 0 {
		t.Fatalf("dry-run issued %d mutating request(s)", ce.f.mutating)
	}
	if ce.local.Writes != localWrites || ce.canon.Writes != canonWrites {
		t.Fatalf("dry-run wrote store files: local +%d canonical +%d",
			ce.local.Writes-localWrites, ce.canon.Writes-canonWrites)
	}
	if changed := dirChanged(t, filepath.Join(ce.devDir, store.DirName), localSnap); changed != "" {
		t.Fatalf("dry-run changed the dev checkout: %s", changed)
	}
	if changed := dirChanged(t, filepath.Join(ce.canonRoot, store.DirName), canonSnap); changed != "" {
		t.Fatalf("dry-run changed the canonical clone: %s", changed)
	}
}

// TestGithubCanonicalPush: bookmarks land in the CANONICAL clone (external_ref
// + metadata.sync) and are committed there ("bleat: github push"), while the
// dev worktree stays clean — its copy of the local-only issue is never
// written. A second push is a full skip and adds no commit.
func TestGithubCanonicalPush(t *testing.T) {
	ce := newCanonGHEnv(t)
	localWrites := ce.local.Writes
	canonIssues := filepath.Join(ce.canonRoot, store.DirName)
	canonSnap := dirSnapshot(t, canonIssues)

	if code := driveGH(t, ce.e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, ce.e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(ce.e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(2) || rep["updated"] != float64(0) || rep["skipped"] != float64(0) {
		t.Fatalf("report counts = %v", rep)
	}

	// The plan runs in merged-read order (sorted by id), so bt-canonical got
	// remote #1 and bt-local #2. Both bookmarks live in the canonical clone:
	// the local-only issue is copied there as canonical-authoritative content.
	for id, num := range map[string]int{"bt-canonical": 1, "bt-local": 2} {
		got, err := ce.canon.Load(id)
		if err != nil {
			t.Fatalf("canonical load %s: %v", id, err)
		}
		sync, ok := got.GetSync()
		if !ok || sync.Hash == "" {
			t.Fatalf("%s: no sync bookmark in the canonical clone (%+v)", id, sync)
		}
		if sync.Provider != "github" || sync.Repo != "acme/widget" || sync.Number != num {
			t.Fatalf("%s: sync identity = %+v, want github acme/widget #%d", id, sync, num)
		}
		if want := fmt.Sprintf("https://github.com/acme/widget/issues/%d", num); got.ExternalRef != want {
			t.Fatalf("%s: external_ref = %q, want %q", id, got.ExternalRef, want)
		}
	}

	// The dev checkout was never written: its copy of the local-only issue
	// carries no bookmark, the store wrote nothing locally, and the worktree
	// is clean (the no-dirty guarantee).
	dev, err := ce.local.Load("bt-local")
	if err != nil {
		t.Fatal(err)
	}
	devSync, devHasSync := dev.GetSync()
	if devHasSync || dev.ExternalRef != "" {
		t.Fatalf("dev checkout was written: external_ref=%q sync=%v", dev.ExternalRef, devSync)
	}
	if ce.local.Writes != localWrites {
		t.Fatalf("local store wrote %d file(s)", ce.local.Writes-localWrites)
	}
	if out := runGit(t, ce.devDir, "status", "--porcelain"); out != "" {
		t.Fatalf("dev worktree dirty:\n%s", out)
	}

	// The canonical clone is committed and clean: one commit-on-write for the
	// push, created on the unborn branch (fresh-init clone path).
	if out := runGit(t, ce.canonRoot, "status", "--porcelain"); out != "" {
		t.Fatalf("canonical clone dirty:\n%s", out)
	}
	if msgs := strings.TrimSpace(runGit(t, ce.canonRoot, "log", "--format=%s")); msgs != "bleat: github push" {
		t.Fatalf("canonical commits = %q", msgs)
	}
	// Exactly the two issue files were written canonically (Save redirects to
	// the write store; the dev checkout's own copies are untouched).
	changed := changedNames(t, canonIssues, canonSnap)
	if len(changed) != 2 {
		t.Fatalf("canonical clone changed %d file(s) (%v), want 2", len(changed), changed)
	}
	for _, id := range []string{"bt-canonical", "bt-local"} {
		if !strings.Contains(changed[0], id) && !strings.Contains(changed[1], id) {
			t.Fatalf("canonical clone did not write %s: changed = %v", id, changed)
		}
	}

	// Idempotence: the second push reads the merged store WITH bookmarks, so
	// it is a full skip that exits 0, writes nothing, adds no commit, and
	// leaves both worktrees clean.
	ce.e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, ce.e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, ce.e.Stderr.(*bytes.Buffer).String())
	}
	rep2 := decodeEnvelope(t, strings.TrimSpace(ce.e.Stdout.(*bytes.Buffer).String()))
	if rep2["created"] != float64(0) || rep2["updated"] != float64(0) || rep2["skipped"] != float64(2) {
		t.Fatalf("second-push counts = %v", rep2)
	}
	if out := runGit(t, ce.devDir, "status", "--porcelain"); out != "" {
		t.Fatalf("dev worktree dirty after re-push:\n%s", out)
	}
	if out := runGit(t, ce.canonRoot, "status", "--porcelain"); out != "" {
		t.Fatalf("canonical clone dirty after re-push:\n%s", out)
	}
	if n := strings.Count(strings.TrimSpace(runGit(t, ce.canonRoot, "log", "--format=%s")), "\n") + 1; n != 1 {
		t.Fatalf("re-push added a commit: %d commit(s)", n)
	}
}
