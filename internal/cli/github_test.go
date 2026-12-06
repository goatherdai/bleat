package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// --- fake GitHub server ----------------------------------------------------

// fakeIssue is one simulated remote issue.
type fakeIssue struct {
	ID       int
	Number   int
	State    string
	Title    string
	Body     string
	Labels   []string
	Assignee string
}

// fakeGH is a tiny in-memory GitHub issues API sufficient for the push verb.
type fakeGH struct {
	mu       sync.Mutex
	owner    string
	name     string
	issues   map[int]*fakeIssue // by number
	comments map[int][]string   // number -> comment bodies
	nextID   int
	nextNum  int

	// knobs
	rejectAssignee      bool // 422 while an assignee is present
	rateLimitWrite      bool // 429 (Retry-After: 0) on the next mutating request
	failCommentCount    int  // number of upcoming comment POSTs to fail (500)
	failClosePatchCount int  // number of upcoming state=closed PATCHes to fail (500)

	// observations
	mutating  int
	requests  []string
	patches   map[int]int // number -> PATCH call count
	subIssues int
	server    *httptest.Server
}

type ghReqBody struct {
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	State     string   `json:"state"`
	Labels    []string `json:"labels"`
	Assignees []string `json:"assignees"`
}

func newFakeGH(t *testing.T) *fakeGH {
	t.Helper()
	f := &fakeGH{
		owner: "acme", name: "widget",
		issues:   map[int]*fakeIssue{},
		comments: map[int][]string{},
		patches:  map[int]int{},
		nextID:   100, nextNum: 0,
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	old := GitHubAPIBase
	GitHubAPIBase = f.server.URL
	t.Cleanup(func() { GitHubAPIBase = old })
	t.Setenv("GITHUB_TOKEN", "test-token")
	return f
}

func (f *fakeGH) addIssue(number int, title, body, state string) *fakeIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss := &fakeIssue{ID: 1000 + number, Number: number, Title: title, Body: body, State: state}
	f.issues[number] = iss
	if number > f.nextNum {
		f.nextNum = number
	}
	return iss
}

func (f *fakeGH) addComment(number int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments[number] = append(f.comments[number], body)
}

