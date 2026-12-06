package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/goatherdai/billy/internal/store"
)

func assertNoDupKeys(t *testing.T, raw string) {
	t.Helper()
	seen := map[string]bool{}
	for _, k := range firstKeys(t, raw) {
		if seen[k] {
			t.Fatalf("duplicate member %q in envelope: %s", k, raw)
		}
		seen[k] = true
	}
}

// removeKey drops exactly one member (used ONLY for the view-rule difference:
// show includes comments, every other issue-returning verb omits the array).
// notes is an ordinary stored field and is NEVER stripped — a verb that drops
// a non-empty notes must fail the exact comparisons below.
func removeKey(keys []string, drop string) []string {
	out := []string{}
	for _, k := range keys {
		if k != drop {
			out = append(out, k)
		}
	}
	return out
}

func issueDir(h *harness) string { return filepath.Join(h.env.Cwd, ".issues") }

func TestExportThreeRoutes(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "exportable")["id"].(string)
	pos := filepath.Join(t.TempDir(), "pos.jsonl")
	if code := h.run("export", pos); code != 0 {
		t.Fatalf("export positional exit=%d stderr=%s", code, h.err.String())
	}
	opt := filepath.Join(t.TempDir(), "opt.jsonl")
	if code := h.run("export", "--output", opt); code != 0 {
		t.Fatalf("export --output exit=%d stderr=%s", code, h.err.String())
	}
	if code := h.run("export"); code != 0 {
		t.Fatalf("export stdout exit=%d stderr=%s", code, h.err.String())
	}
	for _, p := range []string{pos, opt} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !strings.Contains(string(b), id) {
			t.Fatalf("%s missing %s", p, id)
		}
	}
	if !strings.Contains(h.out.String(), id) {
		t.Fatalf("stdout export missing %s", id)
	}
}

func TestExtraStoredNotEnveloped(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	line := `{"_type":"issue","id":"bt-x1","title":"X","status":"open","priority":2,"issue_type":"task","revision":"999","dependency_count":9,"due_at":"2027-01-01T00:00:00Z","spec_id":"S1"}`
	src := filepath.Join(t.TempDir(), "in.jsonl")
	if err := os.WriteFile(src, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := h.run("import", src); code != 0 {
		t.Fatalf("import exit=%d stderr=%s", code, h.err.String())
	}
	for _, verb := range [][]string{{"show", "bt-x1"}, {"list"}} {
		raw := h.mustRun(t, append(verb, "--json")...)
		assertNoDupKeys(t, raw)
		for _, banned := range []string{"due_at", "spec_id", `"_type"`} {
			if strings.Contains(raw, banned) {
				t.Fatalf("%v leaked %q: %s", verb, banned, raw)
			}
		}
	}
	exp := h.mustRun(t, "export")
	if !strings.Contains(exp, `"due_at":"2027-01-01T00:00:00Z"`) || !strings.Contains(exp, `"spec_id":"S1"`) {
		t.Fatalf("export dropped unknown fields: %s", exp)
	}
}

func TestImportRequiresPath(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	if code := h.run("import"); code != 2 {
		t.Fatalf("import without path exit=%d, want 2", code)
	}
}

func TestDepActionsReportAchieved(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	a := createIssue(t, h, "a")["id"].(string)
	b := createIssue(t, h, "b")["id"].(string)
	if m := decodeObject(t, h.mustRun(t, "dep", "add", b, a, "--json")); m["action"] != "added" {
		t.Fatalf("first add action=%v", m["action"])
	}
	if m := decodeObject(t, h.mustRun(t, "dep", "add", b, a, "--json")); m["action"] != "unchanged" {
		t.Fatalf("duplicate add action=%v, want unchanged", m["action"])
	}
	if m := decodeObject(t, h.mustRun(t, "dep", "remove", b, a, "--json")); m["action"] != "removed" {
		t.Fatalf("remove action=%v", m["action"])
	}
	if code := h.run("dep", "remove", b, a, "--json"); code != 0 {
		t.Fatalf("absent remove exit=%d, want 0", code)
	}
	if m := decodeObject(t, h.out.String()); m["action"] != "unchanged" {
		t.Fatalf("absent remove action=%v, want unchanged", m["action"])
	}
}

func TestDepAddRefusesMissingTarget(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	b := createIssue(t, h, "b")["id"].(string)
	if code := h.run("dep", "add", b, "bt-nope", "--json"); code != 1 {
		t.Fatalf("dep add missing target exit=%d, want 1", code)
	}
}

func TestCommentsShape(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "c")["id"].(string)
	one := h.mustRun(t, "comment", id, "hi", "--json")
	if k := assertAlphabetical(t, one); !hasKey(k, "issue_id") || !hasKey(k, "created_at") {
		t.Fatalf("comment object keys=%v", k)
	}
	arr := h.mustRun(t, "comments", id, "--json")
	if k := assertAlphabetical(t, arr); !hasKey(k, "issue_id") || !hasKey(k, "text") {
		t.Fatalf("comments array element keys=%v", k)
	}
}

