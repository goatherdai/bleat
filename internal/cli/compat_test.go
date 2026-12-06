package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/goatherdai/billy/internal/cli"
)

// TestMain neutralises ambient discovery env so temp stores are authoritative.
func TestMain(m *testing.M) {
	os.Setenv("BILLY_DIR", "")
	os.Setenv("BEADS_DIR", "")
	os.Exit(m.Run())
}

// runCLI executes one command line in dir and returns stdout, stderr, code.
func runCLI(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := cli.Run(args, &cli.Env{Stdout: &out, Stderr: &errb, Cwd: dir, Actor: "greg"})
	return out.String(), errb.String(), code
}

// mcp replicates the exact argv shape beads-mcp's bd_client.py builds:
// [binary, verb, flags..., --actor=, --no-auto-flush, --no-auto-import,
//
//	--json, --, operands...].
func mcp(t *testing.T, dir, verb string, flags []string, operands ...string) (string, string, int) {
	t.Helper()
	args := append([]string{verb}, flags...)
	args = append(args, "--actor=greg", "--no-auto-flush", "--no-auto-import", "--json", "--")
	args = append(args, operands...)
	return runCLI(t, dir, args...)
}

func mustMCP(t *testing.T, dir, verb string, flags []string, operands ...string) string {
	t.Helper()
	out, errs, code := mcp(t, dir, verb, flags, operands...)
	if code != 0 {
		t.Fatalf("%s failed: code=%d stderr=%s", verb, code, errs)
	}
	return strings.TrimSpace(out)
}

