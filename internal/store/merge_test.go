package store

import (
	"strings"
	"testing"
	"time"
)

func issueVal(id, title, status string) *Issue {
	return &Issue{
		ID: id, Title: title, Status: status, Priority: 2, IssueType: "task",
		CreatedAt: NewT(time.Now()), UpdatedAt: NewT(time.Now()),
	}
}

func TestMergeIssues(t *testing.T) {
	// canonical: A (also in local, identical), B (canonical-only)
	// local: A (identical), C (local-only)
	a := issueVal("a", "A", StatusOpen)
	canonical := []*Issue{a, issueVal("b", "B", StatusOpen)}
	local := []*Issue{a, issueVal("c", "C", StatusOpen)}

	merged, loc, ns := MergeIssues(local, canonical)
	if len(merged) != 3 {
		t.Fatalf("merged = %d, want 3", len(merged))
	}
	if merged[0].ID != "a" || merged[1].ID != "b" || merged[2].ID != "c" {
		t.Fatalf("merged order = %v", []string{merged[0].ID, merged[1].ID, merged[2].ID})
	}
	if loc["a"] != LocBoth || ns["a"] {
		t.Fatalf("a = %s needs_sync=%v, want both/false", loc["a"], ns["a"])
	}
	if loc["b"] != LocCanonical || !ns["b"] {
		t.Fatalf("b = %s needs_sync=%v, want canonical/true", loc["b"], ns["b"])
	}
	if loc["c"] != LocLocal || !ns["c"] {
		t.Fatalf("c = %s needs_sync=%v, want local/true", loc["c"], ns["c"])
	}
}

func TestMergeDivergentCanonicalWins(t *testing.T) {
	// Same id, different content: canonical wins, needs_sync true.
	canonical := []*Issue{issueVal("a", "from canonical", StatusClosed)}
	local := []*Issue{issueVal("a", "from local", StatusOpen)}
	merged, loc, ns := MergeIssues(local, canonical)
	if len(merged) != 1 || merged[0].Title != "from canonical" {
		t.Fatalf("canonical did not win: %+v", merged[0])
	}
	if loc["a"] != LocBoth || !ns["a"] {
		t.Fatalf("divergent a = %s needs_sync=%v, want both/true", loc["a"], ns["a"])
	}
}

func TestMergedIndexEnvelopeProvenance(t *testing.T) {
	canonical := []*Issue{issueVal("b", "B", StatusOpen)}
	ix := NewMergedIndex(nil, canonical)
	s := IssuesJSON(ix.Issues, ix)
	if !strings.Contains(s, `"location":"canonical"`) || !strings.Contains(s, `"needs_sync":true`) {
		t.Fatalf("merged envelope lacks provenance: %s", s)
	}
	// Plain (file-only) index emits no provenance.
	plain := NewIndex(canonical)
	p := IssuesJSON(canonical, plain)
	if strings.Contains(p, "location") || strings.Contains(p, "needs_sync") {
		t.Fatalf("plain envelope must not carry provenance: %s", p)
	}
}
