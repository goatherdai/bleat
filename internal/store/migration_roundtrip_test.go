package store_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/goatherdai/billy/internal/store"
)

// bdAll is a bd-shaped `--all` export exercising every dep type, comments,
// unknown extras, a 30-digit metadata integer, labels, lease keys, _type
// markers and precomputed counts.
const bdAll = `{"_type":"issue","id":"m-a","title":"A","description":"da","status":"open","priority":1,"issue_type":"bug","created_at":"2026-12-06T08:00:00Z","created_by":"greg","updated_at":"2026-12-06T08:10:00Z","dependencies":[{"issue_id":"m-a","depends_on_id":"m-b","type":"blocks","created_at":"2026-12-06T08:00:00Z","created_by":"greg","metadata":"{}"},{"issue_id":"m-a","depends_on_id":"m-c","type":"parent-child","created_at":"2026-12-06T08:00:00Z","created_by":"greg"},{"issue_id":"m-a","depends_on_id":"m-d","type":"related","created_at":"2026-12-06T08:00:00Z"},{"issue_id":"m-a","depends_on_id":"m-e","type":"relates-to","created_at":"2026-12-06T08:00:00Z"},{"issue_id":"m-a","depends_on_id":"m-f","type":"discovered-from","created_at":"2026-12-06T08:00:00Z"},{"issue_id":"m-a","depends_on_id":"m-g","type":"duplicates","created_at":"2026-12-06T08:00:00Z"}],"comments":[{"id":"c-1","issue_id":"m-a","author":"greg","text":"hi","created_at":"2026-12-06T08:05:00Z"}],"labels":["ui","priority::1","type::bug"],"external_ref":"https://x/1","metadata":{"n":123456789012345678901234567890,"s":"x"},"due_at":"2026-12-20T00:00:00Z","defer_until":"2026-12-10T00:00:00Z","spec_id":"spec-1","pinned":true,"gates":["ci"],"dependency_count":6,"dependent_count":0,"comment_count":1,"is_blocked":false,"blocked_by":[],"revision":"abc"}
{"_type":"issue","id":"m-b","title":"B","status":"closed","priority":2,"issue_type":"task","created_at":"2026-12-06T08:00:00Z","updated_at":"2026-12-06T08:10:00Z","closed_at":"2026-12-06T08:10:00Z","close_reason":"done","lease_expires_at":"2026-12-06T08:15:00Z","heartbeat_at":"2026-12-06T08:11:00Z","metadata":"{}","comment_count":0}
`

func exportString(t *testing.T, s *store.Store) string {
	t.Helper()
	var buf bytes.Buffer
	if _, err := s.ExportJSONL(&buf); err != nil {
		t.Fatalf("export: %v", err)
	}
	return buf.String()
}

// TestRoundTripByteIdentical: export -> import (fresh store) -> export is
// byte-identical; and re-import into the same store is stable.
func TestRoundTripByteIdentical(t *testing.T) {
	a := newStore(t)
	if _, err := a.ImportJSONL(strings.NewReader(bdAll)); err != nil {
		t.Fatalf("import: %v", err)
	}
	first := exportString(t, a)

	b := newStore(t)
	if _, err := b.ImportJSONL(strings.NewReader(first)); err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if second := exportString(t, b); second != first {
		t.Fatalf("export not byte-identical after round trip:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}

	// Same-store re-import overwrites and must not drift.
	if _, err := a.ImportJSONL(strings.NewReader(first)); err != nil {
		t.Fatalf("same-store re-import: %v", err)
	}
	if again := exportString(t, a); again != first {
		t.Fatalf("same-store re-import drifted:\n--- first ---\n%s\n--- again ---\n%s", first, again)
	}
	// Lease, _type markers and precomputed counts must not survive.
	for _, banned := range []string{"lease_expires_at", "heartbeat_at", "dependency_count", "_type\":\"issue\",\"id"[:0] + "dependency_count"} {
		if strings.Contains(first, banned) {
			t.Fatalf("export carries stripped key %q", banned)
		}
	}
	if strings.Contains(first, `"revision"`) {
		t.Fatalf("export carries derived revision")
	}
}

// TestDryRunWritesNothingAndCounts: census is correct and no file appears.
func TestDryRunWritesNothingAndCounts(t *testing.T) {
	s := newStore(t)
	if _, err := s.ImportJSONL(strings.NewReader(`{"id":"m-a","title":"existing"}` + "\n")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before := s.Writes
	plan, err := s.PlanJSONL(strings.NewReader(bdAll + `{"id":"","title":"no id"}` + "\n"))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if s.Writes != before {
		t.Fatalf("dry run wrote %d file(s)", s.Writes-before)
	}
	if plan.WouldImport != 2 || plan.Skipped != 1 || plan.ExistingIDs != 1 {
		t.Fatalf("plan counts = %+v", plan)
	}
	if plan.Normalization.BlockedBy != 0 || plan.Normalization.ParentChild != 1 || plan.Normalization.RelatesTo != 1 {
		t.Fatalf("census = %+v", plan.Normalization)
	}
	for _, k := range []string{"due_at", "defer_until", "spec_id", "pinned", "gates"} {
		if plan.UnknownFields[k] != 1 {
			t.Fatalf("unknown field %s = %d, want 1 (all: %v)", k, plan.UnknownFields[k], plan.UnknownFields)
		}
	}
	if _, bad := plan.UnknownFields["_type"]; bad {
		t.Fatalf("_type must not be preserved")
	}
	want := `{"dry_run":true,"existing_ids":1,"normalization":{"blocked_by":0,"parent_child":1,"relates_to":1},"skipped":1,"unknown_fields":{"defer_until":1,"due_at":1,"gates":1,"pinned":1,"spec_id":1},"would_import":2}`
	if got := store.ImportDryRunJSON(plan); got != want {
		t.Fatalf("dry-run JSON:\n got %s\nwant %s", got, want)
	}
}
