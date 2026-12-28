package bleat_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/bleat"
)

// testRemote is an embedder-side Remote implementation over the PUBLIC
// facade types only — proving the port is implementable without reaching
// into internal/ (the same shape yaah's tests would take).
type testRemote struct {
	repo     string
	issues   []*bleat.RemoteIssue
	comments map[int][]*bleat.RemoteComment
	nextNum  int
	nextID   int

	creates int
	updates int
}

func newTestRemote(repo string) *testRemote {
	return &testRemote{repo: repo, comments: map[int][]*bleat.RemoteComment{}, nextNum: 1, nextID: 100}
}

func (r *testRemote) List(ctx context.Context, repo string) ([]*bleat.RemoteIssue, error) {
	return r.issues, nil
}

func (r *testRemote) ListComments(ctx context.Context, repo string, number int) ([]*bleat.RemoteComment, error) {
	return r.comments[number], nil
}

func (r *testRemote) Create(ctx context.Context, repo string, p bleat.Payload) (*bleat.RemoteIssue, error) {
	iss := &bleat.RemoteIssue{
		ID: r.nextID, Number: r.nextNum, URL: fmt.Sprintf("https://remote.test/%s/issues/%d", repo, r.nextNum),
		Title: p.Title, Body: p.Body, State: "open", Labels: append([]string(nil), p.Labels...),
	}
	r.nextID++
	r.nextNum++
	r.issues = append(r.issues, iss)
	r.creates++
	return iss, nil
}

func (r *testRemote) Update(ctx context.Context, repo string, number int, p bleat.Payload) (*bleat.RemoteIssue, error) {
	for _, iss := range r.issues {
		if iss.Number == number {
			iss.Title, iss.Body, iss.State = p.Title, p.Body, p.State
			iss.Labels = append([]string(nil), p.Labels...)
			r.updates++
			return iss, nil
		}
	}
	return nil, fmt.Errorf("no issue #%d", number)
}

func (r *testRemote) CreateComment(ctx context.Context, repo string, number int, body string) error {
	r.comments[number] = append(r.comments[number], &bleat.RemoteComment{Body: body, Author: "tester", CreatedAt: "2026-01-01T00:00:00Z"})
	return nil
}

func (r *testRemote) AddSubIssue(ctx context.Context, repo string, parentNumber, childID int) error {
	return nil
}

func (r *testRemote) ParseRef(ref string) (string, int, bool) {
	const prefix = "https://remote.test/"
	s := strings.TrimSpace(ref)
	if !strings.HasPrefix(s, prefix) {
		return "", 0, false
	}
	parts := strings.Split(strings.TrimPrefix(s, prefix), "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", 0, false
	}
	var n int
	if _, err := fmt.Sscanf(parts[3], "%d", &n); err != nil || n <= 0 {
		return "", 0, false
	}
	return parts[0] + "/" + parts[1], n, true
}

// TestFacadePushSurface: plan + apply run through the facade's public sync
// surface with an embedder-implemented Remote; the bookmark lands in the
// store and a second plan is a pure skip (idempotence at the facade level).
func TestFacadePushSurface(t *testing.T) {
	s := newStore(t)
	now := time.Now()
	id, err := s.NewID("bt")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(&bleat.Issue{ID: id, Title: "facade push", Status: bleat.StatusOpen, Priority: 2, CreatedAt: bleat.NewT(now), UpdatedAt: bleat.NewT(now)}); err != nil {
		t.Fatal(err)
	}

	rem := newTestRemote("acme/widget")
	ctx := context.Background()

	plan, err := s.PlanPush(ctx, rem, "acme/widget")
	if err != nil {
		t.Fatalf("PlanPush: %v", err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Kind != bleat.ActionCreate {
		t.Fatalf("plan = %+v", plan.Actions)
	}
	// Plan is the dry-run: nothing on the remote, nothing in the store's
	// bookmark, yet.
	if rem.creates != 0 {
		t.Fatalf("PlanPush wrote to the remote")
	}
	if _, err := s.ApplyPush(ctx, rem, plan); err != nil {
		t.Fatalf("ApplyPush: %v", err)
	}
	if rem.creates != 1 {
		t.Fatalf("creates = %d", rem.creates)
	}
	saved, err := s.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ExternalRef == "" {
		t.Fatalf("external_ref not saved")
	}
	sy, ok := saved.GetSync()
	if !ok || sy.Provider != "github" || sy.Repo != "acme/widget" || sy.Hash == "" || sy.Base == nil {
		t.Fatalf("sync bookmark = %+v ok=%v", sy, ok)
	}

	// Second plan over the reconciled state: pure skip.
	plan2, err := s.PlanPush(ctx, rem, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	if plan2.Actions[0].Kind != bleat.ActionSkip {
		t.Fatalf("second plan = %+v, want skip", plan2.Actions)
	}
}
