package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
	rejectAssignee      bool   // 422 (assignee validation) while an assignee is present
	rejectUnrelated422  bool   // 422 about something other than the assignee
	subIssue422Msg      string // sub-issues POST replies 422 with this message
	rateLimitWrite      bool   // 429 (Retry-After: 0) on the next mutating request
	failCommentCount    int    // number of upcoming comment POSTs to fail (500)
	failCommentFetch    int    // number of upcoming comment GETs to fail (500)
	failClosePatchCount int    // number of upcoming state=closed PATCHes to fail (500)

	// observations
	mutating     int
	commentGets  int // GET .../comments calls
	commentPosts int // successful POST .../comments calls
	requests     []string
	patches      map[int]int // number -> PATCH call count
	subIssues    int
	server       *httptest.Server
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
	t.Setenv("BLEAT_GITHUB_API_BASE", f.server.URL)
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
		if f.rejectUnrelated422 && len(body.Assignees) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, validationErr("title"))
			return
		}
		if f.rejectAssignee && len(body.Assignees) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, validationErr("assignees"))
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
		if f.rejectUnrelated422 && len(body.Assignees) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, validationErr("title"))
			return
		}
		if f.rejectAssignee && len(body.Assignees) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, validationErr("assignees"))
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
			f.commentGets++
			if f.failCommentFetch > 0 {
				f.failCommentFetch--
				writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "boom"})
				return
			}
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
		f.commentPosts++
		writeJSON(w, http.StatusCreated, map[string]any{"id": len(f.comments[num]), "body": body.Body})

	case len(parts) == 6 && parts[5] == "sub_issues" && r.Method == http.MethodPost:
		if f.subIssue422Msg != "" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": f.subIssue422Msg})
			return
		}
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

// validationErr is a GitHub-shaped 422 body naming one invalid field, so tests
// can distinguish an assignee rejection from an unrelated validation failure.
func validationErr(field string) map[string]any {
	return map[string]any{
		"message": "Validation Failed",
		"errors":  []map[string]string{{"resource": "Issue", "field": field, "code": "invalid"}},
	}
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

func decodeEnvelope(t *testing.T, s string) map[string]any {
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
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
	} else {
		if sync.Provider != "github" || sync.Repo != "acme/widget" {
			t.Fatalf("sync identity = %+v, want github/acme/widget", sync)
		}
		if sync.Base == nil || sync.Base["title"] != reloaded.Title {
			t.Fatalf("sync base snapshot = %+v", sync.Base)
		}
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["dry_run"] != true || rep["would_create"] != float64(2) {
		t.Fatalf("dry-run census = %v", rep)
	}
}

// TestGithubDryRunApplyParity: the dry-run census equals what apply does on the
// same server state — the core preview-vs-apply standard.
func TestGithubDryRunApplyParity(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "note", Author: "tester", CreatedAt: store.NewT(time.Now())}}
	})
	seedGH(t, st, "bt-b", "B", nil)
	seedGH(t, st, "bt-c", "C", nil)

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d", code)
	}
	census := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))

	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))

	for _, pair := range [][2]string{{"would_create", "created"}, {"would_update", "updated"}, {"would_skip", "skipped"}, {"would_comment", "comments_created"}} {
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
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
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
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

	c := newGHClient("tok", srv.URL)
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

// TestGithubAPIRowPinned pins the docs/API.md row for the new verb, including
// the envelope literals (repo_source + comments) so the doc cannot drift from
// what the command emits.
func TestGithubAPIRowPinned(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "API.md"))
	if err != nil {
		t.Fatalf("read API.md: %v", err)
	}
	doc := string(b)
	for _, want := range []string{"github push", "--dry-run", "--repo", `"repo_source"`, `"comments"`, "no --repo given"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("API.md github push row missing %q", want)
		}
	}
}

