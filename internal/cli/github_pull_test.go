package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// --- pull: contract tests over the HTTP fake (the full REST path) ----------

// TestGithubPullAdoptsRemoteOnlyIssue: a GitHub-only issue is pulled into
// bleat as a new issue with the identity bookmark and the human's fields.
func TestGithubPullAdoptsRemoteOnlyIssue(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	f.addIssue(3, "Filed on GitHub", "A human body", "open")

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(1) {
		t.Fatalf("report = %v", rep)
	}
	results, _ := rep["results"].([]any)
	r0 := results[0].(map[string]any)
	id := r0["id"].(string)

	got, err := st.Load(id)
	if err != nil {
		t.Fatalf("adopted issue %s missing: %v", id, err)
	}
	if got.Title != "Filed on GitHub" || got.Description != "A human body" {
		t.Fatalf("adopted fields = %+v", got)
	}
	if got.ExternalRef != "https://github.com/acme/widget/issues/3" {
		t.Fatalf("external_ref = %q", got.ExternalRef)
	}
	sy, ok := got.GetSync()
	if !ok || sy.Number != 3 || sy.Repo != "acme/widget" || sy.Hash != "" {
		t.Fatalf("bookmark = %+v ok=%v (hash must be empty: never pushed)", sy, ok)
	}
}

// TestGithubPullMergesRemoteEdit: a human edit on GitHub lands locally and
// the bookmark advances so the next push is a skip.
func TestGithubPullMergesRemoteEdit(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	// Human edits the title on GitHub.
	f.issues[1].Title = "Edited on GitHub"

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["updated"] != float64(1) || rep["created"] != float64(0) {
		t.Fatalf("report = %v", rep)
	}
	got, _ := st.Load("bt-a")
	if got.Title != "Edited on GitHub" {
		t.Fatalf("title = %q", got.Title)
	}
	sy, _ := got.GetSync()
	if sy.Hash == "" {
		t.Fatalf("bookmark must advance on a remote-driven merge")
	}
	// The next push is now a skip: the mirror already holds the content.
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	rep2 := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep2["skipped"] != float64(1) {
		t.Fatalf("post-pull push = %v, want skip (mirror holds the content)", rep2)
	}
}

// TestGithubPullDryRunParity: the dry-run census equals what apply does on
// the same server state, and dry-run writes nothing.
func TestGithubPullDryRunParity(t *testing.T) {
	f := newFakeGH(t)
	e, st, dir := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", func(i *store.Issue) { i.Assignee = "alice" })
	seedGH(t, st, "bt-b", "Second", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	f.mutating = 0
	// One remote edit (merge), one GitHub-only issue (adopt), one untouched.
	f.issues[1].Title = "Edited on GitHub"
	f.addIssue(7, "Filed on GitHub", "body", "open")

	writesBefore := st.Writes
	snap := dirSnapshot(t, dir)
	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	dry := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if dry["dry_run"] != true {
		t.Fatalf("dry_run flag missing: %v", dry)
	}
	if st.Writes != writesBefore {
		t.Fatalf("dry-run wrote %d store file(s)", st.Writes-writesBefore)
	}
	if changed := dirChanged(t, dir, snap); changed != "" {
		t.Fatalf("dry-run changed %s", changed)
	}
	if f.mutating != 0 {
		t.Fatalf("dry-run issued %d mutating request(s)", f.mutating)
	}

	// Apply does exactly what the census said.
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d", code)
	}
	app := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if app["created"] != dry["would_create"] || app["updated"] != dry["would_update"] ||
		app["skipped"] != dry["would_skip"] || app["comments_created"] != dry["would_comment"] {
		t.Fatalf("apply %v drifted from dry-run %v", app, dry)
	}
}

