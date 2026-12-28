package remotesync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// --- helpers ---------------------------------------------------------------

// testStore builds a file-only store in a temp dir.
func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Init(filepath.Join(t.TempDir(), ".issues"), "bt")
	if err != nil {
		t.Fatalf("init store: %v", err)
	}
	return st
}

// seed saves one minimal open issue.
func seed(t *testing.T, st *store.Store, id, title string, mutate func(*store.Issue)) *store.Issue {
	t.Helper()
	now := time.Now()
	i := &store.Issue{
		ID: id, Title: title, Status: store.StatusOpen, Priority: 2, IssueType: "task",
		CreatedAt: store.NewT(now), UpdatedAt: store.NewT(now), CreatedBy: "tester",
	}
	if mutate != nil {
		mutate(i)
	}
	if err := st.Save(i); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
	return i
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// --- GitHub adapter: client-level behavior (relocated from internal/cli) ----

// TestRateLimitRetry: a 429 with Retry-After guidance triggers exactly one
// bounded wait + retry; the retried call succeeds.
func TestRateLimitRetry(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			hits++
			if hits == 1 {
				w.Header().Set("Retry-After", "5")
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"message": "rate limited"})
				return
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{"number": 1, "id": 11, "html_url": "https://github.com/acme/widget/issues/1"})
	}))
	defer srv.Close()

	g := NewGitHubRemote("tok", srv.URL)
	var slept time.Duration
	g.c.sleep = func(d time.Duration) { slept = d }
	iss, err := g.Create(t.Context(), "acme/widget", Payload{Title: "x"})
	if err != nil {
		t.Fatalf("Create after retry: %v", err)
	}
	if iss.Number != 1 || hits != 2 {
		t.Fatalf("retry did not recover: number=%d hits=%d", iss.Number, hits)
	}
	if slept != 5*time.Second {
		t.Fatalf("slept = %v, want 5s (bounded wait)", slept)
	}
}

// TestParseRef pins issue-number extraction from canonical GitHub URLs and
// the rejection of foreign hosts and non-issue paths.
func TestParseRef(t *testing.T) {
	g := NewGitHubRemote("", "")
	owner, num, ok := g.ParseRef("https://github.com/acme/widget/issues/123")
	if !ok || owner != "acme/widget" || num != 123 {
		t.Fatalf("ParseRef html = %q,%d,%v", owner, num, ok)
	}
	owner, num, ok = g.ParseRef("https://api.github.com/repos/acme/widget/issues/9")
	if !ok || owner != "acme/widget" || num != 9 {
		t.Fatalf("ParseRef api = %q,%d,%v", owner, num, ok)
	}
	if _, _, ok := g.ParseRef("https://github.com/acme/widget/pull/5"); ok {
		t.Fatalf("ParseRef should reject a non-issue URL")
	}
	if _, _, ok := g.ParseRef("https://gitlab.com/acme/widget/issues/5"); ok {
		t.Fatalf("ParseRef should reject a foreign host")
	}
}

// TestErrorKindClassification: the adapter classifies GitHub's 422 variants
// onto the port's neutral kinds — assignee rejection and already-linked are
// the two the apply policy reacts to; anything else stays unclassified.
func TestErrorKindClassification(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
		want ErrorKind
	}{
		{"assignee", map[string]any{"message": "Validation Failed", "errors": []map[string]string{{"resource": "Issue", "field": "assignee", "code": "invalid"}}}, KindInvalidAssignee},
		{"already-linked", map[string]any{"message": "Validation Failed: already a sub-issue"}, KindAlreadyLinked},
		{"already-exists", map[string]any{"message": "Validation Failed: already_exists"}, KindAlreadyLinked},
		{"max-sub-issues", map[string]any{"message": "Validation Failed: already at the maximum number of sub-issues"}, ""},
		{"unrelated", map[string]any{"message": "Validation Failed"}, ""},
		{"plain-404", map[string]any{"message": "Not Found"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var status int = http.StatusUnprocessableEntity
			if tc.name == "plain-404" {
				status = http.StatusNotFound
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, status, tc.body)
			}))
			defer srv.Close()
			g := NewGitHubRemote("tok", srv.URL)
			_, err := g.Create(t.Context(), "acme/widget", Payload{Title: "x"})
			if err == nil {
				t.Fatalf("expected an error")
			}
			if got := errorKind(err); got != tc.want {
				t.Fatalf("errorKind = %q, want %q (err=%v)", got, tc.want, err)
			}
		})
	}
}

