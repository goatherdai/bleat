package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/billy/internal/store"
)

func wavebStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Init(filepath.Join(t.TempDir(), ".issues"), "spike")
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	return s
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Hello, World!":       "hello-world",
		"  spaced  out  ":     "spaced-out",
		"a--b__c":             "a-b-c",
		"already-slugged":     "already-slugged",
		"!!!":                 "",
		"UPPER_case 123":      "upper-case-123",
		"trailing---":         "trailing",
		"Keep diffs small":    "keep-diffs-small",
		"unicode: café → ok?": "unicode-caf-ok",
	}
	for in, want := range cases {
		if got := store.Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	long := store.Slugify(strings.Repeat("word ", 40))
	if len(long) > 64 {
		t.Errorf("slug length %d exceeds cap: %q", len(long), long)
	}
	if strings.HasSuffix(long, "-") || strings.HasPrefix(long, "-") {
		t.Errorf("slug keeps an edge dash: %q", long)
	}
}

func TestMemoryLifecycle(t *testing.T) {
	s := wavebStore(t)
	now := time.Date(2026, 12, 6, 1, 2, 3, 400000000, time.UTC)

	m, existed, err := s.Remember("Keep diffs small", "", now)
	if err != nil {
		t.Fatalf("remember: %v", err)
	}
	if existed {
		t.Fatal("first remember reported an existing key")
	}
	if m.Key != "keep-diffs-small" || m.Value != "Keep diffs small" {
		t.Fatalf("memory = %+v", m)
	}
	if _, err := os.Stat(s.MemoryPath(m.Key)); err != nil {
		t.Fatalf("memory file missing: %v", err)
	}

	got, found, err := s.LoadMemory("keep-diffs-small")
	if err != nil || !found || got.Value != "Keep diffs small" {
		t.Fatalf("load = %+v found=%v err=%v", got, found, err)
	}

	// Update in place preserves created_at.
	later := now.Add(time.Hour)
	m2, existed, err := s.Remember("Keep diffs tiny", "keep-diffs-small", later)
	if err != nil || !existed {
		t.Fatalf("update: existed=%v err=%v", existed, err)
	}
	if m2.Value != "Keep diffs tiny" {
		t.Fatalf("value not updated: %+v", m2)
	}
	if !m2.CreatedAt.Time.Equal(now) {
		t.Fatalf("created_at not preserved: %v want %v", m2.CreatedAt.Time, now)
	}
	if !m2.UpdatedAt.Time.Equal(later) {
		t.Fatalf("updated_at = %v want %v", m2.UpdatedAt.Time, later)
	}

	all, err := s.ListMemories()
	if err != nil || len(all) != 1 || all[0].Key != "keep-diffs-small" {
		t.Fatalf("list = %+v err=%v", all, err)
	}
	more, _, err := s.Remember("alpha note", "", later)
	if err != nil {
		t.Fatal(err)
	}
	all, _ = s.ListMemories()
	if len(all) != 2 || all[0].Key != more.Key {
		t.Fatalf("list not sorted by key: %+v", all)
	}

	if deleted, err := s.Forget("keep-diffs-small"); err != nil || !deleted {
		t.Fatalf("forget = %v %v", deleted, err)
	}
	if _, found, _ := s.LoadMemory("keep-diffs-small"); found {
		t.Fatal("memory survived forget")
	}
	if deleted, err := s.Forget("keep-diffs-small"); err != nil || deleted {
		t.Fatalf("second forget = %v %v", deleted, err)
	}
}

func TestRememberRejectsBadKeys(t *testing.T) {
	s := wavebStore(t)
	for _, key := range []string{"../escape", "a/b", ".hidden", "has space"} {
		if _, _, err := s.Remember("text", key, time.Now()); err == nil {
			t.Errorf("remember accepted key %q", key)
		}
	}
	if _, _, err := s.Remember("   ", "", time.Now()); err == nil {
		t.Fatal("remember accepted empty text")
	}
	if _, _, err := s.Remember("!!!", "", time.Now()); err == nil {
		t.Fatal("remember accepted text with no slug")
	}
}

func TestSearchMemoriesKeyword(t *testing.T) {
	s := wavebStore(t)
	now := time.Now()
	if _, _, err := s.Remember("Prefer table tests", "testing", now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Remember("Commit small", "git-hygiene", now); err != nil {
		t.Fatal(err)
	}
	byKey, _ := s.SearchMemories("HYGIENE")
	if len(byKey) != 1 || byKey[0].Key != "git-hygiene" {
		t.Fatalf("key filter = %+v", byKey)
	}
	byValue, _ := s.SearchMemories("table")
	if len(byValue) != 1 || byValue[0].Key != "testing" {
		t.Fatalf("value filter = %+v", byValue)
	}
	all, _ := s.SearchMemories("")
	if len(all) != 2 {
		t.Fatalf("empty keyword = %d memories", len(all))
	}
}

func TestInitWritesMemoriesGitignore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".issues")
	if _, err := store.Init(dir, "spike"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, store.GitignoreName))
	if err != nil {
		t.Fatalf("gitignore missing: %v", err)
	}
	if !strings.Contains(string(b), "memories/") {
		t.Fatalf("gitignore does not ignore memories: %q", b)
	}
	if !strings.Contains(string(b), ".*.tmp") {
		t.Fatalf("gitignore does not ignore temp files: %q", b)
	}

	tracked := filepath.Join(t.TempDir(), ".issues")
	if _, err := store.InitWith(tracked, "spike", true); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(filepath.Join(tracked, store.GitignoreName))
	if err != nil {
		t.Fatalf("gitignore missing: %v", err)
	}
	if strings.Contains(string(b), "memories/") {
		t.Fatalf("track_memories still ignores memories: %q", b)
	}
	cfg, err := os.ReadFile(filepath.Join(tracked, store.ConfigName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), `"track_memories": true`) {
		t.Fatalf("config lacks track_memories: %q", cfg)
	}
}

func TestMemoryEnvelopes(t *testing.T) {
	cases := []struct{ name, got, want string }{
		{"remember",
			store.RememberJSON("remembered", "keep-diffs-small", "Keep diffs small"),
			`{"action":"remembered","key":"keep-diffs-small","schema_version":1,"value":"Keep diffs small"}`},
		{"remember-updated",
			store.RememberJSON("updated", "k", "v"),
			`{"action":"updated","key":"k","schema_version":1,"value":"v"}`},
		{"recall-found",
			store.RecallJSON(true, "k", "v"),
			`{"found":true,"key":"k","schema_version":1,"value":"v"}`},
		{"recall-missing",
			store.RecallJSON(false, "k", ""),
			`{"found":false,"key":"k","schema_version":1,"value":""}`},
		{"forget",
			store.ForgetJSON(true, "k"),
			`{"deleted":"true","key":"k","schema_version":1}`},
		{"forget-missing",
			store.ForgetJSON(false, "k"),
			`{"deleted":"false","key":"k","schema_version":1}`},
		{"memories",
			store.MemoriesJSON([]*store.Memory{{Key: "b", Value: "two"}, {Key: "a", Value: "one"}}),
			`{"schema_version":1,"a":"one","b":"two"}`},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s envelope\n got: %s\nwant: %s", c.name, c.got, c.want)
		}
	}
	// deleted must be a STRING, not a JSON bool (bd quirk).
	if got := store.ForgetJSON(true, "k"); strings.Contains(got, `"deleted":true`) {
		t.Fatalf("deleted rendered as a bool: %s", got)
	}
}