// TestGithubEnvelopeKeysDocumented verifies every key the dry-run/apply
// envelopes actually emit is named in the API.md github push row.
func TestGithubEnvelopeKeysDocumented(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "note", Author: "tester", CreatedAt: store.NewT(time.Now())}}
	})

	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "API.md"))
	if err != nil {
		t.Fatalf("read API.md: %v", err)
	}
	doc := string(b)

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	dry := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	requireKeysDocumented(t, doc, dry)
	acts, _ := dry["actions"].([]any)
	if len(acts) == 0 {
		t.Fatalf("dry-run emitted no actions: %v", dry)
	}
	requireKeysDocumented(t, doc, acts[0].(map[string]any))

	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	apply := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	requireKeysDocumented(t, doc, apply)
	res, _ := apply["results"].([]any)
	if len(res) == 0 {
		t.Fatalf("apply emitted no results: %v", apply)
	}
	requireKeysDocumented(t, doc, res[0].(map[string]any))
}

func requireKeysDocumented(t *testing.T, doc string, m map[string]any) {
	t.Helper()
	section := githubPushDocSection(t, doc)
	for k := range m {
		if !strings.Contains(section, `"`+k+`"`) {
			t.Fatalf("emitted key %q not documented in the github push row", k)
		}
	}
}

// githubPushDocSection returns the API.md github push table row plus its details
// paragraph, so a key check cannot accidentally match an unrelated verb's row.
func githubPushDocSection(t *testing.T, doc string) string {
	t.Helper()
	start := strings.Index(doc, "`github push [--dry-run]")
	if start < 0 {
		t.Fatalf("API.md missing the github push row")
	}
	end := strings.Index(doc[start:], "\nNot initialized:")
	if end < 0 {
		t.Fatalf("API.md missing the section terminator after the github push row")
	}
	return doc[start : start+end]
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
	if _, ok := normalizeRepo("nope"); ok {
		t.Fatalf("normalizeRepo accepted %q", "nope")
	}
	if _, ok := normalizeRepo("a/b/c"); ok {
		t.Fatalf("normalizeRepo accepted %q", "a/b/c")
	}
	if _, ok := normalizeRepo("/x"); ok {
		t.Fatalf("normalizeRepo accepted %q", "/x")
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
	if _, _, ok := parseIssueRef("https://gitlab.com/acme/widget/issues/5"); ok {
		t.Fatalf("parseIssueRef should reject a foreign host")
	}
}

// --- polish round: narrowed 422 classification -----------------------------

// TestGithubSubIssue422OnlyDedupIsSuccess: the "already a sub-issue" 422 is a
// no-op success (no warning); any OTHER 422 on the sub-issue link is a warning.
func TestGithubSubIssue422OnlyDedupIsSuccess(t *testing.T) {
	cases := []struct {
		name        string
		msg         string
		wantWarning bool
	}{
		{"already-linked", "Validation Failed: already a sub-issue", false},
		{"already-linked-phrase", "This issue is already linked as a sub-issue", false},
		{"already-exists", "Validation Failed: already_exists", false},
		{"max-sub-issues", "Validation Failed: already at the maximum number of sub-issues", true},
		{"unrelated", "Validation Failed", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeGH(t)
			f.subIssue422Msg = tc.msg
			e, st, _ := ghEnv(t)
			seedGH(t, st, "bt-parent", "Parent", nil)
			seedGH(t, st, "bt-child", "Child", func(i *store.Issue) {
				i.AddDependency(store.Dependency{DependsOnID: "bt-parent", Type: store.DepParent, CreatedAt: store.NewT(time.Now())})
			})
			if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
				t.Fatalf("push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
			}
			rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
			warns, _ := rep["warnings"].([]any)
			gotWarning := false
			for _, w := range warns {
				if strings.Contains(fmt.Sprint(w), "sub-issue link under") {
					gotWarning = true
				}
			}
			if gotWarning != tc.wantWarning {
				t.Fatalf("sub-issue warning = %v, want %v (warnings=%v)", gotWarning, tc.wantWarning, warns)
			}
		})
	}
}

// TestGithubUnrelated422DoesNotDropAssignee: a 422 that is not the assignee
// validation failure must NOT trigger the assignee-drop retry; the write fails.
func TestGithubUnrelated422DoesNotDropAssignee(t *testing.T) {
	f := newFakeGH(t)
	f.rejectUnrelated422 = true
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "Assigned", func(i *store.Issue) { i.Assignee = "valid-user" })

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 1 {
		t.Fatalf("push exit=%d, want 1 (unrelated 422 is a real failure)", code)
	}
	if len(f.issues) != 0 {
		t.Fatalf("server created %d issue(s); the assignee-drop retry must not fire", len(f.issues))
	}
	if !strings.Contains(e.Stderr.(*bytes.Buffer).String(), "creating bt-a") {
		t.Fatalf("stderr should report the create failure: %q", e.Stderr.(*bytes.Buffer).String())
	}
}

