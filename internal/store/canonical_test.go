package store

import (
	"path/filepath"
	"testing"
)

func TestCanonicalResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)

	cloneRoot := filepath.Join(home, "stores", "uuid-1")
	local := filepath.Join(t.TempDir(), ".issues")
	s, err := Init(local, "bt")
	if err != nil {
		t.Fatal(err)
	}

	// File-only: no repo_id -> not managed.
	if _, ok, err := s.Canonical(); err != nil || ok {
		t.Fatalf("no-repo-id Canonical = ok=%v err=%v, want false", ok, err)
	}

	// repo_id set but not registered -> file-only fallback, no error.
	if err := s.writeConfig(Config{Prefix: "bt", RepoID: "uuid-9"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Canonical(); err != nil || ok {
		t.Fatalf("unregistered Canonical = ok=%v err=%v, want false", ok, err)
	}

	// Register a canonical store and set the local repo_id to match.
	canonStore, err := Init(filepath.Join(cloneRoot, DirName), "bt")
	if err != nil {
		t.Fatal(err)
	}
	if err := canonStore.Save(issueVal("b", "canonical issue", StatusOpen)); err != nil {
		t.Fatal(err)
	}
	reg := &Registry{Repos: map[string]RepoEntry{"uuid-1": {Path: cloneRoot}}}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	if err := s.writeConfig(Config{Prefix: "bt", RepoID: "uuid-1"}); err != nil {
		t.Fatal(err)
	}

	canon, ok, err := s.Canonical()
	if err != nil || !ok {
		t.Fatalf("Canonical = ok=%v err=%v, want true", ok, err)
	}
	if canon.Dir != filepath.Join(cloneRoot, DirName) {
		t.Fatalf("canonical dir = %s", canon.Dir)
	}

	// Merged read: local is empty, canonical has one issue -> canonical-only.
	ix, err := s.Index()
	if err != nil {
		t.Fatal(err)
	}
	if !ix.HasProvenance() || len(ix.Issues) != 1 {
		t.Fatalf("merged index = %d issues, provenance=%v", len(ix.Issues), ix.HasProvenance())
	}
	if loc, ok := ix.Location("b"); !ok || loc != LocCanonical {
		t.Fatalf("b location = %q ok=%v, want canonical", loc, ok)
	}
	if ns, ok := ix.NeedsSync("b"); !ok || !ns {
		t.Fatalf("b needs_sync = %v ok=%v, want true", ns, ok)
	}
}

func TestIndexMissingCanonicalDirIsEmpty(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	local := filepath.Join(t.TempDir(), ".issues")
	s, err := Init(local, "bt")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.writeConfig(Config{Prefix: "bt", RepoID: "uuid-1"}); err != nil {
		t.Fatal(err)
	}
	// Registry points at a path that does not exist yet.
	reg := &Registry{Repos: map[string]RepoEntry{"uuid-1": {Path: filepath.Join(home, "stores", "uuid-1")}}}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	// Write a LOCAL issue directly (Save redirects to canonical in P3); this
	// simulates a local-only issue while the canonical dir is still absent.
	if err := writeFileAtomic(s.Path("a"), StoredBytes(issueVal("a", "local only", StatusOpen))); err != nil {
		t.Fatal(err)
	}
	ix, err := s.Index()
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.Issues) != 1 || ix.Issues[0].ID != "a" {
		t.Fatalf("index = %+v, want the local issue only", ix.Issues)
	}
	if loc, _ := ix.Location("a"); loc != LocLocal {
		t.Fatalf("a location = %q, want local", loc)
	}
}
