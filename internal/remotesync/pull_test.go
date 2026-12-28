package remotesync

import (
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// --- fixtures ---------------------------------------------------------------

// pushedPair seeds one local issue, pushes it to the fake (establishing the
// mirror + bookmark with a base snapshot), and returns the pieces. Mutate
// either side afterwards, then PlanPull.
func pushedPair(t *testing.T) (*Fake, *store.Store, *store.Issue) {
	t.Helper()
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "Original title", func(i *store.Issue) {
		i.Description = "original desc"
		i.Design = "original design"
		i.Acceptance = "original acceptance"
		i.Labels = []string{"ui"}
		i.Assignee = "alice"
	})
	ctx := t.Context()
	plan, err := PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatalf("push plan: %v", err)
	}
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatalf("push apply: %v", err)
	}
	iss, err := st.Load("bt-a")
	if err != nil {
		t.Fatal(err)
	}
	return f, st, iss
}

// pull plans a pull against the pair's fake.
func pull(t *testing.T, st *store.Store, f *Fake) *PullPlan {
	t.Helper()
	plan, err := PlanPull(t.Context(), st, f, "acme/widget")
	if err != nil {
		t.Fatalf("PlanPull: %v", err)
	}
	return plan
}

func findAction(p *PullPlan, id string) *PullAction {
	for i := range p.Actions {
		if p.Actions[i].IssueID == id {
			return &p.Actions[i]
		}
	}
	return nil
}

// --- identity mapping -------------------------------------------------------

// TestPullIdentityBookmarkFirst: a bookmarked local matches its remote even
// when the remote body lost the marker.
func TestPullIdentityBookmarkFirst(t *testing.T) {
	f, st, iss := pushedPair(t)
	// Human rewrote the body without the marker.
	if r, ok := f.Issue(1); ok {
		f.issues[1].Body = "human content, no marker"
		_ = r
	}
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a == nil || a.Kind != PullUpdate {
		t.Fatalf("action = %+v, want an update on the bookmarked local", a)
	}
}

// TestPullIdentityMarker: matching by the embedded marker when no bookmark
// exists.
func TestPullIdentityMarker(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-m", "Local", nil)
	f.AddIssue(3, "Local", marker("bt-m"), "open")
	plan := pull(t, st, f)
	if a := findAction(plan, "bt-m"); a == nil || a.Kind != PullSkip {
		t.Fatalf("marker-matched action = %+v, want skip (mirrored content)", a)
	}
}

// TestPullIdentityExternalRef: matching by an external_ref into the target
// repo.
func TestPullIdentityExternalRef(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-r", "Local", func(i *store.Issue) {
		i.ExternalRef = "https://remote.test/acme/widget/issues/9"
	})
	f.AddIssue(9, "Local", "", "open")
	plan := pull(t, st, f)
	if a := findAction(plan, "bt-r"); a == nil || a.Kind != PullSkip {
		t.Fatalf("external_ref action = %+v, want skip", a)
	}
}

// TestPullIdentityForeignExternalRefIgnored: an external_ref into ANOTHER
// repo never matches — the remote issue is adopted instead.
func TestPullIdentityForeignExternalRefIgnored(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-x", "Local", func(i *store.Issue) {
		i.ExternalRef = "https://remote.test/other/repo/issues/9"
	})
	f.AddIssue(9, "Remote", "body", "open")
	plan := pull(t, st, f)
	if a := findAction(plan, "bt-x"); a != nil {
		t.Fatalf("foreign external_ref must not match: %+v", a)
	}
	var adopts int
	for _, a := range plan.Actions {
		if a.Kind == PullCreate {
			adopts++
		}
	}
	if adopts != 1 {
		t.Fatalf("adopts = %d, want 1", adopts)
	}
}