func (f *fakeGH) issueJSON(iss *fakeIssue) map[string]any {
	labs := make([]map[string]string, 0, len(iss.Labels))
	for _, l := range iss.Labels {
		labs = append(labs, map[string]string{"name": l})
	}
	var assignee any
	if iss.Assignee != "" {
		assignee = map[string]string{"login": iss.Assignee}
	}
	return map[string]any{
		"id":       iss.ID,
		"node_id":  fmt.Sprintf("node-%d", iss.ID),
		"number":   iss.Number,
		"html_url": fmt.Sprintf("https://github.com/%s/%s/issues/%d", f.owner, f.name, iss.Number),
		"state":    iss.State,
		"title":    iss.Title,
		"body":     iss.Body,
		"labels":   labs,
		"assignee": assignee,
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeGH) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	f.requests = append(f.requests, r.Method+" "+path)
	if r.Method != http.MethodGet {
		f.mutating++
	}
	if f.rateLimitWrite && r.Method != http.MethodGet {
		f.rateLimitWrite = false
		w.Header().Set("Retry-After", "0")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"message": "rate limited"})
		return
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 4 || parts[0] != "repos" {
		http.NotFound(w, r)
		return
	}
	var body ghReqBody
	if r.Method != http.MethodGet && r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		if len(b) > 0 {
			_ = json.Unmarshal(b, &body)
		}
	}

	switch {
	case len(parts) == 4 && parts[3] == "issues" && r.Method == http.MethodGet:
		out := make([]map[string]any, 0, len(f.issues))
		for n := 1; n <= f.nextNum; n++ {
			if iss, ok := f.issues[n]; ok {
				out = append(out, f.issueJSON(iss))
			}
		}
		writeJSON(w, http.StatusOK, out)

	case len(parts) == 4 && parts[3] == "issues" && r.Method == http.MethodPost:
		if f.rejectAssignee && len(body.Assignees) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"})
			return
		}
		f.nextID++
		f.nextNum++
		iss := &fakeIssue{ID: f.nextID, Number: f.nextNum, State: "open", Title: body.Title, Body: body.Body, Labels: body.Labels}
		if len(body.Assignees) > 0 {
			iss.Assignee = body.Assignees[0]
		}
		f.issues[iss.Number] = iss
		writeJSON(w, http.StatusCreated, f.issueJSON(iss))

	case len(parts) == 5 && r.Method == http.MethodPatch:
		num := atoi(parts[4])
		f.patches[num]++
		iss := f.issues[num]
		if iss == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		if f.rejectAssignee && len(body.Assignees) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"})
			return
		}
		if body.State == "closed" && f.failClosePatchCount > 0 {
			f.failClosePatchCount--
			writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "boom"})
			return
		}
		iss.Title, iss.Body, iss.Labels = body.Title, body.Body, body.Labels
		if body.State != "" {
			iss.State = body.State
		}
		iss.Assignee = ""
		if len(body.Assignees) > 0 {
			iss.Assignee = body.Assignees[0]
		}
		writeJSON(w, http.StatusOK, f.issueJSON(iss))

	case len(parts) == 6 && parts[5] == "comments":
		num := atoi(parts[4])
		if r.Method == http.MethodGet {
			out := make([]map[string]any, 0, len(f.comments[num]))
			for i, cb := range f.comments[num] {
				out = append(out, map[string]any{"id": i + 1, "body": cb})
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		if f.failCommentCount > 0 {
			f.failCommentCount--
			writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "boom"})
			return
		}
		f.comments[num] = append(f.comments[num], body.Body)
		writeJSON(w, http.StatusCreated, map[string]any{"id": len(f.comments[num]), "body": body.Body})

	case len(parts) == 6 && parts[5] == "sub_issues" && r.Method == http.MethodPost:
		f.subIssues++
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true})

	default:
		http.NotFound(w, r)
	}
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// --- test helpers ----------------------------------------------------------

func ghEnv(t *testing.T) (*Env, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Init(filepath.Join(dir, ".issues"), "bt")
	if err != nil {
		t.Fatalf("init store: %v", err)
	}
	e := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Cwd: dir, Actor: "tester", Store: st}
	return e, st, dir
}

func seedGH(t *testing.T, st *store.Store, id, title string, mutate func(*store.Issue)) {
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
}

// driveGH parses args and invokes cmdGithub directly (bypassing discovery, so
// the test controls the store pointer and json mode).
func driveGH(t *testing.T, e *Env, args ...string) int {
	t.Helper()
	f := parseArgs(args)
	if len(f.problems) > 0 {
		t.Fatalf("flag parse problems: %v", f.problems)
	}
	e.json = f.truthy("json")
	return e.cmdGithub(f, f.positional)
}

func decodeJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return m
}

// --- tests -----------------------------------------------------------------

// TestGithubCreatePushesAndSavesSync: an unmatched local issue is created, and
// its external_ref + metadata.sync bookmark are saved locally.
func TestGithubCreatePushesAndSavesSync(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "First issue", func(i *store.Issue) {
		i.Description = "hello"
		i.Labels = []string{"ui"}
	})

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(1) || rep["updated"] != float64(0) || rep["skipped"] != float64(0) {
		t.Fatalf("report counts = %v", rep)
	}
	if len(f.issues) != 1 {
		t.Fatalf("server has %d issues, want 1", len(f.issues))
	}
	// Remote body must carry the marker last and mapped content.
	got := f.issues[1].Body
	if !strings.Contains(got, "hello") || !strings.Contains(got, "<!-- bleat:bt-a -->") {
		t.Fatalf("remote body = %q", got)
	}
	// Local issue saved with external_ref + sync hash.
	reloaded, err := st.Load("bt-a")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ExternalRef != "https://github.com/acme/widget/issues/1" {
		t.Fatalf("external_ref = %q", reloaded.ExternalRef)
	}
	if sync, ok := reloaded.GetSync(); !ok || sync.Hash == "" || sync.Number != 1 {
		t.Fatalf("sync state = %+v ok=%v", sync, ok)
	}
	// Labels carry the store vocabulary.
	hasType, hasPrio := false, false
	for _, l := range f.issues[1].Labels {
		if l == "type:task" {
			hasType = true
		}
		if l == "priority:2" {
			hasPrio = true
		}
	}
	if !hasType || !hasPrio {
		t.Fatalf("labels = %v", f.issues[1].Labels)
	}
}

