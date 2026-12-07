package bleat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

func TestFacadeIndexMergesCanonical(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)

	// Local store carrying a repo_id (simulates post-P2 init).
	localDir := filepath.Join(t.TempDir(), ".issues")
	s, err := Init(localDir, "bt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "config.json"),
		[]byte("{\"prefix\":\"bt\",\"repo_id\":\"uuid-1\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Canonical store with one issue (write goes there; temp dirs are file-only).
	cloneRoot := filepath.Join(home, "stores", "uuid-1")
	canon, err := Init(filepath.Join(cloneRoot, ".issues"), "bt")
	if err != nil {
		t.Fatal(err)
	}
	canonIss, err := canon.Create(CreateSpec{Title: "canonical issue"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Register repo-id -> canonical clone.
	reg := &store.Registry{Repos: map[string]store.RepoEntry{"uuid-1": {Path: cloneRoot}}}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}

	// The facade read merges local + canonical with provenance.
	ix, err := s.Index()
	if err != nil {
		t.Fatal(err)
	}
	if !ix.HasProvenance() || len(ix.Issues) != 1 {
		t.Fatalf("index = %d issues, provenance=%v", len(ix.Issues), ix.HasProvenance())
	}
	if loc, _ := ix.Location(canonIss.ID); loc != store.LocCanonical {
		t.Fatalf("location = %q, want canonical", loc)
	}
	if ns, _ := ix.NeedsSync(canonIss.ID); !ns {
		t.Fatalf("needs_sync = false, want true")
	}
	env := IssuesJSON(ix.Issues, ix)
	if !strings.Contains(env, `"location":"canonical"`) || !strings.Contains(env, `"needs_sync":true`) {
		t.Fatalf("envelope lacks provenance: %s", env)
	}
}
