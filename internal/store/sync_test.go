package store_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// TestSyncStateRoundTripStable pins that the metadata.sync bookmark survives a
// StoredBytes -> Load -> StoredBytes round trip byte-identically, and that
// GetSync reads back exactly what SetSync wrote (number included, with its
// json.Number-on-load representation normalized).
func TestSyncStateRoundTripStable(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	i := baseIssue("sync-a", now)
	i.SetSync(store.SyncState{
		Hash:     "sha256:deadbeef",
		PushedAt: "2026-12-06T10:00:00Z",
		Number:   42,
	})
	first := store.StoredBytes(i)
	if err := s.Save(i); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := s.Load("sync-a")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	second := store.StoredBytes(loaded)
	if !bytes.Equal(first, second) {
		t.Fatalf("sync block not byte-stable:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
	st, ok := loaded.GetSync()
	if !ok {
		t.Fatalf("GetSync found nothing")
	}
	if st.Hash != "sha256:deadbeef" || st.Number != 42 || st.PushedAt != "2026-12-06T10:00:00Z" {
		t.Fatalf("GetSync = %+v", st)
	}
	// Re-setting the identical bookmark must not drift the bytes.
	reloaded := store.StoredBytes(loaded)
	loaded.SetSync(st)
	if again := store.StoredBytes(loaded); !bytes.Equal(reloaded, again) {
		t.Fatalf("SetSync(GetSync()) drifted the stored bytes")
	}
}

// TestGetSyncAbsent: an issue with no metadata.sync reports ok=false.
func TestGetSyncAbsent(t *testing.T) {
	i := &store.Issue{ID: "x"}
	if st, ok := i.GetSync(); ok {
		t.Fatalf("expected absent, got %+v", st)
	}
}

// TestSyncStateStructuredRoundTrip pins the M7 linkage schema: provider, repo
// and base snapshot survive a stored-bytes round trip byte-identically, and an
// old 3-field bookmark still parses with empty new fields.
func TestSyncStateStructuredRoundTrip(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	i := baseIssue("sync-structured", now)
	i.Title = "linked issue"
	i.Labels = []string{"a", "b"}
	base := i.SyncBase()
	i.SetSync(store.SyncState{
		Provider: "github",
		Repo:     "goatherdai/yaah",
		Number:   7,
		Hash:     "sha256:abc",
		PushedAt: "2026-12-07T00:00:00Z",
		Base:     base,
	})
	first := store.StoredBytes(i)
	if err := s.Save(i); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Load("sync-structured")
	if err != nil {
		t.Fatal(err)
	}
	if got := store.StoredBytes(loaded); !bytes.Equal(first, got) {
		t.Fatalf("structured sync block drifted:\n--- first ---\n%s\n--- loaded ---\n%s", first, got)
	}
	st, ok := loaded.GetSync()
	if !ok {
		t.Fatal("GetSync found nothing")
	}
	if st.Provider != "github" || st.Repo != "goatherdai/yaah" || st.Number != 7 {
		t.Fatalf("identity fields = %+v", st)
	}
	if st.Base == nil || st.Base["title"] != "linked issue" {
		t.Fatalf("base snapshot = %+v", st.Base)
	}
	loaded.SetSync(st)
	if again := store.StoredBytes(loaded); !bytes.Equal(first, again) {
		t.Fatalf("SetSync(GetSync()) drifted the bytes")
	}
}

func TestGetSyncLegacyBookmark(t *testing.T) {
	i := &store.Issue{ID: "x", Metadata: store.Meta{"sync": map[string]any{
		"hash": "sha256:old", "pushed_at": "2026-12-06T00:00:00Z", "number": float64(3),
	}}}
	st, ok := i.GetSync()
	if !ok || st.Hash != "sha256:old" || st.Number != 3 {
		t.Fatalf("legacy bookmark = %+v ok=%v", st, ok)
	}
	if st.Provider != "" || st.Repo != "" || st.Base != nil {
		t.Fatalf("legacy bookmark gained new fields: %+v", st)
	}
}