// --- neutral helpers -------------------------------------------------------

func TestMarkersIn(t *testing.T) {
	got := markersIn("text\n\n<!-- bleat:bt-a --> mid <!--bleat:bt-b-->\nend")
	if len(got) != 2 || got[0] != "bt-a" || got[1] != "bt-b" {
		t.Fatalf("markersIn = %v", got)
	}
	if m := marker("bt-x"); m != "<!-- bleat:bt-x -->" {
		t.Fatalf("marker = %q", m)
	}
}

func TestPayloadHashDeterministic(t *testing.T) {
	a := Payload{Title: "T", Body: "B", Labels: []string{"l1", "l2"}, State: "open", Assignee: "u"}
	b := Payload{Title: "T", Body: "B", Labels: []string{"l1", "l2"}, State: "open", Assignee: "u"}
	if payloadHash(a) != payloadHash(b) {
		t.Fatalf("identical payloads hashed differently")
	}
	b.Title = "T2"
	if payloadHash(a) == payloadHash(b) {
		t.Fatalf("title change did not change the hash")
	}
	// Field-boundary collision: distinct fields must not hash alike.
	x := Payload{Title: "ab", Body: "c"}
	y := Payload{Title: "a", Body: "bc"}
	if payloadHash(x) == payloadHash(y) {
		t.Fatalf("field boundary collision")
	}
}

func TestComposeBodyOrderAndMarkerLast(t *testing.T) {
	i := &store.Issue{
		ID:          "bt-a",
		Title:       "T",
		Description: "desc",
		Design:      "design text",
		Acceptance:  "accept text",
	}
	body := composeBody(i, store.NewIndex(nil))
	for _, want := range []string{"desc", "## Design\n\ndesign text", "## Acceptance Criteria\n\naccept text", marker("bt-a")} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if !strings.HasSuffix(body, marker("bt-a")) {
		t.Fatalf("marker must be LAST:\n%s", body)
	}
	if strings.Index(body, "desc") > strings.Index(body, "## Design") {
		t.Fatalf("description must precede Design:\n%s", body)
	}
}