// TestGithubSkipOnHashMatch: a second push with no local change is a skip.
func TestGithubSkipOnHashMatch(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Stable", nil)

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("first push exit=%d", code)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(0) || rep["updated"] != float64(0) || rep["skipped"] != float64(1) {
		t.Fatalf("second-push counts = %v", rep)
	}
}

// TestGithubUpdateOnHashChange: changing the local issue re-pushes it.
func TestGithubUpdateOnHashChange(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Original", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 0 {
		t.Fatalf("first push exit=%d", code)
	}
	iss, err := st.Load("bt-a")
	if err != nil {
		t.Fatal(err)
	}
	iss.Title = "Renamed"
	if err := st.Save(iss); err != nil {
		t.Fatal(err)
	}
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["updated"] != float64(1) || rep["created"] != float64(0) {
		t.Fatalf("update counts = %v", rep)
	}
	if f.issues[1].Title != "Renamed" {
		t.Fatalf("remote title = %q", f.issues[1].Title)
	}
}

// TestGithubDryRunWritesNothing: --dry-run issues no mutating request and does
// not touch the local store.
func TestGithubDryRunWritesNothing(t *testing.T) {
	f := newFakeGH(t)
	e, st, dir := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	seedGH(t, st, "bt-b", "B", nil)

	writesBefore := st.Writes
	snap := dirSnapshot(t, filepath.Join(dir, ".issues"))

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	if f.mutating != 0 {
		t.Fatalf("dry-run issued %d mutating request(s)", f.mutating)
	}
	if st.Writes != writesBefore {
		t.Fatalf("dry-run wrote %d store file(s)", st.Writes-writesBefore)
	}
	if changed := dirChanged(t, filepath.Join(dir, ".issues"), snap); changed != "" {
		t.Fatalf("dry-run changed %s", changed)
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["dry_run"] != true || rep["would_create"] != float64(2) {
		t.Fatalf("dry-run census = %v", rep)
	}
}

// TestGithubDryRunApplyParity: the dry-run census equals what apply does on the
// same server state — the core preview-vs-apply standard.
func TestGithubDryRunApplyParity(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	seedGH(t, st, "bt-b", "B", nil)
	seedGH(t, st, "bt-c", "C", nil)

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d", code)
	}
	census := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))

	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))

	for _, pair := range [][2]string{{"would_create", "created"}, {"would_update", "updated"}, {"would_skip", "skipped"}} {
		if census[pair[0]] != rep[pair[1]] {
			t.Fatalf("parity drift: %s=%v vs %s=%v", pair[0], census[pair[0]], pair[1], rep[pair[1]])
		}
	}
	// Per-issue action kinds must line up too.
	want := map[string]string{"create": "created", "update": "updated", "skip": "skipped"}
	censusActions := actionKinds(t, census)
	resultActions := resultActionKinds(t, rep)
	if len(censusActions) != len(resultActions) {
		t.Fatalf("action count drift: %v vs %v", censusActions, resultActions)
	}
	for id, kind := range censusActions {
		if resultActions[id] != want[kind] {
			t.Fatalf("issue %s: dry-run %q vs apply %q", id, kind, resultActions[id])
		}
	}
}

