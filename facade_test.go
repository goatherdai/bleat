package bleat_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/goatherdai/bleat"
)

// newStore initialises a facade store in a temp dir. This file deliberately
// imports ONLY the public facade (plus stdlib) to prove the surface is
// sufficient for issue-tracking work without reaching into internal/.
func newStore(t *testing.T) *bleat.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), bleat.DirName)
	s, err := bleat.Init(dir, "bt")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	return s
}

func TestLifecycle(t *testing.T) {
	s := newStore(t)
	now := time.Now()

	id, err := s.NewID("bt")
	if err != nil {
		t.Fatalf("NewID: %v", err)
	}
	if !s.Exists(id) {
		t.Fatalf("NewID must reserve %q on disk", id)
	}
	iss := &bleat.Issue{ID: id, Title: "first issue", Priority: 2, Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := s.Load(id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Title != "first issue" {
		t.Fatalf("title = %q, want %q", got.Title, "first issue")
	}

	if err := s.Claim(got, "alice", now); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	got, _ = s.Load(id)
	if got.Status != bleat.StatusInProgress || got.Assignee != "alice" || got.StartedAt.IsZero() {
		t.Fatalf("after claim: status=%q assignee=%q started_zero=%v", got.Status, got.Assignee, got.StartedAt.IsZero())
	}

	if err := s.CloseIssue(got, "done", now); err != nil {
		t.Fatalf("CloseIssue: %v", err)
	}
	got, _ = s.Load(id)
	if got.Status != bleat.StatusClosed || got.CloseReason != "done" || got.ClosedAt.IsZero() {
		t.Fatalf("after close: status=%q reason=%q closed_zero=%v", got.Status, got.CloseReason, got.ClosedAt.IsZero())
	}

	if err := s.Reopen(got, now); err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	got, _ = s.Load(id)
	if got.Status != bleat.StatusOpen || !got.ClosedAt.IsZero() || got.CloseReason != "" {
		t.Fatalf("after reopen: status=%q closed_zero=%v reason=%q", got.Status, got.ClosedAt.IsZero(), got.CloseReason)
	}
}

func TestReadyBlockedDerivation(t *testing.T) {
	s := newStore(t)
	now := time.Now()

	blocker := &bleat.Issue{ID: "bt-blocker", Title: "blocker", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	dependent := &bleat.Issue{
		ID: "bt-dependent", Title: "dependent", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now),
		Dependencies: []bleat.Dependency{{DependsOnID: "bt-blocker", Type: bleat.DepBlocks, CreatedAt: bleat.NewT(now)}},
	}
	for _, i := range []*bleat.Issue{blocker, dependent} {
		if err := s.Save(i); err != nil {
			t.Fatalf("Save %s: %v", i.ID, err)
		}
	}

	ready, err := s.Ready()
	if err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if ids(ready) != "bt-blocker" {
		t.Fatalf("ready = %v, want [bt-blocker]", ids(ready))
	}
	blocked, err := s.Blocked()
	if err != nil {
		t.Fatalf("Blocked: %v", err)
	}
	if ids(blocked) != "bt-dependent" {
		t.Fatalf("blocked = %v, want [bt-dependent]", ids(blocked))
	}

	// Closing the blocker releases the dependent into the ready set.
	if err := s.CloseIssue(blocker, "unblock", now); err != nil {
		t.Fatalf("CloseIssue blocker: %v", err)
	}
	ready, _ = s.Ready()
	if ids(ready) != "bt-dependent" {
		t.Fatalf("after close, ready = %v, want [bt-dependent]", ids(ready))
	}
	blocked, _ = s.Blocked()
	if len(blocked) != 0 {
		t.Fatalf("after close, blocked = %v, want empty", ids(blocked))
	}
}

func TestCommentsAndNotes(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	iss := &bleat.Issue{ID: "bt-iss", Title: "t", Status: bleat.StatusOpen, CreatedAt: bleat.NewT(now)}
	if err := s.Save(iss); err != nil {
		t.Fatalf("Save: %v", err)
	}

	c, err := s.AddComment(iss, "alice", "hello", now)
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if c.ID == "" || c.Author != "alice" || c.Text != "hello" {
		t.Fatalf("comment = %+v", c)
	}
	if _, err := s.AddComment(iss, "bob", "second", now); err != nil {
		t.Fatalf("AddComment 2: %v", err)
	}
	got, _ := s.Load("bt-iss")
	if len(got.Comments) != 2 || got.Comments[0].Text != "hello" || got.Comments[1].Text != "second" {
		t.Fatalf("comments not persisted: %+v", got.Comments)
	}

	if err := s.AddNote(got, "line one", now); err != nil {
		t.Fatalf("AddNote: %v", err)
	}
	got, _ = s.Load("bt-iss")
	if got.Notes != "line one" {
		t.Fatalf("notes = %q, want %q", got.Notes, "line one")
	}
	if err := s.AddNote(got, "line two", now); err != nil {
		t.Fatalf("AddNote 2: %v", err)
	}
	got, _ = s.Load("bt-iss")
	if got.Notes != "line one\nline two" {
		t.Fatalf("notes = %q, want two lines", got.Notes)
	}
	if err := s.AddNote(got, "", now); err == nil {
		t.Fatalf("AddNote with empty text must error")
	}
}

func TestMemoriesRoundTrip(t *testing.T) {
	s := newStore(t)
	now := time.Now()

	m, existed, err := s.Remember("the sky is blue", "", now)
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if existed {
		t.Fatalf("first Remember must report created, got existed=true")
	}
	if m.Key != "the-sky-is-blue" {
		t.Fatalf("derived key = %q, want the-sky-is-blue", m.Key)
	}

	got, ok, err := s.LoadMemory("the-sky-is-blue")
	if err != nil || !ok || got.Value != "the sky is blue" {
		t.Fatalf("LoadMemory: ok=%v err=%v value=%q", ok, err, gotValue(got))
	}

	all, err := s.ListMemories()
	if err != nil || len(all) != 1 {
		t.Fatalf("ListMemories: n=%d err=%v", len(all), err)
	}
	found, err := s.SearchMemories("sky")
	if err != nil || len(found) != 1 {
		t.Fatalf("SearchMemories: n=%d err=%v", len(found), err)
	}

	// A second Remember on the same key updates the value, preserves created_at.
	m2, existed, err := s.Remember("the sky is grey", "the-sky-is-blue", now.Add(time.Hour))
	if err != nil || !existed {
		t.Fatalf("Remember update: existed=%v err=%v", existed, err)
	}
	if m2.Value != "the sky is grey" || !m2.CreatedAt.Time.Equal(m.CreatedAt.Time) {
		t.Fatalf("update lost created_at or value: %+v", m2)
	}

	deleted, err := s.Forget("the-sky-is-blue")
	if err != nil || !deleted {
		t.Fatalf("Forget: deleted=%v err=%v", deleted, err)
	}
	if _, ok, _ := s.LoadMemory("the-sky-is-blue"); ok {
		t.Fatalf("memory still present after Forget")
	}
}

func TestSearchAndStats(t *testing.T) {
	s := newStore(t)
	now := time.Now()

	a := &bleat.Issue{ID: "bt-a", Title: "fix the widget", Status: bleat.StatusOpen, Priority: 1, CreatedAt: bleat.NewT(now)}
	b := &bleat.Issue{ID: "bt-b", Title: "fix the gadget", Status: bleat.StatusClosed, Priority: 2, CreatedAt: bleat.NewT(now)}
	c := &bleat.Issue{ID: "bt-c", Title: "unrelated chore", Status: bleat.StatusOpen, Priority: 2, CreatedAt: bleat.NewT(now)}
	for _, i := range []*bleat.Issue{a, b, c} {
		if err := s.Save(i); err != nil {
			t.Fatalf("Save %s: %v", i.ID, err)
		}
	}

	res, err := s.Search("fix", bleat.Filter{}, 0)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("search 'fix' = %v, want 2 hits", ids(res))
	}
	// Search is title/id only; a term in the description must not match.
	a.Description = "widgets everywhere"
	if err := s.Save(a); err != nil {
		t.Fatalf("Save updated description: %v", err)
	}
	res, _ = s.Search("widgets", bleat.Filter{}, 0)
	if len(res) != 0 {
		t.Fatalf("search must ignore description, got %v", ids(res))
	}

	st, err := s.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if st.Total != 3 || st.Open != 2 || st.Closed != 1 || st.InProgress != 0 || st.Ready != 2 || st.Blocked != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func ids(issues []*bleat.Issue) string {
	out := ""
	for i, iss := range issues {
		if i > 0 {
			out += ","
		}
		out += iss.ID
	}
	return out
}

func gotValue(m *bleat.Memory) string {
	if m == nil {
		return "<nil>"
	}
	return m.Value
}