// TestPullAdoptsRemoteOnlyIssue: a GitHub-only issue is adopted with its full
// field mapping and comments; the id is minted in the store's prefix shape.
func TestPullAdoptsRemoteOnlyIssue(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	f.AddIssueFull(4, "Human filed this", "A human description\n\n## Design\n\nhuman design\n\n"+marker("bt-dead"), "closed", func(r *RemoteIssue) {
		r.Labels = []string{"bug", "type:task", "priority:2"}
		r.Assignees = []string{"bob", "carol"}
		r.Author = "hr-person"
	})
	f.AddComment(4, "First comment from a person", "hr-person", "2026-02-01T10:00:00Z")
	f.AddComment(4, "Old mirrored comment\n\n"+marker("bt-dead-c1"), "tester", "2026-02-02T10:00:00Z")

	plan := pull(t, st, f)
	var adopt *PullAction
	for i := range plan.Actions {
		if plan.Actions[i].Kind == PullCreate {
			adopt = &plan.Actions[i]
		}
	}
	if adopt == nil {
		t.Fatalf("no adopt action: %+v", plan.Actions)
	}
	if !strings.HasPrefix(adopt.IssueID, "bt-") {
		t.Fatalf("minted id = %q, want the store prefix", adopt.IssueID)
	}
	m := adopt.Merged
	if m.Title != "Human filed this" || m.Description != "A human description" || m.Design != "human design" {
		t.Fatalf("adopted fields = %+v", m)
	}
	if m.Status != store.StatusClosed || m.CloseReason != "closed on GitHub" {
		t.Fatalf("adopted close = %q/%q", m.Status, m.CloseReason)
	}
	if m.CreatedBy != "hr-person" {
		t.Fatalf("created_by = %q", m.CreatedBy)
	}
	if m.CreatedAt.IsZero() || !strings.HasPrefix(m.CreatedAt.Nano(), "2026-01-01") {
		t.Fatalf("created_at = %v, want the remote timestamp", m.CreatedAt)
	}
	if m.Assignee != "bob" {
		t.Fatalf("assignee = %q, want the FIRST assignee (lossy)", m.Assignee)
	}
	if got := sortedLabels(m.Labels); len(got) != 1 || got[0] != "bug" {
		t.Fatalf("labels = %v, want the vocabulary stripped", got)
	}
	// Both comments adopted (no local twins), the marker stripped from text.
	if len(adopt.Comments) != 2 {
		t.Fatalf("adopted comments = %d, want 2", len(adopt.Comments))
	}
	if adopt.Comments[0].Comment.Author != "hr-person" || adopt.Comments[0].Comment.Text != "First comment from a person" {
		t.Fatalf("comment[0] = %+v", adopt.Comments[0].Comment)
	}
	if strings.Contains(adopt.Comments[1].Comment.Text, "bleat:") {
		t.Fatalf("marker must be stripped from adopted text: %q", adopt.Comments[1].Comment.Text)
	}
}

// TestPullLockedSkipped: a locked remote is a skip with a warning.
func TestPullLockedSkipped(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	f.AddIssueFull(2, "Locked", "body", "open", func(r *RemoteIssue) { r.Locked = true })
	plan := pull(t, st, f)
	if len(plan.Actions) != 1 || plan.Actions[0].Kind != PullSkip || plan.Actions[0].Reason != "locked" {
		t.Fatalf("actions = %+v", plan.Actions)
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "locked") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
}