func TestPrimeNoBdWording(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	out := strings.ToLower(h.mustRun(t, "prime"))
	if out == "" {
		t.Fatal("prime produced no text")
	}
	for _, banned := range []string{"beads", "dolt", "bd "} {
		if strings.Contains(out, banned) {
			t.Fatalf("prime leaks bd wording %q: %s", banned, out)
		}
	}
}

func TestDoctorHealthyAndExit1(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	ok := h.mustRun(t, "doctor", "--json")
	if m := decodeObject(t, ok); m["healthy"] != true {
		t.Fatalf("clean doctor healthy=%v", m["healthy"])
	}
	if hasKey(firstKeys(t, ok), "schema_version") {
		t.Fatalf("doctor still emits schema_version: %s", ok)
	}
	if err := os.WriteFile(filepath.Join(issueDir(h), "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := h.run("doctor", "--json"); code != 1 {
		t.Fatalf("unhealthy doctor exit=%d, want 1", code)
	}
}

func TestWherePrefix(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	if m := decodeObject(t, h.mustRun(t, "where", "--json")); m["prefix"] != "bt" {
		t.Fatalf("where prefix=%v", m["prefix"])
	}
}

func TestEmptyArgvAndHelpWithPositional(t *testing.T) {
	h := newHarness(t)
	if code := h.run(); code != 2 {
		t.Fatalf("empty argv exit=%d, want 2", code)
	}
	h.initStore(t)
	if code := h.run("show", "--help"); code != 0 {
		t.Fatalf("show --help exit=%d, want 0", code)
	}
}

func TestTerminatorAndDanglingValue(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "term")["id"].(string)
	if code := h.run("show", "--", id); code != 0 {
		t.Fatalf("show -- <id> exit=%d stderr=%s", code, h.err.String())
	}
	if code := h.run("list", "--limit"); code != 2 {
		t.Fatalf("dangling --limit exit=%d, want 2", code)
	}
}

func TestClaimClosedRefused(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "claim")["id"].(string)
	h.mustRun(t, "close", id, "--json")
	if code := h.run("update", id, "--claim", "--json"); code != 1 {
		t.Fatalf("claim closed exit=%d, want 1", code)
	}
}

func TestStatusPriorityValidation(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := createIssue(t, h, "v")["id"].(string)
	if code := h.run("update", id, "--status", "bogus", "--json"); code != 2 {
		t.Fatalf("bad status exit=%d, want 2", code)
	}
	if code := h.run("update", id, "--priority", "9", "--json"); code != 2 {
		t.Fatalf("bad priority exit=%d, want 2", code)
	}
	if code := h.run("create", "x", "--priority", "9", "--json"); code != 2 {
		t.Fatalf("create bad priority exit=%d, want 2", code)
	}
	if code := h.run("create", "x", "--estimate", "abc", "--json"); code != 2 {
		t.Fatalf("create bad estimate exit=%d, want 2", code)
	}
}

