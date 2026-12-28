package bleat_test

// Coverage of the M6 facade extensions: composed Create/Update, dep
// achieved-semantics, filter defaults, the ready cap and Where assembly.
// Like facade_test.go this file imports ONLY the public facade (plus
// stdlib), proving the composed surface is sufficient without internal/.

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat"
)

var composeNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func TestCreateDefaults(t *testing.T) {
	s := newStore(t)
	iss, err := s.Create(bleat.CreateSpec{Title: "first", Actor: "alice"}, composeNow)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(iss.ID, "bt-") {
		t.Fatalf("id = %q, want store-prefix generation", iss.ID)
	}
	if iss.Status != bleat.StatusOpen || iss.Priority != 2 || iss.IssueType != "task" {
		t.Fatalf("defaults: status=%q priority=%d type=%q", iss.Status, iss.Priority, iss.IssueType)
	}
	if iss.CreatedBy != "alice" || iss.CreatedAt.IsZero() || iss.UpdatedAt.IsZero() {
		t.Fatalf("stamps: by=%q created_zero=%v", iss.CreatedBy, iss.CreatedAt.IsZero())
	}
	got, err := s.Load(iss.ID)
	if err != nil || got.Title != "first" {
		t.Fatalf("Create did not persist: err=%v", err)
	}
}

func TestCreateValidation(t *testing.T) {
	s := newStore(t)
	p9 := 9
	neg := -1
	cases := []struct {
		spec bleat.CreateSpec
		want string
	}{
		{bleat.CreateSpec{Title: "  "}, "title required"},
		{bleat.CreateSpec{Title: "t", Priority: &p9}, "priority must be 0-4"},
		{bleat.CreateSpec{Title: "t", Estimate: &neg}, `invalid estimate value "-1"`},
		{bleat.CreateSpec{Title: "t", Deps: []string{"bt-ghost"}}, "unknown dependency target: bt-ghost"},
	}
	for _, c := range cases {
		if _, err := s.Create(c.spec, composeNow); err == nil || err.Error() != c.want {
			t.Fatalf("Create(%+v): err=%v, want %q", c.spec, err, c.want)
		}
	}
	if _, err := s.Create(bleat.CreateSpec{Title: "t", ID: "bt-dup"}, composeNow); err != nil {
		t.Fatalf("Create explicit id: %v", err)
	}
	if _, err := s.Create(bleat.CreateSpec{Title: "t", ID: "bt-dup"}, composeNow); err == nil || err.Error() != "issue bt-dup already exists" {
		t.Fatalf("duplicate id: err=%v", err)
	}
}

func TestCreateDepsForwardAndReverse(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"bt-fwd", "bt-rev"} {
		if _, err := s.Create(bleat.CreateSpec{Title: id, ID: id}, composeNow); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	iss, err := s.Create(bleat.CreateSpec{
		Title: "child", ID: "bt-child", Actor: "alice",
		Deps: []string{"bt-fwd,related:bt-rev", "blocks:bt-fwd", "bt-child"},
	}, composeNow)
	if err != nil {
		t.Fatalf("Create with deps: %v", err)
	}
	// Forward edges land on the new issue (blocks + related); the self-spec
	// is skipped; the comma-split entry is honored.
	if len(iss.Dependencies) != 2 || !iss.HasDep("bt-fwd") || !iss.HasDep("bt-rev") {
		t.Fatalf("forward deps = %+v", iss.Dependencies)
	}
	// The reverse `blocks:` spec stores the edge on the TARGET instead.
	fwd, _ := s.Load("bt-fwd")
	if !fwd.HasDep("bt-child") {
		t.Fatalf("reverse blocks edge not stored on target: %+v", fwd.Dependencies)
	}
	for _, d := range fwd.Dependencies {
		if d.DependsOnID == "bt-child" && (d.Type != bleat.DepBlocks || d.CreatedBy != "alice") {
			t.Fatalf("reverse edge = %+v, want blocks by alice", d)
		}
	}
}

