package store_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Init(filepath.Join(t.TempDir(), ".issues"), "spike")
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	return s
}

func baseIssue(id string, now time.Time) *store.Issue {
	return &store.Issue{
		ID:        id,
		Title:     "Title " + id,
		Priority:  2,
		IssueType: "task",
		Status:    store.StatusOpen,
		CreatedAt: store.NewT(now),
		CreatedBy: "greg",
		UpdatedAt: store.NewT(now),
	}
}

// TestDeterministicSerialization: the same issue always produces identical
// bytes, including after a load round-trip.
func TestDeterministicSerialization(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 55, 54, 305042129, time.UTC)
	i := baseIssue("spike-det", now)
	i.Description = "line one\nline two\t\"quoted\""
	i.Labels = []string{"a", "b"}
	i.AddDependency(store.Dependency{DependsOnID: "spike-x", Type: "relates-to", CreatedAt: store.NewT(now), CreatedBy: "greg"})
	i.Comments = append(i.Comments, store.Comment{ID: store.NewUUID(), Author: "greg", Text: "hi", CreatedAt: store.NewT(now)})

	first := store.StoredBytes(i)
	second := store.StoredBytes(i)
	if !bytes.Equal(first, second) {
		t.Fatalf("serialization is not deterministic:\n%s\n%s", first, second)
	}
	for _, banned := range []string{"dependency_count", "dependent_count", "comment_count", "is_blocked", `"_type":`} {
		if bytes.Contains(first, []byte(banned)) {
			t.Fatalf("stored bytes must not carry derived/export field %q:\n%s", banned, first)
		}
	}
	if !bytes.HasSuffix(first, []byte("}\n")) {
		t.Fatalf("stored file must be newline terminated: %q", first)
	}

	s := newStore(t)
	if err := s.Save(i); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := s.Load("spike-det")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !bytes.Equal(store.StoredBytes(loaded), first) {
		t.Fatalf("round-trip changed bytes:\n%s\n%s", first, store.StoredBytes(loaded))
	}
}

// TestDerivedState: counts, blocked, ready and the reverse index are computed.
func TestDerivedState(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	blocker := baseIssue("spike-a", now)
	dependent := baseIssue("spike-b", now.Add(time.Second))
	dependent.AddDependency(store.Dependency{DependsOnID: "spike-a", Type: "blocks", CreatedAt: store.NewT(now), CreatedBy: "greg"})
	dependent.Comments = []store.Comment{{ID: "c1", Author: "greg", Text: "x", CreatedAt: store.NewT(now)}}
	free := baseIssue("spike-c", now.Add(2*time.Second))
	busy := baseIssue("spike-d", now.Add(3*time.Second))
	busy.Status = store.StatusInProgress

	ix := store.NewIndex([]*store.Issue{blocker, dependent, free, busy})
	if got := ix.DependencyCount("spike-b"); got != 1 {
		t.Fatalf("dependency_count = %d, want 1", got)
	}
	if got := ix.DependentCount("spike-a"); got != 1 {
		t.Fatalf("dependent_count = %d, want 1", got)
	}
	if got := ix.CommentCount("spike-b"); got != 1 {
		t.Fatalf("comment_count = %d, want 1", got)
	}
	if !ix.IsBlocked("spike-b") || ix.IsBlocked("spike-a") {
		t.Fatal("blocked derivation is wrong")
	}

	readyIDs := ids(ix.Ready())
	want := []string{"spike-a", "spike-c"} // in_progress excluded, blocked excluded
	if !equal(readyIDs, want) {
		t.Fatalf("ready = %v, want %v", readyIDs, want)
	}
	if got := ids(ix.Blocked()); !equal(got, []string{"spike-b"}) {
		t.Fatalf("blocked = %v, want [spike-b]", got)
	}

	// Closing the blocker unblocks the dependent.
	blocker.Status = store.StatusClosed
	ix = store.NewIndex([]*store.Issue{blocker, dependent, free, busy})
	if got := ids(ix.Ready()); !equal(got, []string{"spike-a", "spike-b", "spike-c"}[1:]) {
		t.Fatalf("ready after close = %v", got)
	}
	if got := ids(ix.Blocked()); len(got) != 0 {
		t.Fatalf("blocked after close = %v, want empty", got)
	}

	st := ix.ComputeStats()
	if st.Total != 4 || st.Closed != 1 || st.InProgress != 1 || st.Open != 2 || st.Ready != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

// TestClaimIsOneWrite pins claim atomicity at the store API.
func TestClaimIsOneWrite(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 6, 8, 55, 50, 0, time.UTC)
	iss := baseIssue("spike-claim", now)
	if err := s.Save(iss); err != nil {
		t.Fatalf("save: %v", err)
	}
	s.Writes = 0
	if err := s.Claim(iss, "greg", now.Add(time.Minute)); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if s.Writes != 1 {
		t.Fatalf("claim wrote %d times, want 1", s.Writes)
	}
	got, err := s.Load("spike-claim")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Assignee != "greg" || got.Status != store.StatusInProgress || got.StartedAt.IsZero() {
		t.Fatalf("claim result = %+v", got)
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("atomic write left temp file %s", e.Name())
		}
	}
}

