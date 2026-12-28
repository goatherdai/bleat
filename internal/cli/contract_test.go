package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/goatherdai/bleat/internal/cli"
)

type harness struct {
	env *cli.Env
	out *bytes.Buffer
	err *bytes.Buffer
}

// gitIdentity isolates a git identity into a temp global config so every git
// invocation in this test tree (the test's own calls, the in-process CLI and
// any subprocess) can commit on runners that carry no default identity.
func gitIdentity(t *testing.T) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = CLI Bot\n\temail = cli@example.invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	gitIdentity(t)
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	return &harness{
		env: &cli.Env{Stdout: out, Stderr: errb, Cwd: t.TempDir(), Actor: "tester"},
		out: out, err: errb,
	}
}

func (h *harness) run(args ...string) int {
	h.out.Reset()
	h.err.Reset()
	return cli.Run(args, h.env)
}

func (h *harness) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	code := h.run(args...)
	if code != 0 {
		t.Fatalf("%v: exit %d, stderr=%s", args, code, h.err.String())
	}
	return strings.TrimSpace(h.out.String())
}

func (h *harness) initStore(t *testing.T) {
	t.Helper()
	h.mustRun(t, "init", "--prefix", "bt")
}

// firstKeys returns the member keys of the first object (membership of an
// array yields its first element's keys), in emitted order.
func firstKeys(t *testing.T, raw string) []string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	if d, ok := tok.(json.Delim); ok && d == '[' {
		if _, err := dec.Token(); err != nil { // consume '{'
			t.Fatalf("array element: %v", err)
		}
	}
	var keys []string
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			t.Fatalf("key token: %v", err)
		}
		k, ok := kt.(string)
		if !ok {
			break
		}
		keys = append(keys, k)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatalf("value for %q: %v", k, err)
		}
	}
	return keys
}

func assertAlphabetical(t *testing.T, raw string) []string {
	t.Helper()
	keys := firstKeys(t, raw)
	if !sort.StringsAreSorted(keys) {
		t.Fatalf("keys not alphabetical: %v\n%s", keys, raw)
	}
	return keys
}

func hasKey(keys []string, k string) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}

var nanoRE = regexp.MustCompile(`"created_at":"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z"`)

func decodeObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal object %q: %v", raw, err)
	}
	return m
}

func createIssue(t *testing.T, h *harness, title string) map[string]any {
	t.Helper()
	return decodeObject(t, h.mustRun(t, "create", title, "--json"))
}

func TestVersionAndExit(t *testing.T) {
	h := newHarness(t)
	if got := h.mustRun(t, "version"); got != "bleat version 0.1.0" {
		t.Fatalf("version = %q", got)
	}
	if code := h.run("bogus-verb"); code != 2 {
		t.Fatalf("unknown verb exit = %d, want 2", code)
	}
	if code := h.run("list", "--nope"); code != 2 {
		t.Fatalf("unknown flag exit = %d, want 2", code)
	}
}

func TestNotInitializedExit3(t *testing.T) {
	h := newHarness(t)
	if code := h.run("list"); code != 3 {
		t.Fatalf("uninitialized exit = %d, want 3", code)
	}
	if !strings.Contains(h.err.String(), "Error: no bleat store found") {
		t.Fatalf("stderr = %q", h.err.String())
	}
	if code := h.run("show"); code != 3 { // discovery precedes operand check
		t.Fatalf("show uninitialized exit = %d, want 3", code)
	}
}

func TestUsageErrorExit2(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	if code := h.run("show"); code != 2 {
		t.Fatalf("show with no id exit = %d, want 2", code)
	}
}

func TestInitWhereShape(t *testing.T) {
	h := newHarness(t)
	initRaw := h.mustRun(t, "init", "--prefix", "bt", "--json")
	im := decodeObject(t, initRaw)
	if im["prefix"] != "bt" || im["track_memories"] != false || im["path"] == "" {
		t.Fatalf("init shape = %s", initRaw)
	}
	assertAlphabetical(t, initRaw)
	where := decodeObject(t, h.mustRun(t, "where", "--json"))
	if _, ok := where["issue_count"]; !ok {
		t.Fatalf("where missing issue_count: %v", where)
	}
}

func TestIssueSchemaDerivedAndNano(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	raw := h.mustRun(t, "create", "first issue", "--json")
	keys := assertAlphabetical(t, raw)
	for _, want := range []string{"is_blocked", "blocked_by", "dependency_count", "dependent_count", "comment_count", "revision"} {
		if !hasKey(keys, want) {
			t.Fatalf("derived field %q missing: %v", want, keys)
		}
	}
	if !nanoRE.MatchString(raw) {
		t.Fatalf("created_at not 9-digit: %s", raw)
	}
	m := decodeObject(t, raw)
	if _, ok := m["is_blocked"].(bool); !ok {
		t.Fatalf("is_blocked not bool: %T", m["is_blocked"])
	}
}

func TestOneSchemaEverywhere(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	created := h.mustRun(t, "create", "schema", "--json")
	keys := assertAlphabetical(t, created)
	m := decodeObject(t, created)
	id := m["id"].(string)
	updated := h.mustRun(t, "update", id, "--priority", "1", "--json")
	assertAlphabetical(t, updated)
	shown := assertAlphabetical(t, h.mustRun(t, "show", id, "--json"))
	listed := assertAlphabetical(t, h.mustRun(t, "list", "--json"))
	for _, other := range [][]string{shown, listed} {
		if strings.Join(other, ",") != strings.Join(keys, ",") {
			t.Fatalf("key set drift:\n create=%v\n other=%v", keys, other)
		}
	}
	_ = updated
}