func TestUpdatePolicy(t *testing.T) {
	s := newStore(t)
	if _, err := s.Create(bleat.CreateSpec{Title: "t", ID: "bt-u", Assignee: "alice"}, composeNow); err != nil {
		t.Fatalf("seed: %v", err)
	}
	empty := ""
	// Present-empty clears; notes append.
	iss, err := s.Update("bt-u", bleat.UpdateSpec{Assignee: &empty, Notes: "line one"}, composeNow)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if iss.Assignee != "" || iss.Notes != "line one" {
		t.Fatalf("clear/append: assignee=%q notes=%q", iss.Assignee, iss.Notes)
	}
	if _, err := s.Update("bt-u", bleat.UpdateSpec{Notes: "line two"}, composeNow); err != nil {
		t.Fatalf("Update notes 2: %v", err)
	}
	got, _ := s.Load("bt-u")
	if got.Notes != "line one\nline two" {
		t.Fatalf("notes = %q", got.Notes)
	}
	// Absent fields leave the issue untouched; a no-op call is refused.
	if _, err := s.Update("bt-u", bleat.UpdateSpec{}, composeNow); err == nil || err.Error() != "nothing to update" {
		t.Fatalf("no-op update: err=%v", err)
	}
	// Present-empty status is a NO-OP (CLI parity), not a validation error.
	if _, err := s.Update("bt-u", bleat.UpdateSpec{Status: &empty}, composeNow); err == nil || err.Error() != "nothing to update" {
		t.Fatalf("present-empty status: err=%v, want nothing to update", err)
	}
	// Validation messages mirror the CLI.
	badStatus := "bogus"
	if _, err := s.Update("bt-u", bleat.UpdateSpec{Status: &badStatus}, composeNow); err == nil || !strings.Contains(err.Error(), "use open, in_progress or closed") {
		t.Fatalf("bad status: err=%v", err)
	}
	if _, err := s.Update("bt-u", bleat.UpdateSpec{Title: &empty}, composeNow); err == nil || err.Error() != "title cannot be empty" {
		t.Fatalf("empty title: err=%v", err)
	}
	// Claim is atomic and refuses closed issues.
	if _, err := s.Update("bt-u", bleat.UpdateSpec{Claim: true, Actor: "bob"}, composeNow); err != nil {
		t.Fatalf("claim: %v", err)
	}
	got, _ = s.Load("bt-u")
	if got.Status != bleat.StatusInProgress || got.Assignee != "bob" || got.StartedAt.IsZero() {
		t.Fatalf("claim state: %+v", got)
	}
	if err := s.CloseIssue(got, "", composeNow); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := s.Update("bt-u", bleat.UpdateSpec{Claim: true}, composeNow); err == nil || err.Error() != "cannot claim closed issue bt-u" {
		t.Fatalf("claim closed: err=%v", err)
	}
}

