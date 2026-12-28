package remotesync

import (
	"errors"
	"strings"
	"testing"

	"github.com/goatherdai/bleat/internal/store"
)

// applyPull runs ApplyPull and fails the test on a non-conflict error.
func applyPull(t *testing.T, st *store.Store, plan *PullPlan) *PullReport {
	t.Helper()
	rep, err := ApplyPull(t.Context(), st, plan)
	if err != nil {
		t.Fatalf("ApplyPull: %v", err)
	}
	return rep
}

// TestApplyPullConflictWritesNothing: a plan carrying conflicts writes
// NOTHING — no store file, not even the conflict-free issues — and returns
// *ConflictError.
func TestApplyPullConflictWritesNothing(t *testing.T) {
	f, st, _ := pushedPair(t)
	// A clean remote change on one issue and a conflicting pair on another.
	seed(t, st, "bt-b", "Second", nil)
	ctx := t.Context()
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	issB, _ := st.Load("bt-b")
	issB.Title = "Local B"
	_ = st.Save(issB)
	f.issues[1].Title = "Remote B" // conflict for bt-b
	f.issues[2].Title = "Human A"  // clean remote change for bt-a

	pullPlan := pull(t, st, f)
	if !pullPlan.HasConflicts() {
		t.Fatalf("plan must carry the conflict")
	}
	writes := st.Writes
	rep, err := ApplyPull(ctx, st, pullPlan)
	if rep != nil {
		t.Fatalf("conflicted apply must return a nil report")
	}
	var ce *ConflictError
	if !errors.As(err, &ce) || len(ce.Conflicts) != 1 || ce.Conflicts[0].Field != "title" {
		t.Fatalf("err = %v, want ConflictError", err)
	}
	if st.Writes != writes {
		t.Fatalf("conflicted apply wrote %d file(s)", st.Writes-writes)
	}
	// Nothing landed: the clean remote change too was withheld.
	got, _ := st.Load("bt-a")
	if got.Title != "Original title" {
		t.Fatalf("bt-a title = %q, want untouched", got.Title)
	}
}

// TestApplyPullMergeAdvancesBookmark: a remote-only change lands, and the
// bookmark advances to the merged state (hash = the merged payload's hash,
// base = the merged snapshot, number/pushed_at preserved).
func TestApplyPullMergeAdvancesBookmark(t *testing.T) {
	f, st, iss := pushedPair(t)
	before, _ := st.Load(iss.ID)
	oldSync, _ := before.GetSync()

	f.issues[1].Title = "Human title"
	plan := pull(t, st, f)
	rep := applyPull(t, st, plan)
	if rep.Updated != 1 || rep.CommentsCreated != 0 {
		t.Fatalf("report = %+v", rep)
	}
	got, _ := st.Load(iss.ID)
	if got.Title != "Human title" {
		t.Fatalf("title = %q", got.Title)
	}
	sy, ok := got.GetSync()
	if !ok {
		t.Fatalf("bookmark lost")
	}
	if sy.Number != oldSync.Number || sy.PushedAt != oldSync.PushedAt {
		t.Fatalf("number/pushed_at must stay the last PUSH facts: %+v vs %+v", sy, oldSync)
	}
	if sy.Hash == "" || sy.Base == nil {
		t.Fatalf("bookmark must advance: %+v", sy)
	}
	ix, err := st.Index()
	if err != nil {
		t.Fatal(err)
	}
	if want := payloadHash(composePayload(got, ix)); sy.Hash != want {
		t.Fatalf("hash = %s, want the merged payload's %s", sy.Hash, want)
	}
	if sy.Base["title"] != "Human title" {
		t.Fatalf("base title = %v", sy.Base["title"])
	}
}

// TestApplyPullPendingLocalKeepsBookmark: when a local edit is pending, the
// merge keeps the last-push hash/base so the next push still mirrors it.
func TestApplyPullPendingLocalKeepsBookmark(t *testing.T) {
	f, st, iss := pushedPair(t)
	// Human changes the title remotely AND a second field locally.
	f.issues[1].Title = "Human title"
	iss.Description = "local desc edit"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	before, _ := st.Load(iss.ID)
	oldSync, _ := before.GetSync()

	plan := pull(t, st, f)
	rep := applyPull(t, st, plan)
	if rep.Updated != 1 {
		t.Fatalf("report = %+v", rep)
	}
	got, _ := st.Load(iss.ID)
	if got.Title != "Human title" || got.Description != "local desc edit" {
		t.Fatalf("merged = %q/%q", got.Title, got.Description)
	}
	sy, _ := got.GetSync()
	if sy.Hash != oldSync.Hash || sy.Base["title"] != oldSync.Base["title"] {
		t.Fatalf("a pending local edit must keep the last-push facts: %+v vs %+v", sy, oldSync)
	}
}

