package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/goatherdai/billy/internal/store"
)

// F6: a negative --limit must error, not silently mean "unlimited".
func TestSearchLimitNegativeErrors(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustMCP(t, dir, "create", []string{"--title=One", "--id=spike-one"})
	out, errs, code := mcp(t, dir, "search", []string{"--limit=-1"}, "one")
	if code != 1 {
		t.Fatalf("search --limit=-1 exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("search --limit=-1 stdout = %q, want empty", out)
	}
	if !strings.Contains(errs, "invalid --limit") {
		t.Fatalf("search --limit=-1 stderr = %q", errs)
	}
}

// F7: forget of an invalid key errors (exit 1, empty stdout) like remember.
func TestForgetInvalidKeyExit(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	out, errs, code := runCLI(t, dir, "forget", "../evil")
	if code != 1 {
		t.Fatalf("forget invalid exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("forget invalid stdout = %q, want empty", out)
	}
	if !strings.Contains(errs, "invalid memory key") {
		t.Fatalf("forget invalid stderr = %q", errs)
	}
}

// F10: a value flag left without a value at argv end must error.
func TestTrailingValueFlagErrors(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	out, errs, code := runCLI(t, dir, "update", "spike-x", "--assignee")
	if code != 1 {
		t.Fatalf("dangling --assignee exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("dangling --assignee stdout = %q, want empty", out)
	}
	if !strings.Contains(errs, "flag --assignee needs a value") {
		t.Fatalf("dangling --assignee stderr = %q", errs)
	}
}

// F12: a doctor WARN (tracked but still gitignored) keeps exit 0.
func TestDoctorWarnExitZero(t *testing.T) {
	dir := t.TempDir()
	issueDir := filepath.Join(dir, ".issues")
	if _, err := store.InitWith(issueDir, "spike", false); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := store.InitWith(issueDir, "spike", true); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	out, errs, code := runCLI(t, dir, "doctor")
	if code != 0 {
		t.Fatalf("doctor exit = %d, want 0 (warn only); stderr=%s", code, errs)
	}
	if !strings.Contains(out, "warn") || !strings.Contains(out, "still gitignored") {
		t.Fatalf("doctor stdout = %q, want a memories warn", out)
	}
}