func TestViewRuleComments(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "with comment")["id"].(string)
	h.mustRun(t, "comment", id, "hello there", "--json")
	showKeys := assertAlphabetical(t, h.mustRun(t, "show", id, "--json"))
	if !hasKey(showKeys, "comments") {
		t.Fatalf("show missing comments: %v", showKeys)
	}
	listKeys := assertAlphabetical(t, h.mustRun(t, "list", "--json"))
	if hasKey(listKeys, "comments") {
		t.Fatalf("list leaks comments: %v", listKeys)
	}
	if !hasKey(listKeys, "comment_count") {
		t.Fatalf("list missing comment_count")
	}
}

func TestLifecycleDeps(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	a := createIssue(t, h, "blocker")["id"].(string)
	b := createIssue(t, h, "blocked")["id"].(string)
	depRaw := h.mustRun(t, "dep", "add", b, a, "--json")
	dm := decodeObject(t, depRaw)
	if dm["action"] != "added" || dm["issue_id"] != b || dm["depends_on_id"] != a {
		t.Fatalf("dep add shape = %s", depRaw)
	}
	assertAlphabetical(t, depRaw)
	listRaw := h.mustRun(t, "dep", "list", b, "--json")
	lk := firstKeys(t, listRaw)
	if !hasKey(lk, "direction") || !hasKey(lk, "depends_on_id") {
		t.Fatalf("dep list edge shape: %v", lk)
	}
	// blocked verb shows b; ready excludes it.
	if raw := h.mustRun(t, "blocked", "--json"); !strings.Contains(raw, b) {
		t.Fatalf("blocked missing %s: %s", b, raw)
	}
	if raw := h.mustRun(t, "ready", "--json"); strings.Contains(raw, b) {
		t.Fatalf("ready includes blocked %s: %s", b, raw)
	}
	// claim
	cm := decodeObject(t, h.mustRun(t, "update", b, "--claim", "--json"))
	if cm["status"] != "in_progress" {
		t.Fatalf("claim status = %v", cm["status"])
	}
	// return b to open so it can become ready; close blocker -> b ready
	h.mustRun(t, "reopen", b, "--json")
	closed := h.mustRun(t, "close", a, "--json")
	assertAlphabetical(t, closed)
	if !strings.HasPrefix(strings.TrimSpace(closed), "[") {
		t.Fatalf("close not an array: %s", closed)
	}
	if raw := h.mustRun(t, "ready", "--json"); !strings.Contains(raw, b) {
		t.Fatalf("ready should include %s after blocker close", b)
	}
	// reopen returns array
	re := h.mustRun(t, "reopen", a, "--json")
	if !strings.HasPrefix(strings.TrimSpace(re), "[") {
		t.Fatalf("reopen not an array: %s", re)
	}
}

func TestMemoriesEnvelopes(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	rm := decodeObject(t, h.mustRun(t, "remember", "hello world", "--json"))
	if rm["action"] != "created" || rm["key"] != "hello-world" {
		t.Fatalf("remember shape = %v", rm)
	}
	arr := h.mustRun(t, "memories", "--json")
	if !strings.HasPrefix(strings.TrimSpace(arr), "[") {
		t.Fatalf("memories not an array: %s", arr)
	}
	mk := assertAlphabetical(t, arr)
	for _, want := range []string{"key", "value"} {
		if !hasKey(mk, want) {
			t.Fatalf("memory element missing %q: %v", want, mk)
		}
	}
	found := decodeObject(t, h.mustRun(t, "recall", "hello-world", "--json"))
	if found["found"] != true {
		t.Fatalf("recall found = %v", found["found"])
	}
	miss := decodeObject(t, h.mustRun(t, "recall", "nope", "--json"))
	if b, ok := miss["found"].(bool); !ok || b {
		t.Fatalf("recall missing found not false bool: %v", miss["found"])
	}
	if code := h.run("recall", "nope", "--json"); code != 0 {
		t.Fatalf("recall missing exit = %d, want 0", code)
	}
	fg := decodeObject(t, h.mustRun(t, "forget", "hello-world", "--json"))
	if b, ok := fg["deleted"].(bool); !ok || !b {
		t.Fatalf("forget deleted not true bool: %v", fg["deleted"])
	}
}

func TestSearchAndFieldClearing(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "Alpha Widget")["id"].(string)
	// assign, then clear via present-empty.
	h.mustRun(t, "update", id, "--assignee", "bob", "--json")
	if !strings.Contains(h.mustRun(t, "show", id, "--json"), `"assignee":"bob"`) {
		t.Fatal("assignee not set")
	}
	h.mustRun(t, "update", id, "--assignee=", "--json")
	if strings.Contains(h.mustRun(t, "show", id, "--json"), `"assignee"`) {
		t.Fatal("assignee not cleared")
	}
	if raw := h.mustRun(t, "search", "widget", "--json"); !strings.Contains(raw, id) {
		t.Fatalf("search missed: %s", raw)
	}
	if code := h.run("search", "x", "--limit", "-1"); code != 2 {
		t.Fatalf("negative limit exit = %d, want 2 (P9: non-numeric/negative is a usage error on every verb)", code)
	}
}

func TestStatsAndNote(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "noted")["id"].(string)
	note := h.mustRun(t, "note", id, "a note", "--json")
	assertAlphabetical(t, note)
	stats := decodeObject(t, h.mustRun(t, "stats", "--json"))
	if _, ok := stats["summary"]; !ok {
		t.Fatalf("stats missing summary: %v", stats)
	}
	assertAlphabetical(t, h.mustRun(t, "stats", "--json"))
}
