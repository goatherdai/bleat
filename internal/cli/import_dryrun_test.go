package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestImportDryRunZeroWrites: --dry-run changes no file and no mtime.
func TestImportDryRunZeroWrites(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	dir := filepath.Join(h.env.Cwd, ".issues")
	src := filepath.Join(h.env.Cwd, "in.jsonl")
	if err := os.WriteFile(src, []byte(`{"_type":"issue","id":"x-1","title":"A","dependencies":[{"depends_on_id":"x-2","type":"blocked-by"}],"due_at":"2026-01-01T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := func() map[string]time.Time {
		m := map[string]time.Time{}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			fi, err := e.Info()
			if err != nil {
				t.Fatal(err)
			}
			m[e.Name()] = fi.ModTime()
		}
		return m
	}
	before := snap()
	out := h.mustRun(t, "import", src, "--dry-run", "--json")
	if !strings.Contains(out, `"dry_run":true`) || !strings.Contains(out, `"would_import":1`) {
		t.Fatalf("dry-run output = %s", out)
	}
	if !strings.Contains(out, `"blocked_by":1`) {
		t.Fatalf("census missing: %s", out)
	}
	after := snap()
	if len(before) != len(after) {
		t.Fatalf("file count changed %d -> %d", len(before), len(after))
	}
	for name, mt := range before {
		if !after[name].Equal(mt) {
			t.Fatalf("%s mtime changed", name)
		}
	}
	// Non-dry-run still reports the legacy shape and writes.
	h.mustRun(t, "import", src)
	if got := h.mustRun(t, "show", "x-1", "--json"); !strings.Contains(got, `"x-1"`) {
		t.Fatalf("show after import = %s", got)
	}
}