// TestGithubNoCommentFetchWhenNoComments: a matched issue with NO local comments
// does not issue a comment GET (the missing set is empty regardless).
func TestGithubNoCommentFetchWhenNoComments(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("second push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["skipped"] != float64(1) {
		t.Fatalf("second push = %v, want skip 1", rep)
	}
	if f.commentGets != 0 {
		t.Fatalf("issued %d comment GET(s) for a comment-less issue, want 0", f.commentGets)
	}
}

// TestGithubCommentFetchFailureDegrades: a transient comment-fetch error on one
// issue plans it as an update (reason notes the failure) with a warning, leaves
// other issues untouched, and lets the push proceed.
func TestGithubCommentFetchFailureDegrades(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", func(i *store.Issue) {
		i.Comments = []store.Comment{{ID: "bt-c1", Text: "hi", Author: "tester", CreatedAt: store.NewT(time.Now())}}
	})
	seedGH(t, st, "bt-b", "B", nil)
	// Establish the mirror (both created, no comment GET yet).
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}

	// A comment added AFTER the mirror exists is the genuinely deferred one: the
	// degraded run below must defer it (fetch failed) and a later run push it once.
	issA, err := st.Load("bt-a")
	if err != nil {
		t.Fatalf("load bt-a: %v", err)
	}
	issA.Comments = append(issA.Comments, store.Comment{ID: "bt-c2", Text: "deferred", Author: "tester", CreatedAt: store.NewT(time.Now())})
	if err := st.Save(issA); err != nil {
		t.Fatalf("save bt-a: %v", err)
	}

	// Dry-run with the comment fetch failing must not abort: bt-a becomes an
	// update, bt-b stays a skip.
	f.failCommentFetch = 1
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	census := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	kinds := actionKinds(t, census)
	if kinds["bt-a"] != "update" {
		t.Fatalf("bt-a action = %q, want update (fetch failed)", kinds["bt-a"])
	}
	if kinds["bt-b"] != "skip" {
		t.Fatalf("bt-b action = %q, want skip (unaffected)", kinds["bt-b"])
	}
	acts, _ := census["actions"].([]any)
	for _, a := range acts {
		m := a.(map[string]any)
		if m["id"] == "bt-a" && m["reason"] != "comment fetch failed" {
			t.Fatalf("bt-a reason = %v, want 'comment fetch failed'", m["reason"])
		}
	}

	// apply proceeds (exit 0): bt-a updated, bt-b skipped, and the warning names
	// the fetch failure.
	postsBefore := f.commentPosts
	f.failCommentFetch = 1
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["updated"] != float64(1) || rep["skipped"] != float64(1) {
		t.Fatalf("apply counts = %v, want updated 1 skipped 1", rep)
	}
	warns, _ := rep["warnings"].([]any)
	found := false
	for _, w := range warns {
		if strings.Contains(fmt.Sprint(w), "could not fetch comments") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing comment-fetch warning: %v", warns)
	}
	// (a) the degraded apply issued NO comment POSTs.
	if f.commentPosts != postsBefore {
		t.Fatalf("degraded apply issued %d comment POST(s), want 0", f.commentPosts-postsBefore)
	}
	// (1) the retry invariant: a degraded update stores an EMPTY hash so the
	// deferred comment is reconciled by a later run, never skipped forever.
	reloaded, err := st.Load("bt-a")
	if err != nil {
		t.Fatalf("load bt-a: %v", err)
	}
	if sync, ok := reloaded.GetSync(); !ok || sync.Hash != "" {
		t.Fatalf("degraded bookmark = %+v ok=%v, want an EMPTY hash (retry invariant)", sync, ok)
	}

	// (b) continuation: with the fetch working again, the deferred comment is
	// pushed EXACTLY ONCE, then a third run skips the issue.
	postsBefore2 := f.commentPosts
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("reconcile push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep2 := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep2["comments_created"] != float64(1) {
		t.Fatalf("reconcile comments_created = %v, want 1", rep2["comments_created"])
	}
	if delta := f.commentPosts - postsBefore2; delta != 1 {
		t.Fatalf("reconcile posted %d comment(s), want exactly 1", delta)
	}

	// Third run: nothing left to do for bt-a.
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("third push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep3 := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep3["updated"] != float64(0) {
		t.Fatalf("third run updated = %v, want 0", rep3["updated"])
	}
	if rk := resultActionKinds(t, rep3); rk["bt-a"] != "skipped" {
		t.Fatalf("third run bt-a action = %q, want skipped", rk["bt-a"])
	}
}