var (
	tsRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$`)
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// shape walks JSON preserving stream order, yielding "path=value" lines. Key
// order is therefore asserted, not just the key set.
func shape(t *testing.T, data []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out []string
	var walk func(path, key string)
	walk = func(path, key string) {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("shape decode %s: %v", path, err)
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				for dec.More() {
					kt, err := dec.Token()
					if err != nil {
						t.Fatalf("shape key %s: %v", path, err)
					}
					k := kt.(string)
					walk(path+"."+k, k)
				}
				if _, err := dec.Token(); err != nil {
					t.Fatalf("shape close %s: %v", path, err)
				}
			case '[':
				i := 0
				for dec.More() {
					walk(fmt.Sprintf("%s[%d]", path, i), "")
					i++
				}
				if _, err := dec.Token(); err != nil {
					t.Fatalf("shape close list %s: %v", path, err)
				}
			}
		case string:
			out = append(out, path+"="+normValue(key, v))
		case json.Number:
			out = append(out, path+"="+v.String())
		case bool:
			out = append(out, path+"="+strconv.FormatBool(v))
		case nil:
			out = append(out, path+"=null")
		}
	}
	walk("$", "")
	return out
}

// normValue replaces dynamic values that tests cannot pin.
func normValue(key, v string) string {
	switch {
	case key == "revision":
		return "REV"
	case tsRe.MatchString(v):
		if strings.Contains(v, ".") {
			return "TS_NANO"
		}
		return "TS_SEC"
	case uuidRe.MatchString(v):
		return "UUID"
	}
	return v
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func compareShape(t *testing.T, label string, got []byte, want []byte) {
	t.Helper()
	g, w := shape(t, got), shape(t, want)
	if strings.Join(g, "\n") == strings.Join(w, "\n") {
		return
	}
	if len(g) != len(w) {
		t.Fatalf("%s: %d shape lines, want %d\n--- got ---\n%s\n--- want ---\n%s",
			label, len(g), len(w), strings.Join(g, "\n"), strings.Join(w, "\n"))
	}
	for i := range g {
		if g[i] != w[i] {
			t.Fatalf("%s: shape mismatch at line %d\n got: %s\nwant: %s\n--- got ---\n%s",
				label, i, g[i], w[i], strings.Join(g, "\n"))
		}
	}
}

// TestLifecycle walks the full verb sequence captured from bd 1.3.1.
func TestLifecycle(t *testing.T) {
	dir := t.TempDir()
	if _, errs, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatalf("init failed: %s", errs)
	}

	// create1
	got := mustMCP(t, dir, "create", []string{
		"--title=Spike issue one", "-d=First test issue", "--design=design notes",
		"--acceptance=it works", "-p=1", "-t=task", "--labels=spike,test", "--id=spike-uhk",
	})
	compareShape(t, "create1", []byte(got), fixture(t, "create1.json"))

	// create2 depends on create1 (bare --deps entry)
	got = mustMCP(t, dir, "create", []string{
		"--title=Spike issue two", "-d=Depends on one", "--id=spike-uhb", "--deps=spike-uhk",
	})
	compareShape(t, "create2", []byte(got), fixture(t, "create2.json"))

	// list (hybrid order: priority, then age) — second element is spike-uhb
	got = mustMCP(t, dir, "list", nil)
	var listed []json.RawMessage
	if err := json.Unmarshal([]byte(got), &listed); err != nil {
		t.Fatalf("list decode: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("list returned %d issues, want 2", len(listed))
	}
	compareShape(t, "list[1]=spike-uhb", listed[1], fixture(t, "list_element.json"))
	// filters: --priority=2 selects only spike-uhb
	got = mustMCP(t, dir, "list", []string{"--priority=2"})
	compareShape(t, "list --priority=2", []byte(got), []byte("["+string(fixture(t, "list_element.json"))+"]"))

	// show: enriched deps + revision
	got = mustMCP(t, dir, "show", nil, "spike-uhb")
	compareShape(t, "show", []byte(got), fixture(t, "show.json"))

	// ready: only the unblocked open issue
	got = mustMCP(t, dir, "ready", nil)
	var ready []map[string]any
	if err := json.Unmarshal([]byte(got), &ready); err != nil {
		t.Fatalf("ready decode: %v", err)
	}
	if len(ready) != 1 || ready[0]["id"] != "spike-uhk" {
		t.Fatalf("ready = %s, want [spike-uhk]", got)
	}

	// blocked
	got = mustMCP(t, dir, "blocked", nil)
	compareShape(t, "blocked", []byte(got), fixture(t, "blocked.json"))

	// claim
	got = mustMCP(t, dir, "update", []string{"--claim"}, "spike-uhb")
	compareShape(t, "claim", []byte(got), fixture(t, "claim.json"))

	// comment
	got = mustMCP(t, dir, "comment", nil, "spike-uhb", "a spike comment")
	compareShape(t, "comment", []byte(got), fixture(t, "comment.json"))

	// close the blocker
	got = mustMCP(t, dir, "close", []string{"--reason=Done"}, "spike-uhk")
	compareShape(t, "close1", []byte(got), fixture(t, "close1.json"))

	// ready is now empty: the only unblocked issue is in_progress, and bd's
	// ready excludes in_progress (verified live).
	if got = mustMCP(t, dir, "ready", nil); got != "[]" {
		t.Fatalf("ready after close = %s, want []", got)
	}

	// comments
	got = mustMCP(t, dir, "comments", nil, "spike-uhb")
	compareShape(t, "comments", []byte(got), fixture(t, "comments.json"))

	// note: exact stdout contract, no --json path in MCP
	out, errs, code := runCLI(t, dir, "note", "spike-uhb", "a note")
	if code != 0 {
		t.Fatalf("note failed: %s", errs)
	}
	if out != "✓ Note added to spike-uhb — Spike issue two\n" {
		t.Fatalf("note stdout = %q", out)
	}

	// dep add prints NOTHING on stdout
	out, errs, code = runCLI(t, dir, "dep", "add", "spike-uhk", "spike-uhb", "--type=related", "--")
	if code != 0 {
		t.Fatalf("dep add failed: %s", errs)
	}
	if out != "" {
		t.Fatalf("dep add stdout = %q, want empty", out)
	}
	got = mustMCP(t, dir, "dep", []string{"list"}, "spike-uhb")
	var deps []map[string]any
	if err := json.Unmarshal([]byte(got), &deps); err != nil {
		t.Fatalf("dep list decode: %v", err)
	}
	if len(deps) != 1 || deps[0]["dependency_type"] != "blocks" || deps[0]["id"] != "spike-uhk" {
		t.Fatalf("dep list spike-uhb = %s", got)
	}
	got = mustMCP(t, dir, "dep", []string{"list"}, "spike-uhk")
	deps = nil
	if err := json.Unmarshal([]byte(got), &deps); err != nil {
		t.Fatalf("dep list decode: %v", err)
	}
	if len(deps) != 1 || deps[0]["dependency_type"] != "related" || deps[0]["id"] != "spike-uhb" {
		t.Fatalf("dep list spike-uhk = %s", got)
	}

	// stats
	got = mustMCP(t, dir, "stats", nil)
	compareShape(t, "stats", []byte(got), fixture(t, "stats.json"))
}

// TestShowCommentsOmitted pins show's comments_omitted flag and its POSITION
// (immediately after revision) via the stream-order shape walk, not a substring.
func TestShowCommentsOmitted(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init"); code != 0 {
		t.Fatal("init failed")
	}
	mustMCP(t, dir, "create", []string{"--title=One", "--id=spike-cmt"})
	mustMCP(t, dir, "comment", nil, "spike-cmt", "hello")
	got := mustMCP(t, dir, "show", nil, "spike-cmt")
	lines := shape(t, []byte(got))
	var haveCount, haveOmitted bool
	pos := -1
	for i, l := range lines {
		if l == "$[0].comment_count=1" {
			haveCount = true
		}
		if l == "$[0].comments_omitted=true" {
			haveOmitted = true
			pos = i
		}
	}
	if !haveCount || !haveOmitted {
		t.Fatalf("show missing comment_count/comments_omitted: %v", lines)
	}
	if pos == 0 || lines[pos-1] != "$[0].revision=REV" {
		t.Fatalf("comments_omitted not immediately after revision: %v", lines)
	}
}

// TestTimestampPrecision pins per-verb precision: nanoseconds for the
// single-object envelopes, seconds for array envelopes.
func TestTimestampPrecision(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init"); code != 0 {
		t.Fatal("init failed")
	}
	created := mustMCP(t, dir, "create", []string{"--title=Precision", "--id=spike-pre"})
	var obj map[string]any
	if err := json.Unmarshal([]byte(created), &obj); err != nil {
		t.Fatalf("create decode: %v", err)
	}
	nanoRe := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z$`)
	if ts, _ := obj["created_at"].(string); !nanoRe.MatchString(ts) {
		t.Fatalf("create created_at = %v, want nanosecond precision", obj["created_at"])
	}
	listed := mustMCP(t, dir, "list", nil)
	secRe := regexp.MustCompile(`"created_at":"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z"`)
	if !secRe.MatchString(listed) {
		t.Fatalf("list created_at is not second precision: %s", listed)
	}
	// comment/claim/show/update/close envelopes are SECOND precision (bd arrays).
	for _, tc := range []struct {
		label string
		out   string
	}{
		{"comment", mustMCP(t, dir, "comment", nil, "spike-pre", "hello")},
		{"claim", mustMCP(t, dir, "update", []string{"--claim"}, "spike-pre")},
		{"show", mustMCP(t, dir, "show", nil, "spike-pre")},
		{"update", mustMCP(t, dir, "update", []string{"--title=Changed"}, "spike-pre")},
		{"close", mustMCP(t, dir, "close", []string{"--reason=done"}, "spike-pre")},
	} {
		if !secRe.MatchString(tc.out) {
			t.Fatalf("%s created_at is not second precision: %s", tc.label, tc.out)
		}
	}
}