func TestDepAchievedSemantics(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"bt-a", "bt-b"} {
		if _, err := s.Create(bleat.CreateSpec{Title: id, ID: id}, composeNow); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	res, err := s.AddDep("bt-a", "bt-b", "relates-to", "alice", composeNow)
	if err != nil || res.Action != "added" || res.Type != bleat.DepRelated {
		t.Fatalf("AddDep: res=%+v err=%v", res, err)
	}
	// A duplicate add is unchanged regardless of the requested type, and
	// reports the type the store actually holds (related), not the default.
	res, err = s.AddDep("bt-a", "bt-b", "", "alice", composeNow)
	if err != nil || res.Action != "unchanged" || res.Type != bleat.DepRelated || len(res.Types) != 0 {
		t.Fatalf("duplicate AddDep: res=%+v err=%v", res, err)
	}
	if _, err := s.AddDep("bt-a", "bt-ghost", "", "alice", composeNow); err == nil || err.Error() != "unknown dependency target: bt-ghost" {
		t.Fatalf("unknown target: err=%v", err)
	}
	// A typed remove that does not match is unchanged; the matching one removes.
	res, err = s.RemoveDep("bt-a", "bt-b", "blocks", composeNow)
	if err != nil || res.Action != "unchanged" {
		t.Fatalf("typed mismatch remove: res=%+v err=%v", res, err)
	}
	res, err = s.RemoveDep("bt-a", "bt-b", "relates-to", composeNow)
	if err != nil || res.Action != "removed" || res.Type != bleat.DepRelated {
		t.Fatalf("remove: res=%+v err=%v", res, err)
	}
	res, err = s.RemoveDep("bt-a", "bt-b", "", composeNow)
	if err != nil || res.Action != "unchanged" {
		t.Fatalf("absent remove: res=%+v err=%v", res, err)
	}
	// An empty type removes edges of any type.
	if _, err := s.AddDep("bt-a", "bt-b", "parent", "alice", composeNow); err != nil {
		t.Fatalf("AddDep parent: %v", err)
	}
	res, err = s.RemoveDep("bt-a", "bt-b", "", composeNow)
	if err != nil || res.Action != "removed" || res.Type != bleat.DepParent ||
		len(res.Types) != 1 || res.Types[0] != bleat.DepParent {
		t.Fatalf("untyped remove: res=%+v err=%v", res, err)
	}
}

