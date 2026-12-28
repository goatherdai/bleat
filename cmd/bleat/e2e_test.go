package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// buildBinary compiles the bleat binary once into t.TempDir() and returns its
// path. The test drives the REAL binary (not cli.Run) so the built artifact is
// exercised end-to-end, including the git-aware commit/sync path.
func buildBinary(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available:", err)
	}
	bin := filepath.Join(t.TempDir(), "bleat")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "github.com/goatherdai/bleat/cmd/bleat")
	cmd.Dir = moduleRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// moduleRoot walks up from the test's working directory to the go.mod.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

type e2e struct {
	t      *testing.T
	bin    string
	root   string
	repo   string
	remote string
	env    []string
}

// gitIdentity isolates a git identity into a temp global config so every git
// invocation in this test tree (the test's own calls and the bleat binary)
// can commit on runners that carry no default identity.
func gitIdentity(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = E2E Bot\n\temail = e2e@example.invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	return cfg
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	gitIdentity(t)
	bin := buildBinary(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	remote := filepath.Join(root, "remote.git")
	e := &e2e{t: t, bin: bin, root: root, repo: repo, remote: remote}
	e.git("", "init", "--initial-branch=main", "-q")
	e.git("", "config", "--local", "user.name", "E2E Bot")
	e.git("", "config", "--local", "user.email", "e2e@example.invalid")
	e.git(root, "init", "--bare", "-q", remote)
	e.git("", "remote", "add", "origin", "file://"+remote)
	// No BLEAT_DIR: discovery runs for real from the binary's cwd (set to the
	// test repo in bleat()), exercising the nested walk-up. BLEAT_HOME keeps
	// the nested git dirs out of the real user home.
	e.env = append(os.Environ(), "BLEAT_HOME="+filepath.Join(root, "home"))
	return e
}

// git runs git in dir ("" means the test repo).
func (e *e2e) git(dir string, args ...string) string {
	e.t.Helper()
	if dir == "" {
		dir = e.repo
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// bleat runs the built binary with the test env, cwd = the test repo, and
// returns stdout, stderr, code.
func (e *e2e) bleat(args ...string) (string, string, int) {
	e.t.Helper()
	cmd := exec.Command(e.bin, args...)
	cmd.Dir = e.repo
	cmd.Env = e.env
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if ok := asExit(err, &ee); ok {
			code = ee.ExitCode()
		} else {
			e.t.Fatalf("run %v: %v", args, err)
		}
	}
	return out.String(), errb.String(), code
}

func asExit(err error, target **exec.ExitError) bool {
	for err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			*target = ee
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func (e *e2e) mustBleat(args ...string) string {
	e.t.Helper()
	out, errb, code := e.bleat(args...)
	if code != 0 {
		e.t.Fatalf("%v: exit %d\nstderr: %s", args, code, errb)
	}
	return strings.TrimSpace(out)
}

func TestE2ECommitSyncMCP(t *testing.T) {
	e := newE2E(t)

	// A bare ISSUES remote seeded with a config commit, then the nested init.
	issuesRemote := filepath.Join(e.root, "issues.git")
	e.git(e.root, "init", "--bare", "-q", "--initial-branch=main", issuesRemote)
	issuesURL := "file://" + issuesRemote
	seed := filepath.Join(e.root, "issues-seed")
	e.git(e.root, "clone", "-q", issuesURL, seed)
	if err := os.WriteFile(filepath.Join(seed, "config.json"),
		[]byte("{\"prefix\":\"sm\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.git(seed, "add", "-A")
	e.git(seed, "commit", "-qm", "seed config")
	e.git(seed, "push", "-q", "origin", "main")

	e.mustBleat("init", "--remote", issuesURL, "--prefix", "sm")
	issues := filepath.Join(e.repo, ".issues")

	// Commit-on-write: exactly one commit INSIDE the issues repo; both the
	// code repo and the issues worktree stay clean.
	createOut := e.mustBleat("create", "--title=installed binary smoke", "--json")
	var created map[string]any
	if err := json.Unmarshal([]byte(createOut), &created); err != nil {
		t.Fatalf("create --json: %v\n%s", err, createOut)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create returned no id: %s", createOut)
	}
	log := e.git(issues, "log", "--oneline")
	if !strings.Contains(log, "bleat: create "+id) {
		t.Fatalf("no create commit in the issues repo:\n%s", log)
	}
	if st := e.git(issues, "status", "--porcelain"); st != "" {
		t.Fatalf("issues worktree dirty after create: %q", st)
	}
	if st := e.git("", "status", "--porcelain"); st != "" {
		t.Fatalf("CODE repo dirty after issue write: %q", st)
	}

	// Push, then dry-run must not change the remote.
	push := e.mustBleat("sync", "--push", "--json")
	var pr map[string]any
	if err := json.Unmarshal([]byte(push), &pr); err != nil {
		t.Fatalf("sync --push --json: %v\n%s", err, push)
	}
	if pr["pushed"] != true || pr["direction"] != "push" || pr["remote"] != "origin" {
		t.Fatalf("push envelope = %v", pr)
	}
	before := strings.TrimSpace(e.git(issues, "rev-parse", "origin/main"))
	dry := e.mustBleat("sync", "--push", "--dry-run", "--json")
	var dr map[string]any
	if err := json.Unmarshal([]byte(dry), &dr); err != nil {
		t.Fatalf("sync dry-run --json: %v\n%s", err, dry)
	}
	if dr["dry_run"] != true {
		t.Fatalf("dry-run envelope = %v", dr)
	}
	if got := strings.TrimSpace(e.git(issues, "rev-parse", "origin/main")); got != before {
		t.Fatalf("dry-run moved the remote: %s != %s", got, before)
	}

	// A fresh clone of the ISSUES repo sees the issue at its root.
	clone := filepath.Join(e.root, "issues-clone")
	e.git(e.root, "clone", "-q", issuesURL, clone)
	if _, err := os.Stat(filepath.Join(clone, id+".json")); err != nil {
		t.Fatalf("issue not in issues-repo clone: %v", err)
	}

	// No direction is a usage error.
	if _, errb, code := e.bleat("sync", "--json"); code != 2 {
		t.Fatalf("sync no direction: exit %d, want 2\n%s", code, errb)
	}

	// MCP initialize handshake over stdio. The SDK reads until EOF, so keep
	// stdin open briefly (sleep) to let it respond before the pipe closes.
	mcpCmd := exec.Command(e.bin, "mcp")
	mcpCmd.Dir = e.repo
	mcpCmd.Env = e.env
	stdin, err := mcpCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var mcpOut strings.Builder
	mcpCmd.Stdout = &mcpOut
	mcpCmd.Stderr = &strings.Builder{}
	if err := mcpCmd.Start(); err != nil {
		t.Fatal(err)
	}
	req := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}` + "\n"
	if _, err := stdin.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	// Give the server a moment to answer, then close stdin for a clean EOF.
	time.Sleep(500 * time.Millisecond)
	stdin.Close()
	if err := mcpCmd.Wait(); err != nil {
		t.Fatalf("mcp: %v\n%s", err, mcpOut.String())
	}
	if !strings.Contains(mcpOut.String(), `"serverInfo"`) {
		t.Fatalf("mcp initialize failed:\n%s", mcpOut.String())
	}
}
