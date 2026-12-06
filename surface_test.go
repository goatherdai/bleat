package bleat_test

// Behavioral coverage of the public surface beyond the issue lifecycle:
// discovery, init semantics, filtering, config/paths, doctor, the import/
// export quartet, and the AddComment/AddNote text policy. Like facade_test.go
// this file imports ONLY the public facade (plus stdlib), proving the surface
// is sufficient without reaching into internal/.

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat"
)

// Example is the compile-checked typical lifecycle: discover or init, create,
// claim, close. It carries no Output comment, so it is compiled but not run.
func Example() {
	st, err := bleat.Discover(".")
	if errors.Is(err, bleat.ErrNotInitialized) {
		st, err = bleat.Init(bleat.DefaultDir("."), "acme")
	}
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := st.Config()
	if err != nil {
		log.Fatal(err)
	}
	id, err := st.NewID(cfg.Prefix)
	if err != nil {
		log.Fatal(err)
	}
	iss := &bleat.Issue{ID: id, Title: "first", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(time.Now())}
	if err := st.Save(iss); err != nil {
		log.Fatal(err)
	}
	if err := st.Claim(iss, "alice", time.Now()); err != nil {
		log.Fatal(err)
	}
	if err := st.CloseIssue(iss, "done", time.Now()); err != nil {
		log.Fatal(err)
	}
}

func TestDiscoverNotInitialized(t *testing.T) {
	// BLEAT_DIR short-circuits the upward walk, so pointing it at a
	// nonexistent path guarantees no ancestor's live store can be found.
	missing := filepath.Join(t.TempDir(), "absent", bleat.DirName)
	t.Setenv("BLEAT_DIR", missing)
	if _, err := bleat.Discover("."); !errors.Is(err, bleat.ErrNotInitialized) {
		t.Fatalf("Discover with BLEAT_DIR=%s: err=%v, want ErrNotInitialized", missing, err)
	}
}

func TestDiscoverViaEnv(t *testing.T) {
	s := newStore(t)
	t.Setenv("BLEAT_DIR", s.Dir())
	got, err := bleat.Discover("")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if got.Dir() != s.Dir() {
		t.Fatalf("Discover dir = %q, want %q", got.Dir(), s.Dir())
	}
}

func TestDefaultDir(t *testing.T) {
	start := t.TempDir()
	t.Setenv("BLEAT_DIR", "")
	if got, want := bleat.DefaultDir(start), filepath.Join(start, bleat.DirName); got != want {
		t.Fatalf("DefaultDir = %q, want %q", got, want)
	}
	env := filepath.Join(start, "elsewhere", bleat.DirName)
	t.Setenv("BLEAT_DIR", env)
	if got := bleat.DefaultDir(start); got != env {
		t.Fatalf("DefaultDir with BLEAT_DIR = %q, want %q", got, env)
	}
}

func TestInitWithTrackMemoriesOptInOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), bleat.DirName)
	s, err := bleat.InitWith(dir, "bt", true)
	if err != nil {
		t.Fatalf("InitWith: %v", err)
	}
	cfg, err := s.Config()
	if err != nil || !cfg.TrackMemories || cfg.Prefix != "bt" {
		t.Fatalf("config = %+v err=%v, want prefix bt with track_memories", cfg, err)
	}
	if s.MemoriesIgnored() {
		t.Fatalf("tracked memories must not be gitignored")
	}

	// Re-init with trackMemories=false must NOT turn tracking off, and an
	// empty prefix keeps the stored one.
	s2, err := bleat.InitWith(dir, "", false)
	if err != nil {
		t.Fatalf("re-InitWith: %v", err)
	}
	cfg, err = s2.Config()
	if err != nil || !cfg.TrackMemories || cfg.Prefix != "bt" {
		t.Fatalf("re-init config = %+v err=%v, want preserved opt-in and prefix", cfg, err)
	}

	// The default Init gitignores memories.
	fresh, err := bleat.Init(filepath.Join(t.TempDir(), bleat.DirName), "bt")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !fresh.MemoriesIgnored() {
		t.Fatalf("default Init must gitignore memories")
	}
}

func TestListWithFilter(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	issues := []*bleat.Issue{
		{ID: "bt-a", Title: "alpha", Status: bleat.StatusOpen, Priority: 1, CreatedAt: bleat.NewT(now)},
		{ID: "bt-b", Title: "beta", Status: bleat.StatusClosed, Priority: 2, CreatedAt: bleat.NewT(now)},
		{ID: "bt-c", Title: "gamma", Status: bleat.StatusOpen, Priority: 2, CreatedAt: bleat.NewT(now)},
	}
	for _, i := range issues {
		if err := s.Save(i); err != nil {
			t.Fatalf("Save %s: %v", i.ID, err)
		}
	}

	open, err := s.List(bleat.Filter{Statuses: []string{bleat.StatusOpen}})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(open) != 2 {
		t.Fatalf("open list = %v, want 2", ids(open))
	}
	for _, i := range open {
		if i.Status != bleat.StatusOpen {
			t.Fatalf("filter leaked %s (%s)", i.ID, i.Status)
		}
	}

	p2 := 2
	both, err := s.List(bleat.Filter{Statuses: []string{bleat.StatusOpen}, Priority: &p2})
	if err != nil {
		t.Fatalf("List priority: %v", err)
	}
	if ids(both) != "bt-c" {
		t.Fatalf("open+p2 = %v, want [bt-c]", ids(both))
	}

	one, err := s.List(bleat.Filter{Limit: 1})
	if err != nil {
		t.Fatalf("List limit: %v", err)
	}
	if len(one) != 1 {
		t.Fatalf("limit 1 returned %d", len(one))
	}
}