// TestGithubCommentMarkerDedup: comments already present (by marker) are not
// re-created; only the missing one is pushed.
func TestGithubCommentMarkerDedup(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	// Remote issue already carries our marker and comment c1's marker.
	remote := f.addIssue(1, "Existing", "body\n\n<!-- bleat:bt-a -->", "open")
	f.addComment(1, "already there\n\n<!-- bleat:bt-c1 -->")
	seedGH(t, st, "bt-a", "Existing", func(i *store.Issue) {
		i.Comments = []store.Comment{
			{ID: "bt-c1", Author: "tester", Text: "already there", CreatedAt: store.NewT(time.Now())},
			{ID: "bt-c2", Author: "tester", Text: "brand new", CreatedAt: store.NewT(time.Now())},
		}
	})
	_ = remote

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["comments_created"] != float64(1) {
		t.Fatalf("comments_created = %v (want 1: only c2)", rep["comments_created"])
	}
	if len(f.comments[1]) != 2 {
		t.Fatalf("server comments = %v (want 2)", f.comments[1])
	}
	if !strings.Contains(f.comments[1][1], "<!-- bleat:bt-c2 -->") {
		t.Fatalf("new comment missing c2 marker: %q", f.comments[1][1])
	}
}

// TestGithubClosedStateMapping: a closed local issue mirrors state=closed and
// carries the close reason in the body.
func TestGithubClosedStateMapping(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Done", func(i *store.Issue) {
		i.Status = store.StatusClosed
		i.CloseReason = "shipped"
		i.ClosedAt = store.NewT(time.Now())
	})
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	if f.issues[1].State != "closed" {
		t.Fatalf("remote state = %q, want closed", f.issues[1].State)
	}
	if !strings.Contains(f.issues[1].Body, "## Close Reason") {
		t.Fatalf("body missing close reason: %q", f.issues[1].Body)
	}
}

// TestGithubMatchByMarkerNoExternalRef: a remote issue is matched by its body
// marker even when the local issue has no external_ref, so it is updated rather
// than duplicated.
func TestGithubMatchByMarkerNoExternalRef(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	f.addIssue(7, "Old title", "stale\n\n<!-- bleat:bt-a -->", "open")
	seedGH(t, st, "bt-a", "New title", nil)

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d", code)
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["updated"] != float64(1) || rep["created"] != float64(0) {
		t.Fatalf("counts = %v (marker match should update, not create)", rep)
	}
	if len(f.issues) != 1 || f.issues[7].Title != "New title" {
		t.Fatalf("remote not updated in place: %v", f.issues)
	}
}