// TestGithubHumanStreams pins the render stream convention: results on stdout,
// warnings on stderr.
func TestGithubHumanStreams(t *testing.T) {
	newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	seedGH(t, st, "bt-empty", " ", nil) // empty title -> planning warning

	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run"); code != 0 {
		t.Fatalf("dry-run exit=%d", code)
	}
	stdout := e.Stdout.(*bytes.Buffer).String()
	stderr := e.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "github push --dry-run") {
		t.Fatalf("dry-run result not on stdout: stdout=%q", stdout)
	}
	if strings.Contains(stdout, "warning:") {
		t.Fatalf("dry-run warnings leaked to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "warning:") {
		t.Fatalf("dry-run warning not on stderr: stderr=%q", stderr)
	}
	if strings.Contains(stderr, "would create") {
		t.Fatalf("dry-run result leaked to stderr: %q", stderr)
	}

	e.Stdout.(*bytes.Buffer).Reset()
	e.Stderr.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget"); code != 0 {
		t.Fatalf("apply exit=%d", code)
	}
	stdout = e.Stdout.(*bytes.Buffer).String()
	stderr = e.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "github push →") {
		t.Fatalf("apply result not on stdout: %q", stdout)
	}
	if strings.Contains(stdout, "warning:") {
		t.Fatalf("apply warnings leaked to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "warning:") {
		t.Fatalf("apply warning not on stderr: %q", stderr)
	}
}

// --- polish round: repo resolution -----------------------------------------

// gitRun runs one git command in dir, failing the test on error.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

// initRepoWithRemote creates a fresh git repo with an optional origin remote.
func initRepoWithRemote(t *testing.T, remote string) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	if remote != "" {
		gitRun(t, dir, "remote", "add", "origin", remote)
	}
	return dir
}

// TestGithubResolveRepo covers the store-root/cwd precedence, repo_source
// values, .git tolerance, and the no-remote error, against real git repos.
func TestGithubResolveRepo(t *testing.T) {
	storeRoot := initRepoWithRemote(t, "https://github.com/store/root.git")
	storeDir := filepath.Join(storeRoot, ".issues")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatalf("mkdir .issues: %v", err)
	}
	cwd := initRepoWithRemote(t, "git@github.com:work/dir.git")

	repo, source, err := resolveGitHubRepo("", storeDir, cwd)
	if err != nil || repo != "store/root" || source != "git remote (store root)" {
		t.Fatalf("store-root precedence: repo=%q source=%q err=%v", repo, source, err)
	}

	// store root without an origin falls through to the working dir.
	noRemote := initRepoWithRemote(t, "")
	noRemoteStore := filepath.Join(noRemote, ".issues")
	if err := os.MkdirAll(noRemoteStore, 0o755); err != nil {
		t.Fatalf("mkdir .issues: %v", err)
	}
	repo, source, err = resolveGitHubRepo("", noRemoteStore, cwd)
	if err != nil || repo != "work/dir" || source != "git remote (working dir)" {
		t.Fatalf("cwd fallback: repo=%q source=%q err=%v", repo, source, err)
	}

	// an explicit --repo wins and a trailing .git is normalized away.
	repo, source, err = resolveGitHubRepo("acme/widget.git", storeDir, cwd)
	if err != nil || repo != "acme/widget" || source != "flag --repo" {
		t.Fatalf("flag precedence: repo=%q source=%q err=%v", repo, source, err)
	}

	// no remote anywhere is an error.
	repo, source, err = resolveGitHubRepo("", noRemoteStore, noRemote)
	if err == nil || repo != "" || source != "" {
		t.Fatalf("no-remote: repo=%q source=%q err=%v (want error)", repo, source, err)
	}
}