func TestLimitValidationExit2(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	createIssue(t, h, "lim")
	for _, args := range [][]string{
		{"list", "--limit", "abc"}, {"list", "--limit", "-1"},
		{"ready", "--limit", "abc"}, {"search", "lim", "--limit", "-1"},
	} {
		if code := h.run(args...); code != 2 {
			t.Fatalf("%v exit=%d, want 2", args, code)
		}
	}
}

func TestDirInitOnly(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	if code := h.run("list", "--dir", t.TempDir(), "--json"); code != 2 {
		t.Fatalf("list --dir exit=%d, want 2", code)
	}
}

func TestReadyDefaultAndUnlimited(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	for i := 0; i < 101; i++ {
		h.mustRun(t, "create", fmt.Sprintf("ready-%03d", i), "--json")
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(h.mustRun(t, "ready", "--json")), &got); err != nil {
		t.Fatalf("ready unmarshal: %v", err)
	}
	if len(got) != 100 {
		t.Fatalf("ready default len=%d, want 100", len(got))
	}
	if !strings.Contains(h.err.String(), "Showing 100 of 101") {
		t.Fatalf("ready hint missing: %q", h.err.String())
	}
	got = nil
	if err := json.Unmarshal([]byte(h.mustRun(t, "ready", "--limit", "0", "--json")), &got); err != nil {
		t.Fatalf("ready unlimited unmarshal: %v", err)
	}
	if len(got) != 101 {
		t.Fatalf("ready --limit 0 len=%d, want 101", len(got))
	}
}

func TestSearchSilentLimit(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	for i := 0; i < 60; i++ {
		h.mustRun(t, "create", fmt.Sprintf("widget-%03d", i), "--json")
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(h.mustRun(t, "search", "widget", "--json")), &got); err != nil {
		t.Fatalf("search unmarshal: %v", err)
	}
	if len(got) != 50 {
		t.Fatalf("search default len=%d, want 50", len(got))
	}
	if h.err.String() != "" {
		t.Fatalf("search default should be silent, stderr=%q", h.err.String())
	}
}

func TestOneSchemaParity(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	// Two issues with IDENTICAL field presence (both carry notes AND comments)
	// so array first-element keys compare across verbs with NOTHING stripped
	// except the single view-rule member (comments).
	a := createIssue(t, h, "parity-a")["id"].(string)
	b := createIssue(t, h, "parity-b")["id"].(string)
	for _, id := range []string{a, b} {
		h.mustRun(t, "note", id, "n", "--json")
		h.mustRun(t, "comment", id, "c", "--json")
	}
	// Object verbs on the SAME issue: exact key parity, nothing stripped —
	// object verbs AND show all include comments; only list-shaped verbs omit.
	objBase := firstKeys(t, h.mustRun(t, "update", a, "--priority", "1", "--json"))
	for _, raw := range []string{
		h.mustRun(t, "note", a, "n2", "--json"),
		h.mustRun(t, "show", a, "--json"),
	} {
		if k := firstKeys(t, raw); strings.Join(k, ",") != strings.Join(objBase, ",") {
			t.Fatalf("object schema drift: %v vs %v", k, objBase)
		}
	}
	// List-shaped verbs: exactly the object schema MINUS comments — the sole
	// view-rule difference. notes present on every issue in the store.
	listBase := firstKeys(t, h.mustRun(t, "list", "--json"))
	if want := removeKey(objBase, "comments"); strings.Join(listBase, ",") != strings.Join(want, ",") {
		t.Fatalf("list %v != object-minus-comments %v", listBase, want)
	}
	for _, raw := range []string{
		h.mustRun(t, "ready", "--json"),
		h.mustRun(t, "search", "parity", "--json"),
	} {
		if k := firstKeys(t, raw); strings.Join(k, ",") != strings.Join(listBase, ",") {
			t.Fatalf("list schema drift: %v vs %v", k, listBase)
		}
	}
	// State-change verbs render the SAME schema for the same state; compare
	// close/reopen to a same-moment show, removing only comments.
	for _, verb := range []string{"close", "reopen"} {
		h.mustRun(t, verb, a, "--json")
		chg := firstKeys(t, h.out.String())
		h.run("show", a, "--json")
		shw := firstKeys(t, h.out.String())
		if strings.Join(chg, ",") != strings.Join(shw, ",") {
			t.Fatalf("%s vs show schema drift: %v vs %v", verb, chg, shw)
		}
	}
}

