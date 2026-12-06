package store_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/goatherdai/billy/internal/store"
)

// lossyLine carries bd fields billy does not model plus a metadata integer too
// big for float64; all must round-trip losslessly.
const lossyLine = `{"_type":"issue","id":"spike-x","title":"X","status":"open","priority":2,"issue_type":"task","created_at":"2026-12-06T08:00:00Z","created_by":"greg","updated_at":"2026-12-06T08:10:00Z","due_at":"2026-12-20T00:00:00Z","defer_until":"2026-12-10T00:00:00Z","spec_id":"SPEC-9","pinned":true,"gates":["g1","g2"],"metadata":{"big":123456789012345678901234567890}}`

// TestLosslessImportExtra: unmodeled bd fields round-trip through import, the
// stored file and export, including a metadata integer beyond float64.
func TestLosslessImportExtra(t *testing.T) {
	a := newStore(t)
	if _, err := a.ImportJSONL(strings.NewReader(lossyLine)); err != nil {
		t.Fatalf("import: %v", err)
	}
	i, err := a.Load("spike-x")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, k := range []string{"due_at", "defer_until", "spec_id", "pinned", "gates"} {
		if _, ok := i.Extra[k]; !ok {
			t.Fatalf("Extra lost %q: %+v", k, i.Extra)
		}
	}
	for _, banned := range []string{"metadata", "_type", "title"} {
		if _, ok := i.Extra[banned]; ok {
			t.Fatalf("Extra captured modeled key %q", banned)
		}
	}
	raw := string(store.StoredBytes(i))
	for _, want := range []string{`"due_at"`, `"gates"`, `123456789012345678901234567890`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("stored file missing %q:\n%s", want, raw)
		}
	}
	if strings.Index(raw, `"metadata"`) > strings.Index(raw, `"due_at"`) {
		t.Fatalf("unknown fields not after metadata:\n%s", raw)
	}
	// API.md: preserved unknown fields live ONLY in stored files and export —
	// they MUST NOT appear in a CLI envelope.
	ix := store.NewIndex([]*store.Issue{i})
	env := store.IssuesJSON([]*store.Issue{i}, ix)
	for _, banned := range []string{"due_at", "defer_until", "spec_id", "pinned", "gates"} {
		if strings.Contains(env, banned) {
			t.Fatalf("envelope leaked Extra field %q: %s", banned, env)
		}
	}
	// Export then re-import must reproduce identical stored bytes.
	var buf bytes.Buffer
	if _, err := a.ExportJSONL(&buf); err != nil {
		t.Fatalf("export: %v", err)
	}
	b, err := store.Init(t.TempDir(), "spike")
	if err != nil {
		t.Fatalf("init b: %v", err)
	}
	if _, err := b.ImportJSONL(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("re-import: %v", err)
	}
	ib, err := b.Load("spike-x")
	if err != nil {
		t.Fatalf("load b: %v", err)
	}
	if string(store.StoredBytes(i)) != string(store.StoredBytes(ib)) {
		t.Fatalf("round-trip changed bytes:\n--- a ---\n%s\n--- b ---\n%s", store.StoredBytes(i), store.StoredBytes(ib))
	}
}

// TestMetadataNoHTMLEscape: metadata values keep literal <, >, & (A7).
func TestMetadataNoHTMLEscape(t *testing.T) {
	a := newStore(t)
	i := &store.Issue{ID: "spike-h", Title: "H", Status: "open", Priority: 2, IssueType: "task",
		Metadata: store.Meta{"note": "a<b>c&d"}}
	if err := a.Save(i); err != nil {
		t.Fatalf("save: %v", err)
	}
	j, err := a.Load("spike-h")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	raw := string(store.StoredBytes(j))
	if !strings.Contains(raw, "a<b>c&d") {
		t.Fatalf("metadata HTML-escaped:\n%s", raw)
	}
	if strings.Contains(raw, `\u003c`) {
		t.Fatalf("metadata still escaped:\n%s", raw)
	}
}