// TestGithubAssigneeRejectedIsWarning: a 422 on the assignee retries without it
// and records a warning instead of failing.
func TestGithubAssigneeRejectedIsWarning(t *testing.T) {
	f := newFakeGH(t)
	f.rejectAssignee = true // any assignee-bearing write 422s
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Assigned", func(i *store.Issue) { i.Assignee = "ghost-user" })

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeJSON(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["created"] != float64(1) {
		t.Fatalf("created = %v", rep["created"])
	}
	warns, _ := rep["warnings"].([]any)
	found := false
	for _, w := range warns {
		if strings.Contains(fmt.Sprint(w), "assignee dropped") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing assignee warning: %v", warns)
	}
	if f.issues[1].Assignee != "" {
		t.Fatalf("remote assignee = %q, want empty", f.issues[1].Assignee)
	}
}

// TestGithubSubIssuesLinkedOnce: a parent-child edge becomes a sub-issue POST.
func TestGithubSubIssuesLinkedOnce(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-parent", "Parent", nil)
	seedGH(t, st, "bt-child", "Child", func(i *store.Issue) {
		i.AddDependency(store.Dependency{DependsOnID: "bt-parent", Type: store.DepParent, CreatedAt: store.NewT(time.Now())})
	})
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	if f.subIssues != 1 {
		t.Fatalf("sub-issue POSTs = %d, want 1", f.subIssues)
	}
}

// TestGithubBlockedByLine: once a blocker is mirrored, a blocks dep renders
// "Blocked by #N"; a blocker with no mirror number renders the bleat id.
func TestGithubBlockedByLine(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	// First push mirrors the blocker so its remote number is known.
	seedGH(t, st, "bt-blocker", "Blocker", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	// Now a blocked issue (references the mirrored blocker) and an orphan whose
	// blocker does not exist.
	seedGH(t, st, "bt-blocked", "Blocked", func(i *store.Issue) {
		i.AddDependency(store.Dependency{DependsOnID: "bt-blocker", Type: store.DepBlocks, CreatedAt: store.NewT(time.Now())})
	})
	seedGH(t, st, "bt-orphan", "Orphan", func(i *store.Issue) {
		i.AddDependency(store.Dependency{DependsOnID: "bt-missing", Type: store.DepBlocks, CreatedAt: store.NewT(time.Now())})
	})
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	var blocked, orphan *fakeIssue
	for _, iss := range f.issues {
		switch iss.Title {
		case "Blocked":
			blocked = iss
		case "Orphan":
			orphan = iss
		}
	}
	if blocked == nil || !strings.Contains(blocked.Body, "Blocked by #") {
		t.Fatalf("blocked body should reference a remote number: %v", blocked)
	}
	if orphan == nil || !strings.Contains(orphan.Body, "Blocked by bt-missing") {
		t.Fatalf("orphan body should carry the bleat id: %v", orphan)
	}
}

// TestGithubMissingToken: absent token is a clear error, exit 1, no request.
func TestGithubMissingToken(t *testing.T) {
	newFakeGH(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 1 {
		t.Fatalf("missing-token exit = %d, want 1", code)
	}
	if !strings.Contains(e.Stderr.(*bytes.Buffer).String(), "GITHUB_TOKEN") {
		t.Fatalf("stderr should name the token vars: %q", e.Stderr.(*bytes.Buffer).String())
	}
}

// TestGithubClientRateLimitRetry: a 429 with Retry-After is waited out once and
// retried, without a real sleep.
func TestGithubClientRateLimitRetry(t *testing.T) {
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
	old := GitHubAPIBase
	GitHubAPIBase = srv.URL
	defer func() { GitHubAPIBase = old }()

	c := newGHClient("tok")
	var slept time.Duration
	c.sleep = func(d time.Duration) { slept = d }
	iss, err := c.createIssue(t.Context(), "acme/widget", ghPayload{Title: "x"})
	if err != nil {
		t.Fatalf("createIssue after retry: %v", err)
	}
	if iss.Number != 1 || hits != 2 {
		t.Fatalf("retry did not recover: number=%d hits=%d", iss.Number, hits)
	}
	if slept != 5*time.Second {
		t.Fatalf("slept = %v, want 5s (bounded wait)", slept)
	}
}

// TestGithubUsageErrors: subcommand and repo validation exit 2/1.
func TestGithubUsageErrors(t *testing.T) {
	newFakeGH(t)
	e, _, _ := ghEnv(t)
	if code := driveGH(t, e, "push", "--repo", "not-a-repo"); code != 2 {
		t.Fatalf("bad repo exit = %d, want 2 (usage/flag error)", code)
	}
	if code := driveGH(t, e); code != 2 { // no subcommand
		t.Fatalf("no subcommand exit = %d, want 2", code)
	}
	if code := driveGH(t, e, "fetch"); code != 2 { // only push exists
		t.Fatalf("unknown subcommand exit = %d, want 2", code)
	}
}

// TestGithubAPIRowPinned pins the docs/API.md row for the new verb.
func TestGithubAPIRowPinned(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "API.md"))
	if err != nil {
		t.Fatalf("read API.md: %v", err)
	}
	doc := string(b)
	if !strings.Contains(doc, "github push") {
		t.Fatalf("API.md missing github push row")
	}
	if !strings.Contains(doc, "--dry-run") || !strings.Contains(doc, "--repo") {
		t.Fatalf("API.md github push row missing --dry-run/--repo")
	}
}

// --- small helpers ---------------------------------------------------------

func actionKinds(t *testing.T, census map[string]any) map[string]string {
	t.Helper()
	out := map[string]string{}
	acts, _ := census["actions"].([]any)
	for _, a := range acts {
		m := a.(map[string]any)
		out[m["id"].(string)] = m["action"].(string)
	}
	return out
}

func resultActionKinds(t *testing.T, rep map[string]any) map[string]string {
	t.Helper()
	out := map[string]string{}
	rs, _ := rep["results"].([]any)
	for _, r := range rs {
		m := r.(map[string]any)
		out[m["id"].(string)] = m["action"].(string)
	}
	return out
}

func dirSnapshot(t *testing.T, dir string) map[string]time.Time {
	t.Helper()
	out := map[string]time.Time{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = fi.ModTime()
	}
	return out
}

func dirChanged(t *testing.T, dir string, before map[string]time.Time) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(before) {
		return fmt.Sprintf("file count %d -> %d", len(before), len(entries))
	}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		if mt, ok := before[e.Name()]; !ok || !fi.ModTime().Equal(mt) {
			return e.Name()
		}
	}
	return ""
}

