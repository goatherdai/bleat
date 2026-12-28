package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Finding 2: unknown dep types are refused at the CLI boundary (exit 2) so a
// flag probe can never commit a garbage edge.
func TestDepTypeValidation(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	a := createIssue(t, h, "a")["id"].(string)
	b := createIssue(t, h, "b")["id"].(string)

	for _, args := range [][]string{
		{"dep", "add", b, a, "--type", "bogus", "--json"},
		{"dep", "remove", b, a, "--type", "bogus", "--json"},
		{"create", "c", "--deps", "bogus:" + a, "--json"},
	} {
		if code := h.run(args...); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
		if !strings.Contains(h.err.String(), "blocks, related, parent, discovered-from, duplicates") {
			t.Fatalf("%v: stderr missing accepted types: %q", args, h.err.String())
		}
	}
	if got := h.mustRun(t, "dep", "list", b, "--json"); got != "[]" {
		t.Fatalf("invalid probe created an edge: %s", got)
	}
	// All documented types (including aliases) are accepted.
	for _, typ := range []string{"blocks", "relates-to", "parent-child", "discovered-from", "duplicates"} {
		if code := h.run("dep", "remove", b, a, "--type", typ); code != 0 {
			t.Fatalf("dep remove --type %s: exit %d, stderr=%s", typ, code, h.err.String())
		}
	}
}

// Finding 3: dep results report the actual edge type(s), not the defaulted
// any-type filter.
func TestDepResultReportsActualTypes(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	a := createIssue(t, h, "a")["id"].(string)
	b := createIssue(t, h, "b")["id"].(string)

	// An untyped remove of a related edge must say "related", not "blocks".
	h.mustRun(t, "dep", "add", b, a, "--type", "relates-to", "--json")
	m := decodeObject(t, h.mustRun(t, "dep", "remove", b, a, "--json"))
	if m["action"] != "removed" || m["type"] != "related" {
		t.Fatalf("untyped remove envelope = %v, want type=related", m)
	}
	// An absent any-type remove carries neither type nor types.
	m = decodeObject(t, h.mustRun(t, "dep", "remove", b, a, "--json"))
	if m["action"] != "unchanged" || m["type"] != nil || m["types"] != nil {
		t.Fatalf("absent remove envelope = %v, want no type fields", m)
	}
	// A duplicate add reports the existing edge's type, not the requested one.
	h.mustRun(t, "dep", "add", b, a, "--type", "parent", "--json")
	m = decodeObject(t, h.mustRun(t, "dep", "add", b, a, "--type", "blocks", "--json"))
	if m["action"] != "unchanged" || m["type"] != "parent" {
		t.Fatalf("duplicate add envelope = %v, want type=parent", m)
	}
	// Multiple edges of different types to one target: any-type remove reports
	// every removed type in `types`.
	raw := `{"id":"` + b + `","title":"b","status":"open","priority":2,"issue_type":"task",` +
		`"dependencies":[` +
		`{"depends_on_id":"` + a + `","type":"parent"},` +
		`{"depends_on_id":"` + a + `","type":"related"}]}`
	if err := os.WriteFile(filepath.Join(issueDir(h), b+".json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	m = decodeObject(t, h.mustRun(t, "dep", "remove", b, a, "--json"))
	if m["action"] != "removed" || m["type"] != nil {
		t.Fatalf("multi-type remove envelope = %v, want no singular type", m)
	}
	got, ok := m["types"].([]any)
	if !ok || len(got) != 2 || got[0] != "parent" || got[1] != "related" {
		t.Fatalf("multi-type remove types = %v, want [parent related]", m["types"])
	}
}

// Finding 5: --summary emits lean JSON envelopes on list-shaped verbs while
// leaving the default full envelope untouched.
func TestSummaryJSONEnvelopes(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	id := decodeObject(t, h.mustRun(t, "create", "summary target",
		"-d", "long prose description", "--label", "ui", "--json"))["id"].(string)
	blocker := decodeObject(t, h.mustRun(t, "create", "summary blocker",
		"-d", "long prose description", "--label", "ui", "--json"))["id"].(string)
	for _, issue := range []string{id, blocker} {
		h.mustRun(t, "comment", issue, "a comment", "--json")
	}
	h.mustRun(t, "dep", "add", id, blocker, "--json")

	verbs := [][]string{
		{"list", "--json"},
		{"ready", "--json"},
		{"blocked", "--json"},
		{"search", "summary", "--json"},
	}
	for _, args := range verbs {
		summaryArgs := append(append([]string{}, args...), "--summary")
		full := h.mustRun(t, args...)
		summary := h.mustRun(t, summaryArgs...)
		var fullRows, shortRows []map[string]any
		if err := json.Unmarshal([]byte(full), &fullRows); err != nil {
			t.Fatalf("%v full: %v", args, err)
		}
		if err := json.Unmarshal([]byte(summary), &shortRows); err != nil {
			t.Fatalf("%v summary: %v", args, err)
		}
		if len(fullRows) == 0 || len(fullRows) != len(shortRows) {
			t.Fatalf("%v rows full=%d summary=%d", args, len(fullRows), len(shortRows))
		}
		for _, banned := range []string{"description", "design", "acceptance_criteria", "notes", "dependencies", "comments", "metadata", "revision", "blocked_by", "external_ref", "estimate"} {
			if _, ok := shortRows[0][banned]; ok {
				t.Errorf("%v summary leaked %q: %s", args, banned, summary)
			}
			if _, ok := fullRows[0][banned]; banned == "description" && !ok {
				t.Errorf("%v full missing %q", args, banned)
			}
		}
		for _, want := range []string{"id", "title", "status", "priority", "issue_type", "labels", "created_at", "updated_at", "is_blocked", "dependency_count", "dependent_count", "comment_count"} {
			if _, ok := shortRows[0][want]; !ok {
				t.Errorf("%v summary missing %q: %s", args, want, summary)
			}
		}
		if assertAlphabetical(t, summary) == nil {
			t.Fatalf("%v summary not alphabetical", args)
		}
		if len(summary) >= len(full) {
			t.Errorf("%v summary (%d bytes) not smaller than full (%d bytes)", args, len(summary), len(full))
		}
	}
}

func TestDoctorWarnsOnUnknownEdgeType(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	a := createIssue(t, h, "a")["id"].(string)
	b := createIssue(t, h, "b")["id"].(string)
	raw := `{"id":"` + b + `","title":"b","status":"open","priority":2,"issue_type":"task",` +
		`"dependencies":[{"depends_on_id":"` + a + `","type":"bogus"}]}`
	if err := os.WriteFile(filepath.Join(issueDir(h), b+".json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	ok := h.mustRun(t, "doctor", "--json")
	m := decodeObject(t, ok)
	if m["healthy"] != true {
		t.Fatalf("unknown edge type should warn, not fail: %s", ok)
	}
	if !strings.Contains(ok, `"name":"dep_types"`) || !strings.Contains(ok, `"status":"warn"`) || !strings.Contains(ok, "bogus") {
		t.Fatalf("doctor missing dep_types warning: %s", ok)
	}
}