func TestComposeLabels(t *testing.T) {
	i := &store.Issue{Labels: []string{"ui", "ui", " "}, IssueType: "bug", Priority: 3}
	got := composeLabels(i)
	want := []string{"ui", "type:bug", "priority:3"}
	if len(got) != len(want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
	for i, l := range want {
		if got[i] != l {
			t.Fatalf("labels = %v, want %v", got, want)
		}
	}
}

// --- plan: identity matching -----------------------------------------------

// TestMatchMarkerFirst: the embedded body marker is the primary identity.
func TestMatchMarkerFirst(t *testing.T) {
	f := NewFake("acme/widget")
	seeded := f.AddIssue(7, "Remote title", "body "+marker("bt-a"), "open")
	st := testStore(t)
	seed(t, st, "bt-a", "Local", nil)
	ix, _ := st.Index()
	idx, err := fetchRemoteIndex(t.Context(), f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	r := idx.match(ix.Issues[0])
	if r == nil || r.Number != 7 || r.Number != seeded.Number {
		t.Fatalf("marker match failed: %+v", r)
	}
}

// TestMatchExternalRefSameRepo: an external_ref into the target repo matches.
func TestMatchExternalRefSameRepo(t *testing.T) {
	f := NewFake("acme/widget")
	f.AddIssue(7, "Remote", "plain body", "open")
	st := testStore(t)
	seed(t, st, "bt-a", "Local", func(i *store.Issue) {
		i.ExternalRef = "https://remote.test/acme/widget/issues/7"
	})
	ix, _ := st.Index()
	idx, _ := mustFetch(t, f)
	if r := idx.match(ix.Issues[0]); r == nil || r.Number != 7 {
		t.Fatalf("external_ref match failed: %+v", r)
	}
}

// TestMatchForeignExternalRefIgnored: an external_ref pointing at a DIFFERENT
// repo (or provider) must never match — the issue is created fresh instead.
func TestMatchForeignExternalRefIgnored(t *testing.T) {
	f := NewFake("acme/widget")
	f.AddIssue(7, "Someone else's", "body", "open")
	st := testStore(t)
	seed(t, st, "bt-a", "Local", func(i *store.Issue) {
		i.ExternalRef = "https://remote.test/other/repo/issues/7"
	})
	ix, _ := st.Index()
	idx, _ := mustFetch(t, f)
	if r := idx.match(ix.Issues[0]); r != nil {
		t.Fatalf("foreign external_ref matched #%d; want nil", r.Number)
	}
}

func mustFetch(t *testing.T, f *Fake) (*remoteIndex, error) {
	t.Helper()
	return fetchRemoteIndex(t.Context(), f, "acme/widget")
}

// --- plan: decisions -------------------------------------------------------

// TestPlanPushCreateSkipUpdate: the three core decisions — create when
// unmatched, skip when the hash matches, update on change.
func TestPlanPushCreateSkipUpdate(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", nil)
	seed(t, st, "bt-b", "B", func(i *store.Issue) { i.Assignee = "someone" })

	ctx := t.Context()
	// First run: both create.
	plan, err := PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 2 || plan.Actions[0].Kind != ActionCreate || plan.Actions[1].Kind != ActionCreate {
		t.Fatalf("first plan = %+v", plan.Actions)
	}
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}

	// Second run, untouched: both skip.
	plan, err = PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan.Actions {
		if a.Kind != ActionSkip {
			t.Fatalf("second plan should be all skip: %+v", a)
		}
	}
	// Third run after a local edit: exactly that issue updates.
	iss, _ := st.Load("bt-a")
	iss.Title = "A2"
	_ = st.Save(iss)
	plan, err = PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]ActionKind{}
	for _, a := range plan.Actions {
		kinds[a.IssueID] = a.Kind
	}
	if kinds["bt-a"] != ActionUpdate || kinds["bt-b"] != ActionSkip {
		t.Fatalf("third plan kinds = %v", kinds)
	}
}

// TestPlanPushEmptyTitleSkips: an empty title is a warning + skip, never a
// create (the remote requires a title).
func TestPlanPushEmptyTitleSkips(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "", nil)
	plan, err := PlanPush(t.Context(), st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Actions[0].Kind != ActionSkip || plan.Actions[0].Reason != "empty title" {
		t.Fatalf("action = %+v", plan.Actions[0])
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "empty title") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
}

// TestPlanPushMissingCommentPromotesUpdate: a matched issue whose hash is
// unchanged but whose comment markers are missing remotely is promoted to an
// update carrying exactly the missing comments.
func TestPlanPushMissingCommentPromotesUpdate(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "one", Author: "t", CreatedAt: store.NewT(time.Now())}}
	})
	ctx := t.Context()
	plan, err := PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	// Add a local comment; the hash is unchanged but the comment is new.
	iss, _ := st.Load("bt-a")
	iss.Comments = append(iss.Comments, store.Comment{ID: "bt-c2", Text: "two", Author: "t", CreatedAt: store.NewT(time.Now())})
	_ = st.Save(iss)
	plan, err = PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	a := plan.Actions[0]
	if a.Kind != ActionUpdate || a.Reason != "new comments" {
		t.Fatalf("action = %+v", a)
	}
	if len(a.Comments) != 1 || a.Comments[0].ID != "bt-c2" {
		t.Fatalf("comments = %+v", a.Comments)
	}
}

