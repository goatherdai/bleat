package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/goatherdai/billy/internal/store"
)

// F1: a memory stored under schema_version makes MemoriesJSON emit a duplicate
// JSON key, so validMemoryKey must reject it; key/value stay legal map members.
func TestReservedMemoryKeyRejected(t *testing.T) {
	s := wavebStore(t)
	if _, _, err := s.Remember("danger", "schema_version", time.Now()); err == nil {
		t.Fatal("remember accepted reserved key schema_version")
	}
	for _, k := range []string{"key", "value"} {
		if _, _, err := s.Remember("ok", k, time.Now()); err != nil {
			t.Errorf("remember rejected legal map key %q: %v", k, err)
		}
	}
}

// F3: recall must not traverse out of memories/ — LoadMemory guards the key.
func TestLoadMemoryRejectsTraversal(t *testing.T) {
	s := wavebStore(t)
	for _, key := range []string{"../escape", "a/b", ".hidden", "schema_version"} {
		got, found, err := s.LoadMemory(key)
		if err != nil || found || got != nil {
			t.Errorf("LoadMemory(%q) = %v found=%v err=%v, want not-found", key, got, found, err)
		}
	}
}

// F7: forget of an invalid key must error like Remember, not report
// deleted:false with exit 0.
func TestForgetInvalidKeyErrors(t *testing.T) {
	s := wavebStore(t)
	if _, err := s.Forget("../escape"); err == nil {
		t.Fatal("Forget accepted an invalid key without error")
	}
}

// F4: re-init PRESERVES on-disk config unless a flag overrides it.
func TestReinitPreservesConfig(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".issues")
	if _, err := store.InitWith(dir, "spike", true); err != nil {
		t.Fatalf("first init: %v", err)
	}
	// Re-init with no prefix and default (false) track: must NOT flip back.
	if _, err := store.InitWith(dir, "", false); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	s := &store.Store{Dir: dir}
	cfg, err := s.Config()
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if cfg.Prefix != "spike" {
		t.Errorf("re-init reset prefix to %q, want spike", cfg.Prefix)
	}
	if !cfg.TrackMemories {
		t.Error("re-init flipped track_memories back to false")
	}
}

// F2: track_memories true while memories/ is still gitignored must WARN, not
// claim memories are committed.
func TestDoctorWarnsWhenTrackedButIgnored(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".issues")
	if _, err := store.InitWith(dir, "spike", false); err != nil {
		t.Fatalf("init: %v", err)
	}
	// Flip config to tracked without re-init removing the ignore line.
	if _, err := store.InitWith(dir, "spike", true); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	s := &store.Store{Dir: dir}
	if !s.MemoriesIgnored() {
		t.Fatal("expected memories/ to still be gitignored")
	}
	rep, err := s.Doctor()
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	var found bool
	for _, c := range rep.Checks {
		if c.Name == "memories" {
			found = true
			if c.Status != store.CheckWarn {
				t.Fatalf("memories check status = %q, want warn (%s)", c.Status, c.Details)
			}
		}
	}
	if !found {
		t.Fatal("doctor has no memories check")
	}
	if !rep.Healthy {
		t.Error("a warn must not make the report unhealthy")
	}
}

// F8: MemoriesIgnored must accept broader spellings than the old literal set.
func TestMemoriesIgnoredVariants(t *testing.T) {
	cases := map[string]bool{
		"memories/\n":    true,
		"./memories/\n":  true,
		"/memories\n":    true,
		"memories/**\n":  true,
		"memories/*\n":   true,
		"# memories\n":   false,
		"memories.txt\n": false,
	}
	for body, want := range cases {
		dir := filepath.Join(t.TempDir(), ".issues")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, store.GitignoreName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &store.Store{Dir: dir}
		if got := s.MemoriesIgnored(); got != want {
			t.Errorf("MemoriesIgnored(%q) = %v, want %v", body, got, want)
		}
	}
}

// F12: the empty memories map renders schema_version alone; a keyword with no
// match yields an empty list.
func TestEmptyMemoriesAndNoMatch(t *testing.T) {
	if got := store.MemoriesJSON(nil); got != `{"schema_version":1}` {
		t.Fatalf("empty memories map = %s", got)
	}
	s := wavebStore(t)
	if _, _, err := s.Remember("only value here", "k1", time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.SearchMemories("zzz-no-match")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("no-match returned %d memories", len(got))
	}
}