func TestConfigPathExistsLoadAll(t *testing.T) {
	s := newStore(t)
	now := time.Now()

	cfg, err := s.Config()
	if err != nil || cfg.Prefix != "bt" {
		t.Fatalf("Config = %+v err=%v, want prefix bt", cfg, err)
	}
	if s.Exists("bt-none") {
		t.Fatalf("Exists must be false for an unwritten id")
	}
	iss := &bleat.Issue{ID: "bt-z", Title: "z", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !s.Exists("bt-z") {
		t.Fatalf("Exists must be true after Save")
	}
	if want := filepath.Join(s.Dir(), "bt-z.json"); s.Path("bt-z") != want {
		t.Fatalf("Path = %q, want %q", s.Path("bt-z"), want)
	}
	iss2 := &bleat.Issue{ID: "bt-a", Title: "a", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss2); err != nil {
		t.Fatalf("Save 2: %v", err)
	}
	all, err := s.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if ids(all) != "bt-a,bt-z" {
		t.Fatalf("LoadAll = %v, want sorted [bt-a bt-z]", ids(all))
	}
}

func TestDoctorHealthy(t *testing.T) {
	s := newStore(t)
	rep, err := s.Doctor()
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if !rep.Healthy || rep.Failed() != 0 || len(rep.Checks) == 0 {
		t.Fatalf("doctor on a fresh store: healthy=%v failed=%d checks=%d", rep.Healthy, rep.Failed(), len(rep.Checks))
	}
}

func TestImportExportRoundTrip(t *testing.T) {
	src := newStore(t)
	now := time.Now()
	issues := []*bleat.Issue{
		{
			ID: "bt-r1", Title: "one", Status: bleat.StatusOpen, Priority: 2, CreatedAt: bleat.NewT(now),
			Notes:        "a note",
			Dependencies: []bleat.Dependency{{DependsOnID: "bt-r2", Type: bleat.DepBlocks, CreatedAt: bleat.NewT(now)}},
			Comments:     []bleat.Comment{{ID: "c1", Author: "greg", Text: "hi", CreatedAt: bleat.NewT(now)}},
		},
		{ID: "bt-r2", Title: "two", Status: bleat.StatusClosed, Priority: 1, CreatedAt: bleat.NewT(now), CloseReason: "done", ClosedAt: bleat.NewT(now)},
	}
	for _, i := range issues {
		if err := src.Save(i); err != nil {
			t.Fatalf("Save %s: %v", i.ID, err)
		}
	}
	var export bytes.Buffer
	n, err := src.ExportJSONL(&export)
	if err != nil || n != 2 {
		t.Fatalf("ExportJSONL: n=%d err=%v", n, err)
	}

	dst := newStore(t)
	plan, err := dst.PlanJSONL(bytes.NewReader(export.Bytes()))
	if err != nil {
		t.Fatalf("PlanJSONL: %v", err)
	}
	if plan.WouldImport != 2 || plan.ExistingIDs != 0 || plan.Skipped != 0 {
		t.Fatalf("plan = %+v, want 2 would-import", plan)
	}
	if all, err := dst.LoadAll(); err != nil || len(all) != 0 {
		t.Fatalf("PlanJSONL must write nothing: n=%d err=%v", len(all), err)
	}
	res, err := dst.ImportJSONL(bytes.NewReader(export.Bytes()))
	if err != nil || res.Imported != 2 || res.Skipped != 0 {
		t.Fatalf("ImportJSONL: res=%+v err=%v", res, err)
	}
	var reexport bytes.Buffer
	if _, err := dst.ExportJSONL(&reexport); err != nil {
		t.Fatalf("re-ExportJSONL: %v", err)
	}
	if !bytes.Equal(export.Bytes(), reexport.Bytes()) {
		t.Fatalf("round-trip not byte-identical:\n src=%s\n dst=%s", export.String(), reexport.String())
	}

	// Import OVERWRITES existing ids rather than skipping them: Skipped counts
	// only id-less lines, and the plan reports collisions via ExistingIDs.
	res, err = dst.ImportJSONL(bytes.NewReader(export.Bytes()))
	if err != nil || res.Imported != 2 || res.Skipped != 0 {
		t.Fatalf("re-import: res=%+v err=%v, want both ids re-saved", res, err)
	}
	replan, err := dst.PlanJSONL(bytes.NewReader(export.Bytes()))
	if err != nil || replan.ExistingIDs != 2 || replan.WouldImport != 2 {
		t.Fatalf("re-plan: plan=%+v err=%v, want 2 existing ids", replan, err)
	}

	// The file-based pair agrees with the reader-based pair.
	path := filepath.Join(t.TempDir(), "export.jsonl")
	if err := os.WriteFile(path, export.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	fresh := newStore(t)
	fplan, err := fresh.PlanFile(path, nil)
	if err != nil || fplan.WouldImport != 2 {
		t.Fatalf("PlanFile: plan=%+v err=%v", fplan, err)
	}
	fres, err := fresh.ImportFile(path, nil)
	if err != nil || fres.Imported != 2 {
		t.Fatalf("ImportFile: res=%+v err=%v", fres, err)
	}
}

func TestAddCommentNoteTextPolicy(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	iss := &bleat.Issue{ID: "bt-tp", Title: "t", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss); err != nil {
		t.Fatalf("Save: %v", err)
	}
	before := *iss

	for _, text := range []string{"", "   ", "\t\n"} {
		if _, err := s.AddComment(iss, "alice", text, now); err == nil {
			t.Fatalf("AddComment(%q) must error", text)
		}
		if err := s.AddNote(iss, text, now); err == nil {
			t.Fatalf("AddNote(%q) must error", text)
		}
	}
	// Rejection happens before any mutation: the in-memory issue is untouched.
	if len(iss.Comments) != len(before.Comments) || iss.Notes != before.Notes || !iss.UpdatedAt.Time.Equal(before.UpdatedAt.Time) {
		t.Fatalf("rejected text mutated the issue: %+v", iss)
	}
	// And nothing was persisted.
	got, err := s.Load("bt-tp")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Comments) != 0 || got.Notes != "" {
		t.Fatalf("rejected text persisted: comments=%d notes=%q", len(got.Comments), got.Notes)
	}

	// Surrounding whitespace is trimmed, mirroring the CLI's textArg.
	c, err := s.AddComment(iss, "alice", "  padded comment \n", now)
	if err != nil || c.Text != "padded comment" {
		t.Fatalf("AddComment trim: text=%q err=%v", c.Text, err)
	}
	if err := s.AddNote(iss, "  padded note  ", now); err != nil {
		t.Fatalf("AddNote trim: %v", err)
	}
	got, _ = s.Load("bt-tp")
	if got.Notes != "padded note" || len(got.Comments) != 1 || got.Comments[0].Text != "padded comment" {
		t.Fatalf("trimmed text not persisted: notes=%q comments=%+v", got.Notes, got.Comments)
	}
	// Success updates the caller's issue in place.
	if len(iss.Comments) != 1 || iss.Notes != "padded note" {
		t.Fatalf("caller issue not updated after success: %+v", iss)
	}
}

func TestAddCommentSaveFailureLeavesCallerUntouched(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	// An id whose parent directory does not exist makes the atomic write fail
	// (the temp file cannot be created), exercising the failed-Save path.
	iss := &bleat.Issue{ID: "missing-dir/bt-x", Title: "t", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	before := *iss
	if _, err := s.AddComment(iss, "alice", "hello", now); err == nil {
		t.Fatalf("AddComment with failing Save must error")
	}
	if len(iss.Comments) != 0 || !iss.UpdatedAt.Time.Equal(before.UpdatedAt.Time) {
		t.Fatalf("failed Save mutated the caller's issue: %+v", iss)
	}
	if err := s.AddNote(iss, "hello", now); err == nil {
		t.Fatalf("AddNote with failing Save must error")
	}
	if iss.Notes != "" || !iss.UpdatedAt.Time.Equal(before.UpdatedAt.Time) {
		t.Fatalf("failed Save mutated the caller's notes: %+v", iss)
	}
}

func TestClaimKeepsPriorAssignee(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	iss := &bleat.Issue{ID: "bt-cl", Title: "t", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.Claim(iss, "alice", now); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	later := now.Add(time.Hour)
	if err := s.Claim(iss, "bob", later); err != nil {
		t.Fatalf("re-Claim: %v", err)
	}
	got, err := s.Load("bt-cl")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Assignee != "alice" {
		t.Fatalf("re-claim assignee = %q, want prior assignee alice", got.Assignee)
	}
	if !got.StartedAt.Time.Equal(later.UTC()) {
		t.Fatalf("re-claim started_at = %v, want refreshed %v", got.StartedAt.Time, later.UTC())
	}
}

// The stored bytes behind Revision are reachable through the facade and match
// what is actually on disk.
func TestStoredBytesMatchDisk(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	iss := &bleat.Issue{ID: "bt-sb", Title: "t", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss); err != nil {
		t.Fatalf("Save: %v", err)
	}
	onDisk, err := os.ReadFile(s.Path("bt-sb"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(onDisk, bleat.StoredBytes(iss)) {
		t.Fatalf("StoredBytes differs from the file on disk")
	}
	line := bleat.ExportBytes(iss)
	if strings.Contains(string(line), "\n") || !strings.HasPrefix(string(line), "{") {
		t.Fatalf("ExportBytes must be one JSON line: %q", line)
	}
	if bleat.Revision(iss) == "" {
		t.Fatalf("Revision must be non-empty")
	}
}