// TestPlanPushDegradedOnCommentFetchFailure: a failed comment fetch plans an
// update with the degraded reason and a warning; the run still proceeds.
func TestPlanPushDegradedOnCommentFetchFailure(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "one", Author: "t", CreatedAt: store.NewT(time.Now())}}
	})
	ctx := t.Context()
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	f.FailCommentList = 1
	plan, err := PlanPush(ctx, st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	a := plan.Actions[0]
	if a.Kind != ActionUpdate || a.Reason != "comment fetch failed" || !a.Degraded {
		t.Fatalf("action = %+v", a)
	}
	if len(plan.Warnings) == 0 {
		t.Fatalf("expected a fetch-failure warning")
	}
}

// --- apply -----------------------------------------------------------------

// TestApplyPushBookmarks: a successful create records external_ref and the
// metadata.sync bookmark (provider/repo/number/hash/base).
func TestApplyPushBookmarks(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) { i.Description = "hello" })
	plan, err := PlanPush(t.Context(), st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ApplyPush(t.Context(), st, f, plan)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Created != 1 {
		t.Fatalf("report = %+v", rep)
	}
	iss, err := st.Load("bt-a")
	if err != nil {
		t.Fatal(err)
	}
	if iss.ExternalRef == "" {
		t.Fatalf("external_ref not saved")
	}
	sy, ok := iss.GetSync()
	if !ok || sy.Provider != "github" || sy.Repo != "acme/widget" || sy.Number != 0+1 || sy.Hash == "" {
		t.Fatalf("sync = %+v ok=%v", sy, ok)
	}
	if sy.Base == nil || sy.Base["title"] != "A" {
		t.Fatalf("base snapshot = %+v", sy.Base)
	}
}

// TestApplyPushClosedCreateFollowUp: a closed local issue is created and then
// PATCHed to closed; if the follow-up fails the hash stays EMPTY so the next
// run retries (resume safety).
func TestApplyPushClosedCreateFollowUp(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Status = store.StatusClosed
		i.CloseReason = "done"
	})
	ctx := t.Context()
	// Fail the follow-up state PATCH (the create still succeeds). The
	// failure is a WARNING + empty hash — the issue exists remotely; the
	// next run retries the state (resume safety, not a run failure).
	f.FailUpdate = 1
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	rep, err := ApplyPush(ctx, st, f, plan)
	if err != nil {
		t.Fatalf("close-PATCH failure is a warning, not an error: %v", err)
	}
	if len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "could not set closed state") {
		t.Fatalf("warnings = %v", rep.Warnings)
	}
	if iss, _ := f.Issue(1); iss.State != "open" {
		t.Fatalf("fake create is open; state = %q", iss.State)
	}
	// Bookmark: external_ref + number saved, hash EMPTY for retry.
	saved, _ := st.Load("bt-a")
	sy, ok := saved.GetSync()
	if !ok || sy.Hash != "" || sy.Number != 1 {
		t.Fatalf("bookmark after failed close = %+v ok=%v", sy, ok)
	}
	// Retry succeeds and sets closed + full bookmark.
	plan, _ = PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	if iss, _ := f.Issue(1); iss.State != "closed" {
		t.Fatalf("state after retry = %q, want closed", iss.State)
	}
	saved, _ = st.Load("bt-a")
	sy, _ = saved.GetSync()
	if sy.Hash == "" {
		t.Fatalf("hash must be recorded after a full success")
	}
}

// TestApplyPushCommentFailureRetries: a failed comment POST leaves the hash
// empty so the next push re-evaluates; the retry posts exactly the missing
// comment (create-missing dedup holds).
func TestApplyPushCommentFailureRetries(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{
			{ID: "bt-c1", Text: "one", Author: "t", CreatedAt: store.NewT(time.Now())},
			{ID: "bt-c2", Text: "two", Author: "t", CreatedAt: store.NewT(time.Now())},
		}
	})
	ctx := t.Context()
	f.FailCommentPost = 1
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatalf("comment failure is a warning, not an error: %v", err)
	}
	if got := len(f.Comments(1)); got != 1 {
		t.Fatalf("comments on remote = %d, want 1", got)
	}
	saved, _ := st.Load("bt-a")
	sy, _ := saved.GetSync()
	if sy.Hash != "" {
		t.Fatalf("hash must be empty until every comment lands")
	}
	// Retry: only the missing comment is posted.
	plan, _ = PlanPush(ctx, st, f, "acme/widget")
	rep, err := ApplyPush(ctx, st, f, plan)
	if err != nil {
		t.Fatal(err)
	}
	if rep.CommentsCreated != 1 {
		t.Fatalf("retry created %d comments, want 1", rep.CommentsCreated)
	}
	if got := len(f.Comments(1)); got != 2 {
		t.Fatalf("comments on remote = %d, want 2", got)
	}
}