// TestApplyPullAdoptsIssueAndComments: adoption creates the issue with the
// identity + base bookmark (hash empty), its comments, and the pulled map.
func TestApplyPullAdoptsIssueAndComments(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	f.AddIssue(7, "From a human", "body words", "open")
	rc := f.AddComment(7, "human says", "someone", "2026-05-01T00:00:00Z")

	plan := pull(t, st, f)
	rep := applyPull(t, st, plan)
	if rep.Created != 1 || rep.CommentsCreated != 1 {
		t.Fatalf("report = %+v", rep)
	}
	id := rep.Results[0].ID
	got, err := st.Load(id)
	if err != nil {
		t.Fatalf("adopted issue missing: %v", err)
	}
	if got.Title != "From a human" || got.ExternalRef != f.fakeURL(7) {
		t.Fatalf("adopted = %+v", got)
	}
	sy, ok := got.GetSync()
	if !ok || sy.Provider != "github" || sy.Repo != "acme/widget" || sy.Number != 7 {
		t.Fatalf("bookmark = %+v ok=%v", sy, ok)
	}
	if sy.Hash != "" {
		t.Fatalf("adoption hash must stay empty (never pushed): %q", sy.Hash)
	}
	if sy.Base == nil || sy.Base["title"] != "From a human" {
		t.Fatalf("base = %+v", sy.Base)
	}
	if len(got.Comments) != 1 || got.Comments[0].Text != "human says" {
		t.Fatalf("comments = %+v", got.Comments)
	}
	if sy.Pulled == nil || sy.Pulled[rc.ID] != got.Comments[0].ID {
		t.Fatalf("pulled map = %+v", sy.Pulled)
	}
}

// TestApplyPullAdoptionIdCollisionFails: an id minted at plan time that
// appeared on disk before apply fails loudly instead of overwriting.
func TestApplyPullAdoptionIdCollisionFails(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	f.AddIssue(7, "From a human", "body", "open")
	plan := pull(t, st, f)
	// Sneak the minted id onto disk between plan and apply.
	seed(t, st, plan.Actions[0].IssueID, "Squatter", nil)
	if _, err := ApplyPull(t.Context(), st, plan); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v, want a loud id-collision failure", err)
	}
	got, _ := st.Load(plan.Actions[0].IssueID)
	if got.Title != "Squatter" {
		t.Fatalf("the existing issue must be untouched, got %q", got.Title)
	}
}

// TestPullTwiceIsNoOp: the full cycle plan→apply→plan→apply over a synced
// pair is a pure no-op the second time (D6 idempotence).
func TestPullTwiceIsNoOp(t *testing.T) {
	f, st, iss := pushedPair(t)
	f.AddComment(1, "human note", "reviewer", "2026-06-01T00:00:00Z")

	plan := pull(t, st, f)
	rep := applyPull(t, st, plan)
	if rep.Updated != 1 || rep.CommentsCreated != 1 {
		t.Fatalf("first pull = %+v", rep)
	}
	got, _ := st.Load(iss.ID)
	if len(got.Comments) != 1 {
		t.Fatalf("comments = %+v", got.Comments)
	}

	writes := st.Writes
	plan2 := pull(t, st, f)
	rep2 := applyPull(t, st, plan2)
	if rep2.Created+rep2.Updated != 0 || rep2.CommentsCreated != 0 {
		t.Fatalf("second pull = %+v, want a no-op", rep2)
	}
	if st.Writes != writes {
		t.Fatalf("second pull wrote %d file(s)", st.Writes-writes)
	}
	// The comment was adopted exactly once.
	got2, _ := st.Load(iss.ID)
	if len(got2.Comments) != 1 {
		t.Fatalf("comments after second pull = %+v", got2.Comments)
	}
}

// TestApplyPullCommentFetchDeferred: when the plan deferred comments (fetch
// failed), the field merge still applies; the next successful pull adopts
// the comments exactly once.
func TestApplyPullCommentFetchDeferred(t *testing.T) {
	f, st, iss := pushedPair(t)
	f.AddComment(1, "human note", "reviewer", "2026-06-01T00:00:00Z")
	f.FailCommentList = 1

	plan := pull(t, st, f)
	rep := applyPull(t, st, plan)
	if rep.Updated != 0 {
		t.Fatalf("fields unchanged, so no update: %+v", rep)
	}
	if len(plan.Warnings) == 0 || !strings.Contains(plan.Warnings[0], "deferred") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}

	// Next pull: the comment adopts (the issue is written, so it counts as
	// an update; no FIELD changed).
	plan2 := pull(t, st, f)
	rep2 := applyPull(t, st, plan2)
	if rep2.CommentsCreated != 1 || rep2.Updated != 1 {
		t.Fatalf("second pull = %+v", rep2)
	}
	got, _ := st.Load(iss.ID)
	if len(got.Comments) != 1 {
		t.Fatalf("comments = %+v", got.Comments)
	}
	sy, _ := got.GetSync()
	if len(sy.Pulled) != 1 {
		t.Fatalf("pulled map = %+v", sy.Pulled)
	}
	_ = iss
}