// TestGithubRunWiring proves the verb is registered and dispatches through Run
// without needing the network (token check precedes any request).
func TestGithubRunWiring(t *testing.T) {
	newFakeGH(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	dir := t.TempDir()
	if _, err := store.Init(filepath.Join(dir, ".issues"), "bt"); err != nil {
		t.Fatalf("init: %v", err)
	}
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Cwd: dir, Actor: "tester"}
	if code := Run([]string{"github"}, env); code != 2 {
		t.Fatalf("github with no subcommand exit = %d, want 2", code)
	}
	if strings.Contains(env.Stderr.(*bytes.Buffer).String(), "unknown command") {
		t.Fatalf("github verb not registered: %s", env.Stderr.(*bytes.Buffer).String())
	}
	env2 := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Cwd: dir, Actor: "tester"}
	if code := Run([]string{"github", "push", "--bogus"}, env2); code != 2 {
		t.Fatalf("unknown flag exit = %d, want 2", code)
	}
	env3 := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Cwd: dir, Actor: "tester"}
	if code := Run([]string{"github", "push", "--repo", "acme/widget"}, env3); code != 1 {
		t.Fatalf("missing token exit = %d, want 1", code)
	}
	if !strings.Contains(env3.Stderr.(*bytes.Buffer).String(), "GITHUB_TOKEN") {
		t.Fatalf("stderr should name the token: %s", env3.Stderr.(*bytes.Buffer).String())
	}
}

// TestGithubParseRepoURL pins https and ssh remote URL parsing.
func TestGithubParseRepoURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/acme/widget.git":   "acme/widget",
		"https://github.com/acme/widget":       "acme/widget",
		"git@github.com:acme/widget.git":       "acme/widget",
		"ssh://git@github.com/acme/widget.git": "acme/widget",
		"acme/widget":                          "acme/widget",
	}
	for in, want := range cases {
		got, ok := parseRepoFromURL(in)
		if !ok || got != want {
			t.Fatalf("parseRepoFromURL(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	if validRepo("nope") || validRepo("a/b/c") || validRepo("/x") {
		t.Fatalf("validRepo accepted an invalid form")
	}
}

// TestGithubParseIssueRef pins issue-number extraction from URLs.
func TestGithubParseIssueRef(t *testing.T) {
	owner, num, ok := parseIssueRef("https://github.com/acme/widget/issues/123")
	if !ok || owner != "acme/widget" || num != 123 {
		t.Fatalf("parseIssueRef html = %q,%d,%v", owner, num, ok)
	}
	owner, num, ok = parseIssueRef("https://api.github.com/repos/acme/widget/issues/9")
	if !ok || owner != "acme/widget" || num != 9 {
		t.Fatalf("parseIssueRef api = %q,%d,%v", owner, num, ok)
	}
	if _, _, ok := parseIssueRef("https://github.com/acme/widget/pull/5"); ok {
		t.Fatalf("parseIssueRef should reject a non-issue URL")
	}
}