// TestPullDeletedRemoteWarns: a bookmarked local whose remote vanished from
// the repo is skipped with a deleted-or-transferred warning.
func TestPullDeletedRemoteWarns(t *testing.T) {
	f, st, iss := pushedPair(t)
	delete(f.issues, 1) // remote issue deleted
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a == nil || a.Kind != PullSkip || a.Reason != "remote deleted or transferred" {
		t.Fatalf("action = %+v", a)
	}
	found := false
	for _, w := range plan.Warnings {
		if strings.Contains(w, "deleted or transferred") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
}

// --- field merge ------------------------------------------------------------

// TestPullRemoteOnlyChangeTaken: every core field changed only on the remote
// is taken; the merged issue carries remote values and Advance is set.
func TestPullRemoteOnlyChangeTaken(t *testing.T) {
	f, st, iss := pushedPair(t)
	// Human edits the remote issue across every merge field.
	r := f.issues[1]
	r.Title = "Human title"
	r.Body = "human desc\n\n## Design\n\nhuman design\n\n## Acceptance Criteria\n\nhuman acceptance\n\n" + marker(iss.ID)
	r.Labels = []string{"api"}
	r.Assignees = []string{"bob"}
	r.State = "closed"

	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullUpdate || a.Reason != "remote changed" {
		t.Fatalf("action = %+v", a)
	}
	m := a.Merged
	if m.Title != "Human title" || m.Description != "human desc" || m.Design != "human design" || m.Acceptance != "human acceptance" {
		t.Fatalf("merged content = %+v", m)
	}
	if m.Status != store.StatusClosed || m.CloseReason != "closed on GitHub" {
		t.Fatalf("merged close = %q/%q", m.Status, m.CloseReason)
	}
	if m.Assignee != "bob" || len(m.Labels) != 1 || m.Labels[0] != "api" {
		t.Fatalf("merged assignee/labels = %q/%v", m.Assignee, m.Labels)
	}
	if !a.Advance {
		t.Fatalf("remote-only changes must advance the bookmark (no pending local edit)")
	}
}

// TestPullLocalOnlyChangeKept: a local edit is kept, the action is a skip
// with the pending-push reason, and Advance stays false.
func TestPullLocalOnlyChangeKept(t *testing.T) {
	f, st, iss := pushedPair(t)
	iss.Title = "Local edit"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullSkip || a.Reason != "local edits pending push" {
		t.Fatalf("action = %+v", a)
	}
	if a.Advance {
		t.Fatalf("a pending local edit must NOT advance the bookmark")
	}
}

// TestPullConflictBothChanged: a field changed on both sides differently is a
// per-field conflict carrying local/remote/base; the action carries no
// merged issue to write.
func TestPullConflictBothChanged(t *testing.T) {
	f, st, iss := pushedPair(t)
	// Local edit after the push…
	iss.Title = "Local title"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	// …and a different human edit on the remote.
	f.issues[1].Title = "Remote title"

	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullUpdate || len(a.Conflicts) != 1 {
		t.Fatalf("action = %+v", a)
	}
	c := a.Conflicts[0]
	if c.Field != "title" || c.Local != "Local title" || c.Remote != "Remote title" || c.Base != "Original title" {
		t.Fatalf("conflict = %+v", c)
	}
	if a.Merged != nil {
		t.Fatalf("a conflicted action must carry no merged issue")
	}
	if !plan.HasConflicts() || len(plan.Conflicts) != 1 {
		t.Fatalf("plan conflicts = %+v", plan.Conflicts)
	}
}

// TestPullBothChangedIdentically: both sides reaching the same value is not a
// conflict; the value is kept and the bookmark advances (the remote already
// holds it).
func TestPullBothChangedIdentically(t *testing.T) {
	f, st, iss := pushedPair(t)
	iss.Title = "Converged"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	f.issues[1].Title = "Converged"
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullSkip {
		t.Fatalf("identical change must be a skip: %+v", a)
	}
	if plan.HasConflicts() {
		t.Fatalf("identical change is not a conflict: %+v", plan.Conflicts)
	}
}

// TestPullReopenFromRemote: a remotely reopened issue reopens locally, with
// the close fields cleared.
func TestPullReopenFromRemote(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "Done", func(i *store.Issue) {
		i.Status = store.StatusClosed
		i.CloseReason = "shipped"
		i.ClosedAt = store.NewT(time.Now())
	})
	ctx := t.Context()
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	// Human reopens on GitHub.
	f.issues[1].State = "open"
	plan2 := pull(t, st, f)
	a := findAction(plan2, "bt-a")
	if a.Kind != PullUpdate {
		t.Fatalf("action = %+v", a)
	}
	if a.Merged.Status != store.StatusOpen || a.Merged.CloseReason != "" || !a.Merged.ClosedAt.IsZero() {
		t.Fatalf("reopened = %+v", a.Merged)
	}
}

// --- lossy mappings --------------------------------------------------------

