package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSearchTitleAndIDSilentTruncation: bd search matches title/id only, keeps
// closed issues, and truncates at 50 with NO stderr hint (B1, verified live).
func TestSearchTitleAndIDSilentTruncation(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	for i := 0; i < 55; i++ {
		mustMCP(t, dir, "create", []string{"--title=widget " + strconv.Itoa(i),
			"--id=spike-w" + strconv.Itoa(i)})
	}
	mustMCP(t, dir, "create", []string{"--title=plain title",
		"--description=zebraword lives only here", "--id=spike-desc"})
	mustMCP(t, dir, "create", []string{"--title=old widget", "--id=spike-closed"})
	if _, _, code := runCLI(t, dir, "close", "spike-closed"); code != 0 {
		t.Fatal("close failed")
	}

	out, errs, code := mcp(t, dir, "search", nil, "widget")
	if code != 0 {
		t.Fatalf("search failed: %s", errs)
	}
	if errs != "" {
		t.Fatalf("search emitted a truncation hint (must be silent): %q", errs)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rows); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	if len(rows) != 50 {
		t.Fatalf("search returned %d rows, want the silent default 50", len(rows))
	}
	// Key order: the list presenter's fixed order, with derived counts.
	for _, pair := range [][2]string{{`"id"`, `"title"`}, {`"title"`, `"status"`},
		{`"status"`, `"priority"`}, {`"updated_at"`, `"dependency_count"`}} {
		if strings.Index(out, pair[0]) > strings.Index(out, pair[1]) {
			t.Errorf("search key order broken: %s after %s", pair[0], pair[1])
		}
	}
	if !strings.Contains(out, `"dependency_count":`) {
		t.Error("search rows lack derived counts")
	}

	// Case-insensitive, and closed issues are included when uncapped.
	out, _, code = mcp(t, dir, "search", []string{"--limit=0"}, "WIDGET")
	if code != 0 || !strings.Contains(out, "spike-closed") {
		t.Fatalf("search missed the closed issue: %s", out)
	}

	// A description-only word never matches.
	out, _, code = mcp(t, dir, "search", nil, "zebraword")
	if code != 0 {
		t.Fatal("search failed")
	}
	if strings.TrimSpace(out) != "[]" {
		t.Fatalf("search matched a description-only word: %s", out)
	}

	// Status filter and an empty query.
	out, _, _ = mcp(t, dir, "search", []string{"--status=closed"}, "widget")
	if strings.Contains(out, "spike-w0\"") || !strings.Contains(out, "spike-closed") {
		t.Fatalf("--status filter ignored: %s", out)
	}
	if _, errs, code := mcp(t, dir, "search", nil, ""); code != 1 || !strings.Contains(errs, "needs a query") {
		t.Fatalf("empty query: code=%d errs=%q", code, errs)
	}
}

// TestMemoryVerbLifecycle drives B2-B5 end to end through the CLI envelopes.
func TestMemoryVerbLifecycle(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	got := mustMCP(t, dir, "remember", nil, "Keep diffs small")
	compareShape(t, "remember", []byte(got),
		[]byte(`{"action":"remembered","key":"keep-diffs-small","schema_version":1,"value":"Keep diffs small"}`))

	got = mustMCP(t, dir, "recall", nil, "keep-diffs-small")
	compareShape(t, "recall", []byte(got),
		[]byte(`{"found":true,"key":"keep-diffs-small","schema_version":1,"value":"Keep diffs small"}`))

	// remember --key on an existing key updates in place.
	got = mustMCP(t, dir, "remember", []string{"--key=keep-diffs-small"}, "Keep diffs tiny")
	compareShape(t, "remember-update", []byte(got),
		[]byte(`{"action":"updated","key":"keep-diffs-small","schema_version":1,"value":"Keep diffs tiny"}`))

	got = mustMCP(t, dir, "remember", nil, "Prefer table tests")
	got = mustMCP(t, dir, "memories", nil)
	compareShape(t, "memories", []byte(got),
		[]byte(`{"schema_version":1,"keep-diffs-small":"Keep diffs tiny","prefer-table-tests":"Prefer table tests"}`))

	got = mustMCP(t, dir, "memories", nil, "TABLE")
	compareShape(t, "memories-keyword", []byte(got),
		[]byte(`{"schema_version":1,"prefer-table-tests":"Prefer table tests"}`))

	got = mustMCP(t, dir, "forget", nil, "keep-diffs-small")
	compareShape(t, "forget", []byte(got),
		[]byte(`{"deleted":"true","key":"keep-diffs-small","schema_version":1}`))

	// recall after forget: found=false, still exit 0.
	got = mustMCP(t, dir, "recall", nil, "keep-diffs-small")
	compareShape(t, "recall-missing", []byte(got),
		[]byte(`{"found":false,"key":"keep-diffs-small","schema_version":1,"value":""}`))

	// forget on a missing key: exit 0 with deleted "false".
	got = mustMCP(t, dir, "forget", nil, "never-existed")
	compareShape(t, "forget-missing", []byte(got),
		[]byte(`{"deleted":"false","key":"never-existed","schema_version":1}`))

	// Memories survive regardless of gitignore tracking.
	if _, err := os.Stat(filepath.Join(dir, ".issues", "memories", "prefer-table-tests.json")); err != nil {
		t.Fatalf("memory file missing: %v", err)
	}
}

