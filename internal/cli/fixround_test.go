package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/billy/internal/store"
)

// mustInit creates a store under dir.
func mustInit(t *testing.T, dir string) {
	t.Helper()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
}

// countIssues counts tracked issue files (not config, not dotfiles).
func countIssues(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, ".issues"))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	n := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || name == "config.json" || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		n++
	}
	return n
}

// TestFlagsOnlyArgvIsUsage pins C2: a flags-only argv must not panic.
func TestFlagsOnlyArgvIsUsage(t *testing.T) {
	out, errs, code := runCLI(t, t.TempDir(), "--json")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errs, "billy") {
		t.Fatalf("stderr missing usage: %q", errs)
	}
	// --help still succeeds.
	if _, _, code := runCLI(t, t.TempDir(), "--help"); code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}
}

// TestUnknownVerbBeforeDiscovery pins C8: a typo in an uninitialised tree must
// report the typo, not "no beads database found".
func TestUnknownVerbBeforeDiscovery(t *testing.T) {
	out, errs, code := runCLI(t, t.TempDir(), "frobnicate")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errs, "unknown command") {
		t.Fatalf("stderr = %q, want unknown command", errs)
	}
	if strings.Contains(errs, "no beads database") {
		t.Fatal("discovery ran before the unknown-verb check")
	}
}

// TestInvalidPriorityErrors pins C6: an invalid --priority on list/ready is a
// hard error (exit 1), not a silently-unfiltered success.
func TestInvalidPriorityErrors(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustMCP(t, dir, "create", []string{"--title=One", "--id=spike-one"})
	for _, verb := range []string{"list", "ready"} {
		out, errs, code := mcp(t, dir, verb, []string{"--priority=abc"})
		if code != 1 {
			t.Fatalf("%s exit = %d, want 1", verb, code)
		}
		if out != "" {
			t.Fatalf("%s stdout = %q, want empty", verb, out)
		}
		if !strings.Contains(errs, "invalid --priority") {
			t.Fatalf("%s stderr = %q", verb, errs)
		}
	}
}

// TestListDefaultExcludesClosed pins C5: list with no --status omits closed
// issues; --status=closed still selects them.
func TestListDefaultExcludesClosed(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustMCP(t, dir, "create", []string{"--title=A", "--id=spike-a"})
	mustMCP(t, dir, "create", []string{"--title=B", "--id=spike-b"})
	mustMCP(t, dir, "close", []string{"--reason=done"}, "spike-b")

	var arr []map[string]any
	got := mustMCP(t, dir, "list", nil)
	if err := json.Unmarshal([]byte(got), &arr); err != nil {
		t.Fatalf("list decode: %v", err)
	}
	if len(arr) != 1 || arr[0]["id"] != "spike-a" {
		t.Fatalf("default list = %s, want only spike-a", got)
	}
	arr = nil
	got = mustMCP(t, dir, "list", []string{"--status=closed"})
	if err := json.Unmarshal([]byte(got), &arr); err != nil {
		t.Fatalf("list --status=closed decode: %v", err)
	}
	if len(arr) != 1 || arr[0]["id"] != "spike-b" {
		t.Fatalf("list --status=closed = %s, want only spike-b", got)
	}
}