// TestGithubNoRemoteExitsOne: with no --repo and no git origin anywhere, the
// push exits 1 (not a usage error) with the documented message.
func TestGithubNoRemoteExitsOne(t *testing.T) {
	newFakeGH(t) // provides token + API base
	root := initRepoWithRemote(t, "")
	st, err := store.Init(filepath.Join(root, ".issues"), "bt")
	if err != nil {
		t.Fatalf("init store: %v", err)
	}
	e := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Cwd: root, Actor: "tester", Store: st}
	if code := driveGH(t, e, "push"); code != 1 {
		t.Fatalf("no-remote exit = %d, want 1", code)
	}
	if !strings.Contains(e.Stderr.(*bytes.Buffer).String(), "no --repo given") {
		t.Fatalf("stderr should name the missing repo: %q", e.Stderr.(*bytes.Buffer).String())
	}
}

// TestGithubNormalizeRepo: owner/name.git normalizes to owner/name.
func TestGithubNormalizeRepo(t *testing.T) {
	if r, ok := normalizeRepo("owner/name"); !ok || r != "owner/name" {
		t.Fatalf("normalizeRepo(owner/name) = %q,%v", r, ok)
	}
	if r, ok := normalizeRepo("owner/name.git"); !ok || r != "owner/name" {
		t.Fatalf("normalizeRepo(owner/name.git) = %q,%v want owner/name", r, ok)
	}
	if _, ok := normalizeRepo("owner/.git"); ok {
		t.Fatalf("normalizeRepo accepted owner/.git (empty name)")
	}
}

// TestGithubCommentParityUpdatePath pins preview-vs-apply parity on the UPDATE
// path when a comment is added to an already-mirrored issue, and proves a
// degraded (fetch-failed) dry-run never inflates would_comment.
func TestGithubCommentParityUpdatePath(t *testing.T) {
	f := newFakeGH(t)
	e, st, _ := ghEnv(t)
	seedGH(t, st, "bt-a", "A", nil)
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("first push exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	iss, err := st.Load("bt-a")
	if err != nil {
		t.Fatalf("load bt-a: %v", err)
	}
	iss.Comments = append(iss.Comments, store.Comment{ID: "bt-c1", Text: "later", Author: "tester", CreatedAt: store.NewT(time.Now())})
	if err := st.Save(iss); err != nil {
		t.Fatalf("save bt-a: %v", err)
	}

	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	census := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if census["would_update"] != float64(1) || census["would_comment"] != float64(1) {
		t.Fatalf("update-path dry-run = %v, want would_update=1 would_comment=1", census)
	}

	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--json"); code != 0 {
		t.Fatalf("apply exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	rep := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if rep["updated"] != float64(1) || rep["comments_created"] != float64(1) {
		t.Fatalf("update-path apply = %v, want updated=1 comments_created=1", rep)
	}
	if census["would_comment"] != rep["comments_created"] {
		t.Fatalf("parity drift: would_comment=%v vs comments_created=%v", census["would_comment"], rep["comments_created"])
	}

	// A degraded fetch must NOT inflate would_comment: the missing set is unknown,
	// so the pending-comment count is 0, not the deferred total.
	iss2, err := st.Load("bt-a")
	if err != nil {
		t.Fatalf("reload bt-a: %v", err)
	}
	iss2.Comments = append(iss2.Comments, store.Comment{ID: "bt-c2", Text: "deferred", Author: "tester", CreatedAt: store.NewT(time.Now())})
	if err := st.Save(iss2); err != nil {
		t.Fatalf("save bt-a: %v", err)
	}
	f.failCommentFetch = 1
	e.Stdout.(*bytes.Buffer).Reset()
	if code := driveGH(t, e, "push", "--repo", "acme/widget", "--dry-run", "--json"); code != 0 {
		t.Fatalf("degraded dry-run exit=%d stderr=%s", code, e.Stderr.(*bytes.Buffer).String())
	}
	dc := decodeEnvelope(t, strings.TrimSpace(e.Stdout.(*bytes.Buffer).String()))
	if dc["would_update"] != float64(1) {
		t.Fatalf("degraded dry-run would_update = %v, want 1", dc["would_update"])
	}
	if dc["would_comment"] != float64(0) {
		t.Fatalf("degraded dry-run would_comment = %v, want 0 (deferred fetch must not inflate)", dc["would_comment"])
	}
}
