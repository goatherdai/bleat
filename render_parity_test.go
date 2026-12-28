package bleat_test

// This file is the ONE place the facade test suite is allowed to import
// internal/store: its job is to prove the facade's envelope rendering is byte
// identical to what internal/store emits for the same issues, i.e. the CLI's
// pinned JSON. The main facade test (facade_test.go) stays internal-free.

import (
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/store"
)

func TestRenderParityWithStore(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	// Persist through the facade, then render from the facade's own index.
	issues := []*bleat.Issue{
		{
			ID: "bt-x1", Title: "one", Status: bleat.StatusOpen, Priority: 2, CreatedAt: bleat.NewT(now),
			Dependencies: []bleat.Dependency{{DependsOnID: "bt-x2", Type: bleat.DepBlocks, CreatedAt: bleat.NewT(now)}},
			Comments:     []bleat.Comment{{ID: "c1", Author: "greg", Text: "hi", CreatedAt: bleat.NewT(now)}},
		},
		{ID: "bt-x2", Title: "two", Status: bleat.StatusClosed, Priority: 1, CreatedAt: bleat.NewT(now)},
	}
	for _, i := range issues {
		if err := s.Save(i); err != nil {
			t.Fatalf("Save %s: %v", i.ID, err)
		}
	}

	ix, err := s.Index()
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	// An independent index built via internal/store over the same loaded issues.
	storeIx := store.NewIndex(ix.Issues)

	// Inputs for the remaining forwarded renderers, built through the facade.
	var export strings.Builder
	if _, err := s.ExportJSONL(&export); err != nil {
		t.Fatalf("ExportJSONL: %v", err)
	}
	plan, err := s.PlanJSONL(strings.NewReader(export.String()))
	if err != nil {
		t.Fatalf("PlanJSONL: %v", err)
	}
	rep, err := s.Doctor()
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if _, _, err := s.Remember("parity memory", "parity-key", now); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	ms, err := s.ListMemories()
	if err != nil {
		t.Fatalf("ListMemories: %v", err)
	}
	comment := ix.Issues[0].Comments[0]

	// Every forwarded renderer, not a sample. For direct forwards the two
	// sides call the same function, so a row pins COVERAGE (a facade forward
	// that stops delegating, or delegates to the wrong emitter, breaks it);
	// the IssueJSON/IssuesJSON/ShowJSON/StatsJSON/DepListJSON rows additionally
	// compare independently built indexes.
	cases := []struct {
		name             string
		facade, internal string
	}{
		{"Revision", bleat.Revision(ix.Issues[0]), store.Revision(storeIx.Issues[0])},
		{"StoredBytes", string(bleat.StoredBytes(ix.Issues[0])), string(store.StoredBytes(storeIx.Issues[0]))},
		{"ExportBytes", string(bleat.ExportBytes(ix.Issues[0])), string(store.ExportBytes(storeIx.Issues[0]))},
		{"IssueJSON", bleat.IssueJSON(ix.Issues[1], ix), store.IssueJSON(storeIx.Issues[1], storeIx)},
		{"IssuesJSON", bleat.IssuesJSON(ix.Issues, ix), store.IssuesJSON(storeIx.Issues, storeIx)},
		{"ShowJSON", bleat.ShowJSON(ix.Issues, ix), store.ShowJSON(storeIx.Issues, storeIx)},
		{"DepListJSON", bleat.DepListJSON(ix.Issues[0], ix.Issues), store.DepListJSON(storeIx.Issues[0], storeIx.Issues)},
		{"DepActionJSON", bleat.DepActionJSON("bt-x1", "bt-x2", bleat.DepBlocks, "added"), store.DepActionJSON("bt-x1", "bt-x2", store.DepBlocks, "added")},
		{"DepActionResultJSON", bleat.DepActionResultJSON("bt-x1", "bt-x2", bleat.DepResult{Type: "parent", Types: []string{"blocks", "parent"}, Action: "removed"}), store.DepActionResultJSON("bt-x1", "bt-x2", store.DepResult{Type: "parent", Types: []string{"blocks", "parent"}, Action: "removed"})},
		{"IssuesSummaryJSON", bleat.IssuesSummaryJSON(ix.Issues, ix), store.IssuesSummaryJSON(storeIx.Issues, storeIx)},
		{"CommentJSON", bleat.CommentJSON("bt-x1", comment), store.CommentJSON("bt-x1", comment)},
		{"CommentsJSON", bleat.CommentsJSON("bt-x1", ix.Issues[0].Comments), store.CommentsJSON("bt-x1", ix.Issues[0].Comments)},
		{"InitJSON", bleat.InitJSON(s.Dir(), "bt", false), store.InitJSON(s.Dir(), "bt", false)},
		{"WhereJSON", bleat.WhereJSON(s.Dir(), "bt", len(ix.Issues), "file-only"), store.WhereJSON(s.Dir(), "bt", len(ix.Issues), "file-only")},
		{"ImportJSON", bleat.ImportJSON(2, 0), store.ImportJSON(2, 0)},
		{"ImportDryRunJSON", bleat.ImportDryRunJSON(plan), store.ImportDryRunJSON(plan)},
		{"StatsJSON", bleat.StatsJSON(ix.ComputeStats()), store.StatsJSON(storeIx.ComputeStats())},
		{"RememberActionJSON", bleat.RememberActionJSON(false, "parity-key", "parity memory"), store.RememberActionJSON(false, "parity-key", "parity memory")},
		{"RecallResultJSON", bleat.RecallResultJSON(true, "parity-key", "parity memory"), store.RecallResultJSON(true, "parity-key", "parity memory")},
		{"ForgetResultJSON", bleat.ForgetResultJSON(true, "parity-key"), store.ForgetResultJSON(true, "parity-key")},
		{"MemoriesArrayJSON", bleat.MemoriesArrayJSON(ms), store.MemoriesArrayJSON(ms)},
		{"DoctorJSON", bleat.DoctorJSON(rep), store.DoctorJSON(rep)},
	}
	for _, c := range cases {
		if c.facade != c.internal {
			t.Fatalf("%s facade and internal renderings differ:\n facade=%s\n internal=%s", c.name, c.facade, c.internal)
		}
	}

	// Sanity: the pinned output really is the documented envelope (alpha keys,
	// derived fields always present), not an empty or trivially-equal string.
	show := bleat.ShowJSON(ix.Issues, ix)
	for _, want := range []string{`"comment_count":1`, `"dependency_count":1`, `"dependent_count":1`, `"is_blocked":false`, `"revision":"`} {
		if !strings.Contains(show, want) {
			t.Fatalf("ShowJSON missing %q:\n%s", want, show)
		}
	}
}