// TestGithubPullConflictAborts: a both-sides edit aborts atomically — exit 1,
// the conflicts envelope carries {id,field,local,remote,base}, nothing is
// written (not even the clean remote edit on the other issue).
func TestGithubPullConflictAborts(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original A", nil)
	seedGH(t, st, "bt-b", "Original B", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	// bt-a: conflict (local + remote edits differ).
	issA, _ := st.Load("bt-a")
	issA.Title = "Local A"
	if err := st.Save(issA); err != nil {
		t.Fatal(err)
	}
	f.issues[1].Title = "Remote A"
	// bt-b: a CLEAN remote edit that must be withheld by the atomic abort.
	f.issues[2].Title = "Remote B"

	writesBefore := st.Writes
	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 1 {
		t.Fatalf("pull exit=%d, want 1 (conflict)", code)
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(0) || rep["updated"] != float64(0) {
		t.Fatalf("conflict report counts = %v", rep)
	}
	conflicts, _ := rep["conflicts"].([]any)
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %v", conflicts)
	}
	c := conflicts[0].(map[string]any)
	if c["id"] != "bt-a" || c["field"] != "title" || c["local"] != "Local A" ||
		c["remote"] != "Remote A" || c["base"] != "Original A" {
		t.Fatalf("conflict = %v", c)
	}
	if st.Writes != writesBefore {
		t.Fatalf("conflicted pull wrote %d file(s)", st.Writes-writesBefore)
	}
	gotB, _ := st.Load("bt-b")
	if gotB.Title != "Original B" {
		t.Fatalf("the clean edit must be withheld too, got %q", gotB.Title)
	}
	// Resolving (adopt the remote value) and re-running succeeds.
	issA2, _ := st.Load("bt-a")
	issA2.Title = "Remote A"
	if err := st.Save(issA2); err != nil {
		t.Fatal(err)
	}
	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull after resolve exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
}

// TestGithubPullConflictHumanStreams: in human mode the abort goes to stderr
// with one conflict line per field; stdout stays empty.
func TestGithubPullConflictHumanStreams(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	iss, _ := st.Load("bt-a")
	iss.Title = "Local"
	_ = st.Save(iss)
	f.issues[1].Title = "Remote"

	if code := driveGH(t, e, "pull", "--repo", "acme/widget"); code != 1 {
		t.Fatalf("pull exit=%d, want 1", code)
	}
	stdout := e.Stdout.(*bytes.Buffer).String()
	stderr := e.Stderr.(*bytes.Buffer).String()
	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("an aborted pull prints no result on stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "aborted") || !strings.Contains(stderr, "bt-a.title") {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestGithubPullTwiceNoOp: a second pull over a reconciled state is a no-op.
func TestGithubPullTwiceNoOp(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	f.issues[1].Title = "Edited on GitHub"
	f.addComment(1, "human note")

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull exit=%d", code)
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["updated"] != float64(1) || rep["comments_created"] != float64(1) {
		t.Fatalf("first pull = %v", rep)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second pull exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep2 := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep2["created"] != float64(0) || rep2["updated"] != float64(0) || rep2["comments_created"] != float64(0) {
		t.Fatalf("second pull = %v, want a no-op", rep2)
	}
	// And the comment was adopted exactly once.
	got, _ := st.Load("bt-a")
	if len(got.Comments) != 1 {
		t.Fatalf("comments = %+v", got.Comments)
	}
}

// TestGithubPullCommentAdoptionFields: an adopted comment keeps the GitHub
// author and timestamp; a bleat-originated comment is never re-adopted.
func TestGithubPullCommentAdoptionFields(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "local note", Author: "tester", CreatedAt: store.NewT(time.Now())}}
	})
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	// The push mirrored bt-c1 (with marker); a human adds a second comment.
	f.addCommentBy(1, "human words", "hr-person", "2026-07-01T12:00:00Z")

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull exit=%d", code)
	}
	got, _ := st.Load("bt-a")
	if len(got.Comments) != 2 {
		t.Fatalf("comments = %+v", got.Comments)
	}
	adopted := got.Comments[1]
	if adopted.Author != "hr-person" || adopted.Text != "human words" {
		t.Fatalf("adopted = %+v", adopted)
	}
	if !strings.HasPrefix(adopted.CreatedAt.Nano(), "2026-07-01T12:00:00") {
		t.Fatalf("created_at = %v, want the remote timestamp", adopted.CreatedAt)
	}
	sy, _ := got.GetSync()
	if len(sy.Pulled) != 1 {
		t.Fatalf("pulled map = %+v", sy.Pulled)
	}
}