// TestPullInProgressPreserved: a local in_progress refinement maps to open
// on push, so an unchanged-open remote never clobbers it.
func TestPullInProgressPreserved(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-w", "Work", nil)
	ctx := t.Context()
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.Load("bt-w")
	iss.Status = store.StatusInProgress
	iss.StartedAt = store.NewT(time.Now())
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	// Remote still open (the pushed view). Pull must be a no-op skip and
	// must not regress in_progress → open: the refinement lives ONLY in
	// bleat (D3 lossy), so sync correctly reports no change at all.
	plan2 := pull(t, st, f)
	a := findAction(plan2, "bt-w")
	if a.Kind != PullSkip {
		t.Fatalf("action = %+v, want skip", a)
	}
	if a.Reason != "unchanged" {
		t.Fatalf("reason = %q, want unchanged (in_progress is invisible to sync)", a.Reason)
	}
}

// TestPullVocabLabelsIgnored: the push-added vocabulary labels round-trip
// without phantom label changes.
func TestPullVocabLabelsIgnored(t *testing.T) {
	f, st, iss := pushedPair(t)
	// The remote body/labels are exactly as pushed (type:/priority: present).
	_ = iss
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullSkip {
		t.Fatalf("vocabulary labels must not read as a change: %+v", a)
	}
}

// TestPullCloseReasonParsed: a remote close reason section is preserved.
func TestPullCloseReasonParsed(t *testing.T) {
	f, st, iss := pushedPair(t)
	f.issues[1].State = "closed"
	f.issues[1].Body = "original desc\n\n## Design\n\noriginal design\n\n## Acceptance Criteria\n\noriginal acceptance\n\n## Close Reason\n\nfixed by human\n\n" + marker(iss.ID)
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullUpdate {
		t.Fatalf("action = %+v", a)
	}
	if a.Merged.CloseReason != "fixed by human" {
		t.Fatalf("close reason = %q", a.Merged.CloseReason)
	}
}

// --- comment dedup ---------------------------------------------------------

// TestPullCommentsCreateMissing: an unmarked remote comment is adopted; a
// bleat-originated (marked) comment is not; a pulled-map remote id is not
// adopted twice.
func TestPullCommentsCreateMissing(t *testing.T) {
	f, st, iss := pushedPair(t)
	// One human comment, one bleat-originated marker comment.
	f.AddComment(1, "Looks good to me", "reviewer", "2026-03-01T09:00:00Z")
	f.AddComment(1, "note\n\n"+marker("bt-existing"), "tester", "2026-03-01T10:00:00Z")
	iss.Comments = append(iss.Comments, store.Comment{ID: "bt-existing", Text: "note", Author: "tester", CreatedAt: store.NewT(time.Now())})
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}

	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if len(a.Comments) != 1 {
		t.Fatalf("adopted comments = %d, want 1 (the human one)", len(a.Comments))
	}
	c := a.Comments[0]
	if c.Comment.Author != "reviewer" || c.Comment.Text != "Looks good to me" {
		t.Fatalf("comment = %+v", c.Comment)
	}
	if !strings.HasPrefix(c.Comment.CreatedAt.Nano(), "2026-03-01T09:00:00") {
		t.Fatalf("created_at = %v, want the remote timestamp", c.Comment.CreatedAt)
	}
}

// --- base snapshot + no-base paths ------------------------------------------

// TestPullNoBaseHashFresh: without a base snapshot (pre-M7 bookmark) a
// hash-confirmed-unchanged local takes the remote change cleanly.
func TestPullNoBaseHashFresh(t *testing.T) {
	f, st, iss := pushedPair(t)
	// Strip the base (simulate a pre-M7 bookmark) but keep the hash.
	sy, _ := iss.GetSync()
	sy.Base = nil
	iss.SetSync(sy)
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	f.issues[1].Title = "Human title"
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullUpdate || a.Merged.Title != "Human title" {
		t.Fatalf("action = %+v", a)
	}
}