func TestTimestampPrecisionEverywhere(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	nine := regexp.MustCompile(`^"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z"$`)
	check := func(field, raw string) {
		t.Helper()
		ms := regexp.MustCompile(`"`+field+`":"[^"]*"`).FindAllString(raw, -1)
		if len(ms) == 0 {
			t.Fatalf("no %s member in: %s", field, raw)
		}
		for _, m := range ms {
			val := strings.TrimPrefix(m, `"`+field+`":`)
			if !nine.MatchString(val) {
				t.Fatalf("%s not 9-digit: %s", field, m)
			}
		}
	}
	id := createIssue(t, h, "ts")["id"].(string)
	h.mustRun(t, "comment", id, "c", "--json")
	cid := createIssue(t, h, "ts2")["id"].(string)
	h.mustRun(t, "comment", cid, "c2", "--json")
	h.mustRun(t, "dep", "add", cid, id, "--json")
	showID := h.mustRun(t, "show", id, "--json")
	showCID := h.mustRun(t, "show", cid, "--json")
	for _, field := range []string{"created_at", "updated_at"} {
		check(field, showID)
		check(field, showCID) // showCID also carries the dep edge created_at
	}
	check("started_at", h.mustRun(t, "update", id, "--claim", "--json"))
	check("closed_at", h.mustRun(t, "close", id, "--json"))
	h.mustRun(t, "remember", "some memory", "--json")
	mem := h.mustRun(t, "memories", "--json")
	check("created_at", mem)
	check("updated_at", mem)
}

func TestImportShape(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	src := filepath.Join(t.TempDir(), "in.jsonl")
	if err := os.WriteFile(src, []byte(`{"id":"bt-i1","title":"I","status":"open","priority":2,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw := h.mustRun(t, "import", src, "--json")
	if k := assertAlphabetical(t, raw); !hasKey(k, "imported") || !hasKey(k, "skipped") {
		t.Fatalf("import shape keys=%v", k)
	}
}

func TestBillyDirDiscovery(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(t.TempDir(), "s")
	if code := h.run("init", "--prefix", "bt", "--dir", dir); code != 0 {
		t.Fatalf("init --dir exit=%d stderr=%s", code, h.err.String())
	}
	t.Setenv("BILLY_DIR", dir)
	// A different Cwd still discovers the store via BILLY_DIR.
	if m := decodeObject(t, h.mustRun(t, "where", "--json")); m["prefix"] != "bt" || m["path"] != dir {
		t.Fatalf("BILLY_DIR discovery: %v", m)
	}
}

func TestNoBdComputedKeyReachesExtra(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	src := filepath.Join(t.TempDir(), "in.jsonl")
	line := `{"_type":"issue","id":"bt-e1","title":"E","status":"open","priority":2,"issue_type":"task","revision":"stale","dependency_count":3,"dependent_count":1,"comment_count":2,"is_blocked":true,"blocked_by":["a"],"is_ready":false,"lease_expires_at":"2027-01-01T00:00:00Z","heartbeat_at":"2027-01-01T00:00:00Z"}`
	if err := os.WriteFile(src, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := h.run("import", src, "--json"); code != 0 {
		t.Fatalf("import exit=%d stderr=%s", code, h.err.String())
	}
	s := &store.Store{Dir: issueDir(h)}
	i, err := s.Load("bt-e1")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, banned := range []string{"_type", "revision", "dependency_count",
		"dependent_count", "comment_count", "is_blocked", "blocked_by",
		"is_ready", "lease_expires_at", "heartbeat_at"} {
		if _, ok := i.Extra[banned]; ok {
			t.Fatalf("bd-computed key %q leaked into Extra: %+v", banned, i.Extra)
		}
	}
}