// TestIDCollisionRetry pins the collision-check-and-retry loop.
func TestIDCollisionRetry(t *testing.T) {
	s := newStore(t)
	if err := s.Save(baseIssue("spike-dup", time.Now())); err != nil {
		t.Fatalf("save: %v", err)
	}
	calls := 0
	s.SuffixGen = func(n int) string {
		calls++
		if calls < 3 {
			return "dup"
		}
		return "new1"
	}
	id, err := s.NewID("spike")
	if err != nil {
		t.Fatalf("new id: %v", err)
	}
	if id != "spike-new1" {
		t.Fatalf("id = %q, want spike-new1", id)
	}
	if calls != 3 {
		t.Fatalf("took %d attempts, want 3", calls)
	}

	s.SuffixGen = func(n int) string { return "dup" }
	if _, err := s.NewID("spike"); err == nil {
		t.Fatal("expected exhaustion error when every suffix collides")
	}
}

// TestDepTypeNormalization pins the vocabulary fold.
func TestDepTypeNormalization(t *testing.T) {
	cases := map[string]string{
		"":                store.DepBlocks,
		"blocks":          store.DepBlocks,
		"blocked-by":      store.DepBlocks,
		"depends_on":      store.DepBlocks,
		"relates-to":      store.DepRelated,
		"related":         store.DepRelated,
		"parent-child":    store.DepParent,
		"parent":          store.DepParent,
		"discovered-from": "discovered-from",
	}
	for in, want := range cases {
		if got := store.NormalizeDepType(in); got != want {
			t.Fatalf("NormalizeDepType(%q) = %q, want %q", in, got, want)
		}
	}
	labels := store.NormalizeLabels([]string{" spike ", "spike", "", "priority::2", "type::bug", "ui"})
	if !equal(labels, []string{"spike", "ui"}) {
		t.Fatalf("labels = %v", labels)
	}
}

// TestDepTypeValidation pins the closed vocabulary and its canonical spellings.
func TestDepTypeValidation(t *testing.T) {
	for in, want := range map[string]string{
		"":                store.DepBlocks,
		"blocked-by":      store.DepBlocks,
		"relates-to":      store.DepRelated,
		"parent-child":    store.DepParent,
		"discovered-from": store.DepDiscoveredFrom,
		"duplicateS":      store.DepDuplicates,
	} {
		got, err := store.ValidateDepType(in)
		if err != nil || got != want {
			t.Fatalf("ValidateDepType(%q) = %q, %v; want %q", in, got, err, want)
		}
		if !store.ValidDepType(in) {
			t.Fatalf("ValidDepType(%q) = false, want true", in)
		}
	}
	for _, bad := range []string{"bogus", "blocks,related", "depends_on_extra"} {
		if store.ValidDepType(bad) {
			t.Errorf("ValidDepType(%q) = true, want false", bad)
		}
		if _, err := store.ValidateDepType(bad); err == nil {
			t.Errorf("ValidateDepType(%q) = nil, want error", bad)
		}
	}
}

func TestDepResultHelpers(t *testing.T) {
	iss := baseIssue("spike-a", time.Now())
	iss.AddDependency(store.Dependency{DependsOnID: "spike-b", Type: "parent"})
	if got := store.DepEdgeType(iss, "spike-b"); got != store.DepParent {
		t.Fatalf("DepEdgeType = %q, want parent", got)
	}
	// Two edges to the same target can exist in hand-edited/legacy stores.
	iss.Dependencies = append(iss.Dependencies,
		store.Dependency{DependsOnID: "spike-b", Type: "blocks"})
	if got := store.DepEdgeType(iss, "spike-b"); got != store.DepParent {
		t.Fatalf("DepEdgeType = %q, want first edge parent", got)
	}
	all := store.DepTypesToRemove(iss, "spike-b", "")
	if !equal(all, []string{"blocks", "parent"}) {
		t.Fatalf("DepTypesToRemove(any) = %v", all)
	}
	one := store.DepTypesToRemove(iss, "spike-b", "relates-to")
	if len(one) != 0 {
		t.Fatalf("DepTypesToRemove(related) = %v, want empty", one)
	}
	// No singular `type` when multiple edge types were removed; `type` is
	// omitted when an absent any-type remove carries no filter.
	single := store.DepActionResultJSON("spike-a", "spike-b", store.DepResult{Type: "parent", Types: []string{"parent"}, Action: "removed"})
	if !contains(single, `"type":"parent"`) || contains(single, `"types"`) {
		t.Fatalf("single-type result = %s", single)
	}
	multi := store.DepActionResultJSON("spike-a", "spike-b", store.DepResult{Types: []string{"blocks", "parent"}, Action: "removed"})
	if contains(multi, `"type"`) || !contains(multi, `"types":["blocks","parent"]`) {
		t.Fatalf("multi-type result = %s", multi)
	}
	absent := store.DepActionResultJSON("spike-a", "spike-b", store.DepResult{Action: "unchanged"})
	if contains(absent, `"type"`) || contains(absent, `"types"`) {
		t.Fatalf("absent result = %s", absent)
	}
}

// TestDanglingDependencyDoesNotBlock: an edge to a missing issue must not
// deadlock work ("cannot say" is not "blocks").
func TestDanglingDependencyDoesNotBlock(t *testing.T) {
	now := time.Now()
	iss := baseIssue("spike-orphan", now)
	iss.AddDependency(store.Dependency{DependsOnID: "spike-missing", Type: "blocks", CreatedAt: store.NewT(now)})
	ix := store.NewIndex([]*store.Issue{iss})
	if ix.IsBlocked("spike-orphan") {
		t.Fatal("dangling edge must not block")
	}
	if got := len(ix.Ready()); got != 1 {
		t.Fatalf("ready = %d, want 1", got)
	}
}

func ids(in []*store.Issue) []string {
	out := make([]string, len(in))
	for i, x := range in {
		out[i] = x.ID
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
