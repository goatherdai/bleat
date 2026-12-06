package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// TestGithubCommentAddedAfterPushMirrors: a comment added after a push is part
// of the sync predicate — dry-run reports it and the next push creates it.
func TestGithubCommentAddedAfterPushMirrors(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	iss, err := st.Load("bt-a")
	if err != nil {
		t.Fatal(err)
	}
	iss.Comments = append(iss.Comments, store.Comment{ID: "bt-x", Text: "later", Author: "tester", CreatedAt: store.NewT(time.Now())})
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	// Dry-run must promote the issue to update and report the pending comment.
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	census := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if census["would_comment"] != float64(1) || census["would_update"] != float64(1) {
		t.Fatalf("dry-run after comment = %v (want would_comment=1, would_update=1)", census)
	}
	// Apply creates the comment.
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["comments_created"] != float64(1) {
		t.Fatalf("comments_created = %v, want 1", rep["comments_created"])
	}
	if len(f.comments[1]) != 1 || !strings.Contains(f.comments[1][0], "<!-- bleat:bt-x -->") {
		t.Fatalf("remote comments = %v", f.comments[1])
	}
}

// TestGithubFailedCommentRetried: a failed comment POST must not be recorded as
// applied (empty hash bookmark), so the next push retries it; per-result
// comments_created is the ACTUAL success count, not the attempted count.
func TestGithubFailedCommentRetried(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "hi", Author: "tester", CreatedAt: store.NewT(time.Now())}}
	})
	f.failCommentCount = 1
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep1 := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep1["comments_created"] != float64(0) {
		t.Fatalf("first push comments_created = %v, want 0 (actual, not attempted)", rep1["comments_created"])
	}
	iss, _ := st.Load("bt-a")
	if sync, ok := iss.GetSync(); !ok || sync.Hash != "" {
		t.Fatalf("after failed comment sync = %+v ok=%v (want empty hash so retry happens)", sync, ok)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep2 := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep2["comments_created"] != float64(1) {
		t.Fatalf("second push comments_created = %v, want 1 (retried)", rep2["comments_created"])
	}
	if len(f.comments[1]) != 1 {
		t.Fatalf("remote comments = %v, want 1", f.comments[1])
	}
}

// TestGithubFailedClosePatchRetried: a failed close-PATCH must not be recorded
// as applied, so the next push re-attempts closing the issue.
func TestGithubFailedClosePatchRetried(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Closed", func(i *store.Issue) {
		i.Status = store.StatusClosed
		i.CloseReason = "done"
		i.ClosedAt = store.NewT(time.Now())
	})
	f.failClosePatchCount = 1
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	if f.issues[1].State != "open" {
		t.Fatalf("first push state = %q, want open (close PATCH failed)", f.issues[1].State)
	}
	iss, _ := st.Load("bt-a")
	if sync, ok := iss.GetSync(); !ok || sync.Hash != "" {
		t.Fatalf("after failed close sync = %+v ok=%v (want empty hash so retry happens)", sync, ok)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	if f.issues[1].State != "closed" {
		t.Fatalf("second push state = %q, want closed (re-attempt succeeded)", f.issues[1].State)
	}
}

// TestGithubForeignExternalRefCreates: a foreign-repo external_ref is never
// trusted as a match, so the issue is CREATED rather than PATCHing someone
// else's issue (the migration corpus carries many foreign refs).
func TestGithubForeignExternalRefCreates(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	foreign := f.addIssue(5, "Someone else", "theirs", "open")
	seedGH(t, st, "bt-a", "Mine", func(i *store.Issue) {
		i.ExternalRef = "https://github.com/other/repo/issues/5"
	})
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(1) || rep["updated"] != float64(0) {
		t.Fatalf("counts = %v (foreign extref must create, not update)", rep)
	}
	if f.patches[5] != 0 {
		t.Fatalf("PATCHed foreign issue #5 %d time(s)", f.patches[5])
	}
	if foreign.Title != "Someone else" {
		t.Fatalf("foreign issue was mutated: %q", foreign.Title)
	}
}
