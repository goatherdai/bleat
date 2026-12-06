package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestReopenNoCounts: reopen (like close) carries no derived counts (A1).
func TestReopenNoCounts(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	mustMCP(t, dir, "create", []string{"--title=Reopen me", "--id=spike-r"})
	mustMCP(t, dir, "close", []string{"--reason=done"}, "spike-r")
	got := mustMCP(t, dir, "reopen", nil, "spike-r")
	compareShape(t, "reopen", []byte(got), fixture(t, "reopen.json"))
	if strings.Contains(got, "dependency_count") || strings.Contains(got, "comment_count") {
		t.Fatalf("reopen carries counts: %s", got)
	}
}

// TestWhereJSONShape: alphabetical database_path/path/prefix/schema_version (A3).
func TestWhereJSONShape(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=billy"); code != 0 {
		t.Fatal("init failed")
	}
	got := mustMCP(t, dir, "where", nil)
	lines := shape(t, []byte(got))
	wantKeys := []string{"$.database_path=", "$.path=", "$.prefix=billy", "$.schema_version=1"}
	if len(lines) != 4 {
		t.Fatalf("where shape = %v", lines)
	}
	for i, w := range wantKeys {
		if !strings.HasPrefix(lines[i], w) {
			t.Fatalf("where line %d = %q, want prefix %q", i, lines[i], w)
		}
	}
	dbp := strings.TrimPrefix(lines[0], "$.database_path=")
	p := strings.TrimPrefix(lines[1], "$.path=")
	want := filepath.Join(dir, ".issues")
	if dbp != want || p != want {
		t.Fatalf("where paths: database_path=%q path=%q want %q", dbp, p, want)
	}
}

// TestListNoDefaultLimit: list returns every non-closed issue with no truncation
// hint (A2 — matches LIVE bd; bd's --help "default 50" is a dead knob).
func TestListNoDefaultLimit(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	const n = 60
	for i := 0; i < n; i++ {
		mustMCP(t, dir, "create", []string{"--title=Many", "--id=spike-m" + strconv.Itoa(i)})
	}
	out, errs, code := mcp(t, dir, "list", nil)
	if code != 0 {
		t.Fatalf("list failed: %s", errs)
	}
	var list []json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != n {
		t.Fatalf("list returned %d, want %d (no default cap)", len(list), n)
	}
	if errs != "" {
		t.Fatalf("list emitted a truncation hint: %q", errs)
	}
}

// TestUpdateClearsFields: an explicitly empty value clears the field; --title=
// empty errors (A5).
func TestUpdateClearsFields(t *testing.T) {
	dir := t.TempDir()
	runCLI(t, dir, "init", "--prefix=spike")
	mustMCP(t, dir, "create", []string{
		"--title=Clear", "--id=spike-clr", "--assignee=greg", "--design=d",
		"--description=desc", "--acceptance=acc", "--external-ref=ref",
	})
	before := mustMCP(t, dir, "show", nil, "spike-clr")
	for _, f := range []string{"assignee", "design", "description", "acceptance_criteria", "external_ref"} {
		if !strings.Contains(before, f) {
			t.Fatalf("precondition: show missing %q: %s", f, before)
		}
	}
	mustMCP(t, dir, "update", []string{
		"--assignee=", "--design=", "--description=", "--acceptance=", "--external-ref=",
	}, "spike-clr")
	after := mustMCP(t, dir, "show", nil, "spike-clr")
	for _, f := range []string{"assignee", "design", "description", "acceptance_criteria", "external_ref"} {
		if strings.Contains(after, f) {
			t.Fatalf("field %q not cleared: %s", f, after)
		}
	}
	_, errs, code := mcp(t, dir, "update", []string{"--title="}, "spike-clr")
	if code != 1 || !strings.Contains(errs, "title cannot be empty") {
		t.Fatalf("empty title: code=%d errs=%q", code, errs)
	}
}

// TestExternalRefPosition pins external_ref between close_reason and labels (A6).
func TestExternalRefPosition(t *testing.T) {
	dir := t.TempDir()
	runCLI(t, dir, "init", "--prefix=spike")
	mustMCP(t, dir, "create", []string{"--title=Ext", "--id=spike-ext", "--external-ref=https://x/1"})
	got := mustMCP(t, dir, "list", nil)
	compareShape(t, "external_ref list", []byte(got), fixture(t, "externalref.json"))
}

// TestTextArgSingleFidelity: a single positional text operand is byte-for-byte
// (embedded double spaces and newlines preserved) (A8).
func TestTextArgSingleFidelity(t *testing.T) {
	dir := t.TempDir()
	runCLI(t, dir, "init", "--prefix=spike")
	mustMCP(t, dir, "create", []string{"--title=T", "--id=spike-t"})
	const text = "line one  spaced\nline two"
	mustMCP(t, dir, "comment", nil, "spike-t", text)
	out := mustMCP(t, dir, "comments", nil, "spike-t")
	var cs []map[string]any
	if err := json.Unmarshal([]byte(out), &cs); err != nil {
		t.Fatalf("decode comments: %v", err)
	}
	if len(cs) != 1 || cs[0]["text"] != text {
		t.Fatalf("comment text not byte-for-byte: %#v", cs)
	}
}
