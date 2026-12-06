package store_test

import (
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// TestListReadyLimitAndSort pins the GENERIC ListReady contract: Filter.Sort
// orders the ready set and the Filter.Limit truncation branch cuts it AFTER
// sorting. The ready surfaces deliberately bypass this branch (they pass an
// uncapped filter and cap above this layer); this test keeps the generic
// branch live and covered so it cannot rot into prose-only code.
func TestListReadyLimitAndSort(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	a := baseIssue("spike-a", now)
	b := baseIssue("spike-b", now.Add(time.Second))
	c := baseIssue("spike-c", now.Add(2*time.Second))
	blocked := baseIssue("spike-d", now.Add(3*time.Second))
	blocked.AddDependency(store.Dependency{DependsOnID: "spike-a", Type: store.DepBlocks, CreatedAt: store.NewT(now)})
	closed := baseIssue("spike-e", now.Add(4*time.Second))
	closed.Status = store.StatusClosed
	ix := store.NewIndex([]*store.Issue{a, b, c, blocked, closed})

	// Uncapped: the full ready set (open, unblocked), default hybrid sort.
	all := ids(ix.ListReady(store.Filter{}))
	if want := []string{"spike-a", "spike-b", "spike-c"}; !equal(all, want) {
		t.Fatalf("ListReady uncapped = %v, want %v", all, want)
	}
	// Filter.Limit truncates after sorting.
	if got, want := ids(ix.ListReady(store.Filter{Limit: 2})), []string{"spike-a", "spike-b"}; !equal(got, want) {
		t.Fatalf("ListReady limit 2 = %v, want %v", got, want)
	}
	// Sort is honoured, and the limit picks from the SORTED order.
	if got, want := ids(ix.ListReady(store.Filter{Sort: "newest", Limit: 2})), []string{"spike-c", "spike-b"}; !equal(got, want) {
		t.Fatalf("ListReady newest+limit 2 = %v, want %v", got, want)
	}
	// A limit beyond the set size (and 0) means all.
	if got := ids(ix.ListReady(store.Filter{Limit: 99})); !equal(got, all) {
		t.Fatalf("ListReady limit 99 = %v, want all %v", got, all)
	}
	if got := ids(ix.ListReady(store.Filter{Limit: 0})); !equal(got, all) {
		t.Fatalf("ListReady limit 0 = %v, want all %v", got, all)
	}
}