// TestNotInitialized pins the exit-1 / empty-stdout / stderr contract.
func TestNotInitialized(t *testing.T) {
	dir := t.TempDir()
	out, errs, code := mcp(t, dir, "ready", nil)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if !strings.HasPrefix(errs, "Error: no beads database found\n") {
		t.Fatalf("stderr = %q", errs)
	}
}

// TestVersionGate pins the semver beads-mcp parses (>= 0.9.0).
func TestVersionGate(t *testing.T) {
	dir := t.TempDir()
	out, _, code := runCLI(t, dir, "version")
	if code != 0 {
		t.Fatalf("version exit = %d", code)
	}
	m := regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no semver in %q", out)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major == 0 && minor < 9 {
		t.Fatalf("version %q is below the 0.9.0 MCP gate", out)
	}
	if !strings.HasPrefix(out, "bd version ") {
		t.Fatalf("version line = %q", out)
	}
}

// TestReopenClearsClose pins reopen: status open, no closed_at/close_reason.
func TestReopenClearsClose(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init"); code != 0 {
		t.Fatal("init failed")
	}
	mustMCP(t, dir, "create", []string{"--title=Cycle", "--id=spike-cyc"})
	mustMCP(t, dir, "close", []string{"--reason=done"}, "spike-cyc")
	got := mustMCP(t, dir, "reopen", nil, "spike-cyc")
	for _, bad := range []string{"closed_at", "close_reason"} {
		if strings.Contains(got, bad) {
			t.Fatalf("reopen output still has %s: %s", bad, got)
		}
	}
	if !strings.Contains(got, `"status":"open"`) {
		t.Fatalf("reopen output = %s", got)
	}
}

// TestWhere pins database discovery, including the BILLY_DIR override.
func TestWhere(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=billy"); code != 0 {
		t.Fatal("init failed")
	}
	out, errs, code := runCLI(t, dir, "where")
	if code != 0 {
		t.Fatalf("where failed: %s", errs)
	}
	if !strings.Contains(out, filepath.Join(dir, ".issues")) {
		t.Fatalf("where = %q", out)
	}
	t.Setenv("BILLY_DIR", filepath.Join(dir, ".issues"))
	out, errs, code = runCLI(t, t.TempDir(), "where")
	if code != 0 || !strings.Contains(out, filepath.Join(dir, ".issues")) {
		t.Fatalf("BILLY_DIR override: out=%q err=%q code=%d", out, errs, code)
	}
}