// TestGithubPullLocalOnlyEditSkips: a local edit since the last push is kept
// and reported as pending, not clobbered by the pull.
func TestGithubPullLocalOnlyEditSkips(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	iss, _ := st.Load("bt-a")
	iss.Title = "Local edit"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull exit=%d", code)
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["skipped"] != float64(1) || rep["updated"] != float64(0) {
		t.Fatalf("report = %v", rep)
	}
	got, _ := st.Load("bt-a")
	if got.Title != "Local edit" {
		t.Fatalf("local edit clobbered: %q", got.Title)
	}
}

// TestGithubPullDeletedRemoteWarns: a bookmarked issue whose remote vanished
// is skipped with a warning and left untouched.
func TestGithubPullDeletedRemoteWarns(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	delete(f.issues, 1)

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("pull exit=%d", code)
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["skipped"] != float64(1) {
		t.Fatalf("report = %v", rep)
	}
	warns, _ := rep["warnings"].([]any)
	found := false
	for _, w := range warns {
		if strings.Contains(fmt.Sprint(w), "deleted or transferred") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", warns)
	}
}

// TestGithubPullUsageErrors: the pull subcommand shares the repo validation.
func TestGithubPullUsageErrors(t *testing.T) {
	newFakeGH(t)
	e, _, _ := ghEnv(t)
	if code := driveGH(t, e, "pull", "--repo", "not-a-repo"); code != 2 {
		t.Fatalf("bad repo exit = %d, want 2", code)
	}
}

// TestGithubPullEnvelopeKeysDocumented verifies every key the pull envelopes
// actually emit is named in docs/API.md, and the pull row is pinned.
func TestGithubPullEnvelopeKeysDocumented(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)

	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "API.md"))
	if err != nil {
		t.Fatalf("read API.md: %v", err)
	}
	doc := string(b)
	for _, want := range []string{"github pull", `"would_comment"`, `"conflicts"`, `"comments_created"`, "Pull twice = no-op"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("API.md pull contract missing %q", want)
		}
	}

	if code := driveGH(t, e, "pull", "--dry-run", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	dry := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	requireKeysDocumented(t, doc, dry)
	if acts, _ := dry["actions"].([]any); len(acts) > 0 {
		requireKeysDocumented(t, doc, acts[0].(map[string]any))
	}

	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d", code)
	}
	app := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	requireKeysDocumented(t, doc, app)
	if results, _ := app["results"].([]any); len(results) > 0 {
		requireKeysDocumented(t, doc, results[0].(map[string]any))
	}
}

// TestGithubPullConflictEnvelopeKeysDocumented pins the conflict-abort
// envelope (zero counts + the conflicts array) against the API contract.
func TestGithubPullConflictEnvelopeKeysDocumented(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	iss, _ := st.Load("bt-a")
	iss.Title = "Local"
	_ = st.Save(iss)
	f.issues[1].Title = "Remote"

	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "API.md"))
	if err != nil {
		t.Fatalf("read API.md: %v", err)
	}
	doc := string(b)

	if code := driveGH(t, e, "pull", "--repo", "acme/widget", "--json"); code != 1 {
		t.Fatalf("pull exit=%d, want 1", code)
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	requireKeysDocumented(t, doc, rep)
	conflicts, _ := rep["conflicts"].([]any)
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %v", conflicts)
	}
	requireKeysDocumented(t, doc, conflicts[0].(map[string]any))
	if rep["created"] != float64(0) || rep["updated"] != float64(0) {
		t.Fatalf("conflict counts must be zero: %v", rep)
	}
}