// TestApplyPushSubIssuesAndAlreadyLinked: parent edges link as sub-issues
// after the first pass; an AlreadyLinked reply is a silent no-op, any other
// failure warns.
func TestApplyPushSubIssuesAndAlreadyLinked(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-parent", "Parent", nil)
	seed(t, st, "bt-child", "Child", func(i *store.Issue) {
		i.AddDependency(store.Dependency{DependsOnID: "bt-parent", Type: store.DepParent, CreatedAt: store.NewT(time.Now())})
	})
	ctx := t.Context()
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	if _, err := ApplyPush(ctx, st, f, plan); err != nil {
		t.Fatal(err)
	}
	if f.SubIssueLinks != 1 {
		t.Fatalf("sub-issue links = %d, want 1", f.SubIssueLinks)
	}
	// Re-apply with AlreadyLinked: no new link, no warning.
	f.AlreadyLinked = true
	plan, _ = PlanPush(ctx, st, f, "acme/widget")
	rep, err := ApplyPush(ctx, st, f, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range rep.Warnings {
		if strings.Contains(w, "sub-issue link under") {
			t.Fatalf("already-linked must be a silent no-op, got warning %q", w)
		}
	}
	if f.SubIssueLinks != 1 {
		t.Fatalf("sub-issue links after re-apply = %d, want 1", f.SubIssueLinks)
	}
}

// TestApplyPushInvalidAssigneeFallback: an invalid-assignee rejection retries
// once without the assignee and warns; the push succeeds.
func TestApplyPushInvalidAssigneeFallback(t *testing.T) {
	f := NewFake("acme/widget")
	f.RejectAssignees = true
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) { i.Assignee = "ghost" })
	plan, err := PlanPush(t.Context(), st, f, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ApplyPush(t.Context(), st, f, plan)
	if err != nil {
		t.Fatalf("assignee fallback must succeed: %v", err)
	}
	if rep.Created != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "assignee dropped") {
		t.Fatalf("warnings = %v", rep.Warnings)
	}
	if iss, _ := f.Issue(1); len(iss.Assignees) != 0 {
		t.Fatalf("assignees = %v, want none", iss.Assignees)
	}
}

// TestPlanApplyParity: the dry-run census (plan) equals what apply does on the
// same remote state — the preview-vs-apply standard, now at package level.
func TestPlanApplyParity(t *testing.T) {
	f := NewFake("acme/widget")
	st := testStore(t)
	seed(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "note", Author: "t", CreatedAt: store.NewT(time.Now())}}
	})
	seed(t, st, "bt-b", "B", nil)
	ctx := t.Context()
	plan, _ := PlanPush(ctx, st, f, "acme/widget")
	var create, update, skip, comments int
	for _, a := range plan.Actions {
		switch a.Kind {
		case ActionCreate:
			create++
		case ActionUpdate:
			update++
		case ActionSkip:
			skip++
		}
		comments += len(a.Comments)
	}
	if create != 2 || comments != 1 {
		t.Fatalf("plan census = %d/%d/%d comments=%d", create, update, skip, comments)
	}
	rep, err := ApplyPush(ctx, st, f, plan)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Created != create || rep.Updated != update || rep.Skipped != skip || rep.CommentsCreated != comments {
		t.Fatalf("apply (%d/%d/%d c=%d) drifted from plan (%d/%d/%d c=%d)",
			rep.Created, rep.Updated, rep.Skipped, rep.CommentsCreated, create, update, skip, comments)
	}
}