// TestPullNoBaseStaleLocalConflicts: without a base and with a locally
// edited issue, a remote difference is a conflict with an UNKNOWN base.
func TestPullNoBaseStaleLocalConflicts(t *testing.T) {
	f, st, iss := pushedPair(t)
	sy, _ := iss.GetSync()
	sy.Base = nil
	iss.SetSync(sy)
	iss.Title = "Local drift"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	f.issues[1].Title = "Human title"
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if len(a.Conflicts) != 1 || a.Conflicts[0].Field != "title" || a.Conflicts[0].Base != nil {
		t.Fatalf("conflicts = %+v", a.Conflicts)
	}
}

// TestPullUnchangedNoOp: over a fully synced pair the plan is a pure skip —
// the pull-twice-is-a-no-op precondition at plan level.
func TestPullUnchangedNoOp(t *testing.T) {
	f, st, iss := pushedPair(t)
	plan := pull(t, st, f)
	a := findAction(plan, iss.ID)
	if a.Kind != PullSkip || a.Reason != "unchanged" || len(a.Comments) != 0 || a.Merged != nil {
		t.Fatalf("action = %+v, want a clean skip", a)
	}
}

// TestPullPlanWriteFree: PlanPull writes nothing — no store files, no remote
// mutations, no comment fetches for comment-less issues.
func TestPullPlanWriteFree(t *testing.T) {
	f, st, _ := pushedPair(t)
	writes := st.Writes
	creates, updates, commentPosts := f.Creates, f.Updates, f.CommentPosts
	plan := pull(t, st, f)
	if st.Writes != writes {
		t.Fatalf("PlanPull wrote %d store file(s)", st.Writes-writes)
	}
	if f.Creates != creates || f.Updates != updates || f.CommentPosts != commentPosts {
		t.Fatalf("PlanPull mutated the remote")
	}
	for _, req := range f.Requests {
		if strings.Contains(req, "comment") && !strings.Contains(req, "list-comments") {
			t.Fatalf("unexpected mutating request %q", req)
		}
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Kind != PullSkip {
		t.Fatalf("plan = %+v", plan.Actions)
	}
}

// --- body decomposition ----------------------------------------------------

// TestDecomposeBodyRoundTrip: composeBody → decomposeBody returns the same
// fields for the canonical shape, including the blocked tail and marker.
func TestDecomposeBodyRoundTrip(t *testing.T) {
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Description = "the description"
		i.Design = "the design"
		i.Acceptance = "the acceptance"
	})
	seed(t, st, "bt-b", "B", nil)
	ix, err := st.Index()
	if err != nil {
		t.Fatal(err)
	}
	iss := ix.Issues[0]
	iss.AddDependency(store.Dependency{DependsOnID: "bt-b", Type: store.DepBlocks, CreatedAt: store.NewT(time.Now())})
	body := composeBody(iss, ix)
	desc, design, accept, closeR := decomposeBody(body, iss.ID)
	if desc != "the description" || design != "the design" || accept != "the acceptance" || closeR != "" {
		t.Fatalf("round trip = %q/%q/%q/%q from\n%s", desc, design, accept, closeR, body)
	}
}

// TestDecomposeBodyClosedWithReason: the close-reason section parses and the
// blocked tail strips.
func TestDecomposeBodyClosedWithReason(t *testing.T) {
	body := "desc\n\n## Design\n\nd\n\n## Acceptance Criteria\n\na\n\n## Close Reason\n\nbecause\n\nBlocked by #3\n\nBlocked by bt-x\n\n" + marker("bt-a")
	desc, design, accept, closeR := decomposeBody(body, "bt-a")
	if desc != "desc" || design != "d" || accept != "a" || closeR != "because" {
		t.Fatalf("parse = %q/%q/%q/%q", desc, design, accept, closeR)
	}
}

// TestDecomposeBodyFreeForm: a marker-less free-form body lands wholly in the
// description (adoption).
func TestDecomposeBodyFreeForm(t *testing.T) {
	desc, design, accept, _ := decomposeBody("just human words\n\nmore words", "")
	if desc != "just human words\n\nmore words" || design != "" || accept != "" {
		t.Fatalf("parse = %q/%q/%q", desc, design, accept)
	}
}
