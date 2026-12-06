package store_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goatherdai/bleat/internal/store"
)

// bdExport is a trimmed bd 1.3.1 `--all` export: precomputed counts, legacy dep
// types, state-duplicating labels and stringified metadata must all be handled.
const bdExport = `{"_type":"issue","id":"spike-a","title":"A","description":"desc a","status":"open","priority":1,"issue_type":"task","created_at":"2026-12-06T08:00:00Z","created_by":"greg","updated_at":"2026-12-06T08:10:00Z","dependencies":[{"issue_id":"spike-a","depends_on_id":"spike-b","type":"parent-child","created_at":"2026-12-06T08:00:00Z","created_by":"greg","metadata":"{}"}],"comments":[{"id":"c-1","issue_id":"spike-a","author":"greg","text":"hello","created_at":"2026-12-06T08:05:00Z"}],"labels":["ui","priority::1","type::task"],"external_ref":"https://github.com/o/r/issues/1","metadata":"{}","dependency_count":1,"dependent_count":0,"comment_count":1,"is_blocked":false,"blocked_by":[]}
{"_type":"issue","id":"spike-b","title":"B","status":"in_progress","priority":2,"issue_type":"task","assignee":"greg","created_at":"2026-12-06T08:00:00Z","created_by":"greg","updated_at":"2026-12-06T08:10:00Z","started_at":"2026-12-06T08:10:00Z","lease_expires_at":"2026-12-06T08:15:00Z","heartbeat_at":"2026-12-06T08:10:00Z","dependencies":[{"issue_id":"spike-b","depends_on_id":"spike-a","type":"relates-to","created_at":"2026-12-06T08:00:00Z","created_by":"greg","metadata":"{}"}],"labels":["priority::2"],"dependency_count":1,"dependent_count":1,"comment_count":0}
`

// TestImportNormalizes: ids preserved verbatim, counts dropped, vocab folded.
func TestImportNormalizes(t *testing.T) {
	a := newStore(t)
	res, err := a.ImportJSONL(strings.NewReader(bdExport))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if res.Imported != 2 || res.Skipped != 0 {
		t.Fatalf("import result = %+v", res)
	}
	ia, err := a.Load("spike-a")
	if err != nil {
		t.Fatalf("load spike-a: %v", err)
	}
	if len(ia.Dependencies) != 1 || ia.Dependencies[0].Type != store.DepParent {
		t.Fatalf("dep types not normalized: %+v", ia.Dependencies)
	}
	if !equal(ia.Labels, []string{"ui"}) {
		t.Fatalf("labels = %v, want [ui]", ia.Labels)
	}
	if ia.CreatedAt.IsZero() || ia.ExternalRef == "" || len(ia.Comments) != 1 {
		t.Fatalf("stored fields lost: %+v", ia)
	}
	raw, err := readFile(a, "spike-a")
	if err != nil {
		t.Fatalf("read stored: %v", err)
	}
	for _, banned := range []string{"dependency_count", "dependent_count", "comment_count", "is_blocked", "lease_expires_at", "heartbeat_at", `"_type":`} {
		if strings.Contains(raw, banned) {
			t.Fatalf("stored file still carries %q:\n%s", banned, raw)
		}
	}
	ib, err := a.Load("spike-b")
	if err != nil {
		t.Fatalf("load spike-b: %v", err)
	}
	if len(ib.Dependencies) != 1 || ib.Dependencies[0].Type != store.DepRelated {
		t.Fatalf("relates-to not folded: %+v", ib.Dependencies)
	}
}

// TestImportExportRoundTrip: export(import(x)) re-imports to identical files.
func TestImportExportRoundTrip(t *testing.T) {
	a := newStore(t)
	if _, err := a.ImportJSONL(strings.NewReader(bdExport)); err != nil {
		t.Fatalf("import: %v", err)
	}
	var buf bytes.Buffer
	n, err := a.ExportJSONL(&buf)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if n != 2 {
		t.Fatalf("exported %d issues, want 2", n)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], `{"_type":"issue","id":"spike-a"`) {
		t.Fatalf("export lines = %d, first = %s", len(lines), lines[0])
	}

	b, err := store.Init(filepath.Join(t.TempDir(), ".issues"), "spike")
	if err != nil {
		t.Fatalf("init b: %v", err)
	}
	if _, err := b.ImportJSONL(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("re-import: %v", err)
	}
	for _, id := range []string{"spike-a", "spike-b"} {
		want, err := readFile(a, id)
		if err != nil {
			t.Fatalf("read a/%s: %v", id, err)
		}
		got, err := readFile(b, id)
		if err != nil {
			t.Fatalf("read b/%s: %v", id, err)
		}
		if want != got {
			t.Fatalf("round-trip changed %s:\n--- a ---\n%s\n--- b ---\n%s", id, want, got)
		}
	}
}

func readFile(s *store.Store, id string) (string, error) {
	i, err := s.Load(id)
	if err != nil {
		return "", err
	}
	return string(store.StoredBytes(i)), nil
}
