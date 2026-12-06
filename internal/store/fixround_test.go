package store_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// TestBlockersOnlyForBlocksEdges pins S1: only `blocks` edges gate readiness.
// related/parent edges to an OPEN target must not block; a blocks edge must;
// and a self-edge must not block itself.
func TestBlockersOnlyForBlocksEdges(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	target := baseIssue("spike-t", now)
	related := baseIssue("spike-r", now.Add(time.Second))
	related.Dependencies = []store.Dependency{{DependsOnID: "spike-t", Type: store.DepRelated}}
	parent := baseIssue("spike-p", now.Add(2*time.Second))
	parent.Dependencies = []store.Dependency{{DependsOnID: "spike-t", Type: store.DepParent}}
	blocker := baseIssue("spike-b", now.Add(3*time.Second))
	blocker.Dependencies = []store.Dependency{{DependsOnID: "spike-t", Type: store.DepBlocks}}
	self := baseIssue("spike-s", now.Add(4*time.Second))
	self.Dependencies = []store.Dependency{{DependsOnID: "spike-s", Type: store.DepBlocks}}

	ix := store.NewIndex([]*store.Issue{target, related, parent, blocker, self})
	if ix.IsBlocked("spike-r") {
		t.Fatal("related edge to an open target must not block")
	}
	if ix.IsBlocked("spike-p") {
		t.Fatal("parent edge to an open target must not block")
	}
	if !ix.IsBlocked("spike-b") {
		t.Fatal("blocks edge to an open target must block")
	}
	if ix.IsBlocked("spike-s") {
		t.Fatal("a self-edge must not block")
	}
	// Closing the blocks target unblocks the dependent.
	target.Status = store.StatusClosed
	ix = store.NewIndex([]*store.Issue{target, related, parent, blocker, self})
	if ix.IsBlocked("spike-b") {
		t.Fatal("closed target must not block")
	}
}

// TestNewIDReservesFile pins S3: allocation atomically reserves the id file, so
// a concurrent create cannot pick the same id.
func TestNewIDReservesFile(t *testing.T) {
	s := newStore(t)
	id, err := s.NewID("spike")
	if err != nil {
		t.Fatalf("new id: %v", err)
	}
	if !s.Exists(id) {
		t.Fatalf("NewID did not reserve %s", id)
	}
	// A second allocation must not return the reserved id.
	if id2, err := s.NewID("spike"); err != nil || id2 == id {
		t.Fatalf("second NewID = %q/%v, collided with reserved %q", id2, err, id)
	}
}

// TestMetadataNumbersRoundTrip pins S4: metadata numbers keep full precision
// (json.Number, not float64) through a store round-trip.
func TestMetadataNumbersRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	iss := baseIssue("spike-meta", now)
	var m store.Meta
	const raw = `{"big":12345678901234567890,"nested":"{\"x\":9007199254740993}"}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	iss.Metadata = m
	b := store.StoredBytes(iss)
	if !bytes.Contains(b, []byte("12345678901234567890")) {
		t.Fatalf("large int lost precision: %s", b)
	}
	if !bytes.Contains(b, []byte("9007199254740993")) {
		t.Fatalf("stringified nested int lost precision: %s", b)
	}
}

// TestDuplicateEdgesDeduped pins S5: duplicate (target+type) edges collapse so
// dependency_count does not inflate.
func TestDuplicateEdgesDeduped(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	target := baseIssue("spike-t", now)
	iss := baseIssue("spike-d", now.Add(time.Second))
	d := store.Dependency{DependsOnID: "spike-t", Type: store.DepBlocks, CreatedAt: store.NewT(now), CreatedBy: "greg"}
	iss.Dependencies = []store.Dependency{d, d}
	iss.Normalize()
	if len(iss.Dependencies) != 1 {
		t.Fatalf("Normalize kept %d duplicate edges, want 1", len(iss.Dependencies))
	}
	ix := store.NewIndex([]*store.Issue{target, iss})
	if got := ix.DependencyCount("spike-d"); got != 1 {
		t.Fatalf("dependency_count = %d, want 1", got)
	}
}