// TestReadyLimitAndHint pins C1: default cap 100 with the exact stderr hint,
// --limit 0 unlimited, --limit N truncates.
func TestReadyLimitAndHint(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Init(filepath.Join(dir, ".issues"), "spike")
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	for i := 0; i < 101; i++ {
		iss := &store.Issue{
			ID:        fmt.Sprintf("spike-%03d", i),
			Title:     "T",
			Status:    store.StatusOpen,
			Priority:  2,
			IssueType: "task",
			CreatedAt: store.NewT(now.Add(time.Duration(i) * time.Second)),
			UpdatedAt: store.NewT(now.Add(time.Duration(i) * time.Second)),
		}
		if err := s.Save(iss); err != nil {
			t.Fatalf("save: %v", err)
		}
	}

	out, errs, code := mcp(t, dir, "ready", nil)
	var arr []map[string]any
	if err := json.Unmarshal([]byte(out), &arr); err != nil {
		t.Fatalf("ready decode: %v", err)
	}
	if code != 0 || len(arr) != 100 {
		t.Fatalf("default ready = %d issues (code %d), want 100", len(arr), code)
	}
	const hint = "Showing 100 of 101 ready issues. Use --limit 0 for all, or --limit N to raise the cap."
	if !strings.Contains(errs, hint) {
		t.Fatalf("default ready stderr = %q, want hint", errs)
	}

	out, errs, _ = mcp(t, dir, "ready", []string{"--limit=0"})
	arr = nil
	if err := json.Unmarshal([]byte(out), &arr); err != nil {
		t.Fatalf("ready --limit=0 decode: %v", err)
	}
	if len(arr) != 101 {
		t.Fatalf("ready --limit=0 = %d, want 101", len(arr))
	}
	if strings.Contains(errs, "Showing") {
		t.Fatalf("ready --limit=0 printed a hint: %q", errs)
	}

	out, errs, _ = mcp(t, dir, "ready", []string{"--limit=2"})
	arr = nil
	if err := json.Unmarshal([]byte(out), &arr); err != nil {
		t.Fatalf("ready --limit=2 decode: %v", err)
	}
	if len(arr) != 2 {
		t.Fatalf("ready --limit=2 = %d, want 2", len(arr))
	}
	if !strings.Contains(errs, "Showing 2 of 101") {
		t.Fatalf("ready --limit=2 stderr = %q", errs)
	}
}

// TestClaimClosedRefused pins C7: --claim on a closed issue is refused; --claim
// on an open issue goes through store.Claim and emits lease shims.
func TestClaimClosedRefused(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustMCP(t, dir, "create", []string{"--title=Closed", "--id=spike-x"})
	mustMCP(t, dir, "close", []string{"--reason=done"}, "spike-x")
	out, errs, code := mcp(t, dir, "update", []string{"--claim"}, "spike-x")
	if code != 1 {
		t.Fatalf("claim closed exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("claim closed stdout = %q, want empty", out)
	}
	if !strings.Contains(errs, "cannot claim closed") {
		t.Fatalf("claim closed stderr = %q", errs)
	}

	mustMCP(t, dir, "create", []string{"--title=Open", "--id=spike-o"})
	got := mustMCP(t, dir, "update", []string{"--claim"}, "spike-o")
	for _, want := range []string{`"status":"in_progress"`, `"lease_expires_at":"`, `"heartbeat_at":"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("claim open missing %s: %s", want, got)
		}
	}
}

// TestCreateUnknownDepAtomic pins C3: a --deps target that does not exist errors
// before any write, leaving no orphan file (forward and reverse forms).
func TestCreateUnknownDepAtomic(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	before := countIssues(t, dir)
	for _, deps := range []string{"--deps=spike-missing", "--deps=blocks:spike-missing"} {
		out, errs, code := mcp(t, dir, "create", []string{"--title=Orphan", deps})
		if code != 1 {
			t.Fatalf("%s exit = %d, want 1", deps, code)
		}
		if out != "" {
			t.Fatalf("%s stdout = %q, want empty", deps, out)
		}
		if !strings.Contains(errs, "unknown dependency target") {
			t.Fatalf("%s stderr = %q", deps, errs)
		}
	}
	if after := countIssues(t, dir); after != before {
		t.Fatalf("create left %d orphan file(s)", after-before)
	}
}

// TestListHumanFormat pins C9: list reuses render.go's printIssueLine.
func TestListHumanFormat(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustMCP(t, dir, "create", []string{"--title=Foo", "--id=spike-f"})
	out, _, code := runCLI(t, dir, "list")
	if code != 0 {
		t.Fatalf("list exit = %d", code)
	}
	if out != "spike-f  Foo  [open] P2 task\n" {
		t.Fatalf("list line = %q", out)
	}
}