// TestInitGitignoreAndTracking: init writes .issues/.gitignore ignoring
// memories/, and --track-memories opts out of that line.
func TestInitGitignoreAndTracking(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	b, err := os.ReadFile(filepath.Join(dir, ".issues", ".gitignore"))
	if err != nil || !strings.Contains(string(b), "memories/") {
		t.Fatalf("default gitignore = %q err=%v", b, err)
	}

	tracked := t.TempDir()
	if _, _, code := runCLI(t, tracked, "init", "--prefix=spike", "--track-memories"); code != 0 {
		t.Fatal("init failed")
	}
	b, err = os.ReadFile(filepath.Join(tracked, ".issues", ".gitignore"))
	if err != nil || strings.Contains(string(b), "memories/") {
		t.Fatalf("tracked gitignore = %q err=%v", b, err)
	}
	cfg, err := os.ReadFile(filepath.Join(tracked, ".issues", "config.json"))
	if err != nil || !strings.Contains(string(cfg), `"track_memories": true`) {
		t.Fatalf("tracked config = %q err=%v", cfg, err)
	}
}

// TestPrimeBlock: git-native wording, memories listed, no Dolt/sync language.
func TestPrimeBlock(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	mustMCP(t, dir, "remember", nil, "Prefer table tests over fixtures")
	out, errs, code := runCLI(t, dir, "prime")
	if code != 0 {
		t.Fatalf("prime failed: %s", errs)
	}
	for _, want := range []string{
		"[billy prime]",
		"# Billy Workflow Context",
		"## Persistent Memories (1)",
		"prefer-table-tests-over-fixtures",
		"Prefer table tests over fixtures",
		"billy remember",
		"billy memories",
		"billy forget",
		"## Session Close Protocol",
		"git status",
		"billy doctor",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prime output missing %q", want)
		}
	}
	for _, banned := range []string{"Dolt", "dolt", "bd dolt push", "MCP"} {
		if strings.Contains(out, banned) {
			t.Errorf("prime output contains %q", banned)
		}
	}
	if n := len(out); n < 1500 || n > 4500 {
		t.Errorf("prime block is %d bytes, want 2-4KB", n)
	}
}

// TestDoctorCLI: exit 0 on a clean store, exit 1 when a check fails.
func TestDoctorCLI(t *testing.T) {
	dir := t.TempDir()
	if _, _, code := runCLI(t, dir, "init", "--prefix=spike"); code != 0 {
		t.Fatal("init failed")
	}
	mustMCP(t, dir, "create", []string{"--title=Fresh", "--id=spike-fresh"})
	out, errs, code := mcp(t, dir, "doctor", nil)
	if code != 0 {
		t.Fatalf("doctor on a clean store: code=%d errs=%s out=%s", code, errs, out)
	}
	var rep struct {
		Checks []struct {
			Name    string `json:"name"`
			Status  string `json:"status"`
			Details string `json:"details"`
		} `json:"checks"`
		Healthy       bool `json:"healthy"`
		SchemaVersion int  `json:"schema_version"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("decode doctor: %v (%s)", err, out)
	}
	if !rep.Healthy || rep.SchemaVersion != 1 || len(rep.Checks) == 0 {
		t.Fatalf("doctor envelope = %s", out)
	}
	for _, pair := range [][2]string{{`"checks"`, `"healthy"`}, {`"healthy"`, `"schema_version"`}} {
		if strings.Index(out, pair[0]) > strings.Index(out, pair[1]) {
			t.Errorf("doctor key order broken: %s after %s", pair[0], pair[1])
		}
	}

	// Seed a malformed file: doctor must fail with exit 1.
	if err := os.WriteFile(filepath.Join(dir, ".issues", "spike-bad.json"), []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code = mcp(t, dir, "doctor", nil)
	if code != 1 {
		t.Fatalf("doctor on a defective store: code=%d out=%s", code, out)
	}
	if !strings.Contains(out, `"healthy":false`) || !strings.Contains(out, `"status":"fail"`) {
		t.Fatalf("doctor did not report the failure: %s", out)
	}
	// Non-JSON: one line per check plus a summary.
	text, _, code := runCLI(t, dir, "doctor")
	if code != 1 || !strings.Contains(text, "fail") || !strings.Contains(text, "doctor: unhealthy") {
		t.Fatalf("doctor text output = %q code=%d", text, code)
	}
}

// TestUnknownVerbStillReportsTypoBeforeDiscovery guards B8: the unknown-verb
// check precedes discovery, so a new verb must be registered.
func TestUnknownVerbStillReportsTypoBeforeDiscovery(t *testing.T) {
	dir := t.TempDir() // no .issues here
	_, errs, code := runCLI(t, dir, "prime")
	if code != 1 || !strings.Contains(errs, "no beads database found") {
		t.Fatalf("prime in an uninitialised tree: code=%d errs=%q", code, errs)
	}
	_, errs, code = runCLI(t, dir, "prim")
	if code != 1 || !strings.Contains(errs, `unknown command "prim"`) {
		t.Fatalf("typo: code=%d errs=%q", code, errs)
	}
}
