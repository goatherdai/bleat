package store

import (
	"path/filepath"
	"testing"
)

func TestRegistryRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BLEAT_HOME", home)
	in := &Registry{Repos: map[string]RepoEntry{
		"uuid-1": {Path: filepath.Join(home, "stores", "uuid-1"), Remote: "https://example.invalid/repo.git"},
		"uuid-2": {Path: filepath.Join(home, "stores", "uuid-2")},
	}}
	if err := in.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Repos) != 2 {
		t.Fatalf("repos = %d, want 2", len(got.Repos))
	}
	if got.Repos["uuid-1"].Path != in.Repos["uuid-1"].Path || got.Repos["uuid-1"].Remote != in.Repos["uuid-1"].Remote {
		t.Fatalf("uuid-1 entry = %+v", got.Repos["uuid-1"])
	}
	if got.Repos["uuid-2"].Remote != "" {
		t.Fatalf("uuid-2 remote = %q, want empty", got.Repos["uuid-2"].Remote)
	}
}

func TestRegistryAbsentYieldsEmpty(t *testing.T) {
	t.Setenv("BLEAT_HOME", t.TempDir())
	got, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if got.Repos == nil || len(got.Repos) != 0 {
		t.Fatalf("absent registry = %+v, want empty map", got.Repos)
	}
}

func TestRepoIDRoundTripAndReinitPreserves(t *testing.T) {
	dir := t.TempDir()
	s, err := Init(dir, "bt")
	if err != nil {
		t.Fatal(err)
	}
	// P0 stores no repo_id by default: file-only.
	cfg, err := s.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RepoID != "" {
		t.Fatalf("fresh store repo_id = %q, want empty", cfg.RepoID)
	}

	// Simulate a later phase writing a repo_id, then confirm re-init preserves it.
	if err := s.writeConfig(Config{Prefix: "bt", RepoID: "uuid-1"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Config()
	if err != nil || got.RepoID != "uuid-1" {
		t.Fatalf("Config after write = %+v, %v", got, err)
	}
	s2, err := Init(dir, "bt")
	if err != nil {
		t.Fatal(err)
	}
	cfg2, err := s2.Config()
	if err != nil || cfg2.RepoID != "uuid-1" {
		t.Fatalf("re-init repo_id = %q (err %v), want preserved uuid-1", cfg2.RepoID, err)
	}
}