func TestQueryHelpersAndWhere(t *testing.T) {
	s := newStore(t)
	lf := bleat.DefaultListFilter(bleat.Filter{})
	if len(lf.Statuses) != 2 || lf.Statuses[0] != bleat.StatusOpen || lf.Statuses[1] != bleat.StatusInProgress {
		t.Fatalf("list defaults = %v", lf.Statuses)
	}
	rf := bleat.DefaultReadyFilter(bleat.Filter{})
	if len(rf.Statuses) != 1 || rf.Statuses[0] != bleat.StatusOpen {
		t.Fatalf("ready defaults = %v", rf.Statuses)
	}
	custom := bleat.DefaultListFilter(bleat.Filter{Statuses: []string{bleat.StatusClosed}})
	if len(custom.Statuses) != 1 || custom.Statuses[0] != bleat.StatusClosed {
		t.Fatalf("caller statuses must win: %v", custom.Statuses)
	}
	rows := []*bleat.Issue{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	if got := bleat.CapReady(rows, 2); len(got) != 2 {
		t.Fatalf("CapReady(2) = %d rows", len(got))
	}
	if got := bleat.CapReady(rows, 0); len(got) != 3 {
		t.Fatalf("CapReady(0) must lift the cap, got %d", len(got))
	}
	if err := bleat.ValidateLimit(-1); err == nil || err.Error() != `invalid limit value "-1"` {
		t.Fatalf("ValidateLimit(-1): %v", err)
	}
	if err := bleat.ValidateLimit(0); err != nil {
		t.Fatalf("ValidateLimit(0): %v", err)
	}
	if bleat.ReadyDefaultLimit != 100 || bleat.SearchDefaultLimit != 50 {
		t.Fatalf("default limits = %d/%d, want 100/50", bleat.ReadyDefaultLimit, bleat.SearchDefaultLimit)
	}
	for _, id := range []string{"bt-w1", "bt-w2"} {
		if _, err := s.Create(bleat.CreateSpec{Title: id, ID: id}, composeNow); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	w, err := s.Where()
	if err != nil || w.Path != s.Dir() || w.Prefix != "bt" || w.IssueCount != 2 {
		t.Fatalf("Where = %+v err=%v", w, err)
	}
}

// A reverse blocks: target that passes Exists but fails Load (corrupt file)
// must be caught BEFORE any write: no new-issue file, no dangling edge on
// the earlier target (the facade's deliberate improvement over cmdCreate).
func TestCreateReverseDepFailureLeavesNoResidue(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"bt-ok", "bt-bad"} {
		if _, err := s.Create(bleat.CreateSpec{Title: id, ID: id}, composeNow); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	if err := os.WriteFile(s.Path("bt-bad"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("corrupt target: %v", err)
	}
	_, err := s.Create(bleat.CreateSpec{Title: "child", ID: "bt-child", Deps: []string{"blocks:bt-ok", "blocks:bt-bad"}}, composeNow)
	if err == nil {
		t.Fatalf("expected the reverse-target Load failure")
	}
	if s.Exists("bt-child") {
		t.Fatalf("new issue file left behind after reverse-target failure")
	}
	ok, err := s.Load("bt-ok")
	if err != nil {
		t.Fatalf("Load bt-ok: %v", err)
	}
	if ok.HasDep("bt-child") {
		t.Fatalf("dangling reverse edge on bt-ok: %+v", ok.Dependencies)
	}
}

// The SAVE-failure branch (not the pre-write Load branch): the second
// reverse target lives in a READ-ONLY subdirectory — its file Loads fine,
// but writeFileAtomic creates its temp file in filepath.Dir(target path),
// which a 0555 directory refuses deterministically. So Save fails mid-loop
// AFTER the new issue was written: the explicit-id file must be removed
// (wroteNew, not reserved) and the first target's edge unwound.
func TestCreateReverseSaveFailureUnwinds(t *testing.T) {
	// The injection relies on POSIX directory write permission: chmod 0555
	// does NOT refuse file creation on Windows (it only toggles the
	// read-only attribute) and root bypasses it, so the Save-failure branch
	// would fail open there. Skip with the reason named instead of
	// reddening those legs; ubuntu/macos CI run as non-root POSIX users.
	if runtime.GOOS == "windows" {
		t.Skip("chmod 0555 does not refuse file creation on Windows (read-only attribute only); the Save-failure injection needs POSIX directory permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory write permissions; the Save-failure injection would fail open")
	}
	s := newStore(t)
	if _, err := s.Create(bleat.CreateSpec{Title: "ok", ID: "bt-ok"}, composeNow); err != nil {
		t.Fatalf("seed bt-ok: %v", err)
	}
	roDir := filepath.Join(s.Dir(), "ro")
	if err := os.Mkdir(roDir, 0o755); err != nil {
		t.Fatalf("mkdir ro: %v", err)
	}
	t.Cleanup(func() { os.Chmod(roDir, 0o755) })
	bad := &bleat.Issue{ID: "ro/bt-bad", Title: "bad", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(composeNow)}
	if err := s.Save(bad); err != nil {
		t.Fatalf("seed ro/bt-bad: %v", err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatalf("chmod ro: %v", err)
	}
	// Explicit id: reserved==false, so only wroteNew can remove the file.
	_, err := s.Create(bleat.CreateSpec{Title: "child", ID: "bt-child", Deps: []string{"blocks:bt-ok", "blocks:ro/bt-bad"}}, composeNow)
	if err == nil {
		t.Fatalf("expected the reverse-target Save failure")
	}
	if s.Exists("bt-child") {
		t.Fatalf("explicit-id new issue file left behind after reverse Save failure")
	}
	ok, err := s.Load("bt-ok")
	if err != nil {
		t.Fatalf("Load bt-ok: %v", err)
	}
	if ok.HasDep("bt-child") {
		t.Fatalf("reverse edge on bt-ok not unwound: %+v", ok.Dependencies)
	}
	// Generated-id case: the reservation must also be removed (LoadAll is a
	// flat scan, so the nested ro/bt-bad file is invisible to the count).
	before, err := s.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	_, err = s.Create(bleat.CreateSpec{Title: "child2", Deps: []string{"blocks:bt-ok", "blocks:ro/bt-bad"}}, composeNow)
	if err == nil {
		t.Fatalf("expected the reverse-target Save failure (generated id)")
	}
	after, err := s.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll after: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("generated-id residue: %d issues before, %d after", len(before), len(after))
	}
	ok, _ = s.Load("bt-ok")
	if len(ok.Dependencies) != 0 {
		t.Fatalf("bt-ok edges after generated-id failure: %+v", ok.Dependencies)
	}
}
