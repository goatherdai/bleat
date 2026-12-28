package remotesync

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Fake is an in-memory Remote for tests: it implements the whole port without
// any network, records every call, and exposes knobs for the failure modes
// the apply policy reacts to. The URL shape it serves is
// https://remote.test/<owner>/<name>/issues/<n>; ParseRef recognizes exactly
// that shape, so identity matching runs the same code path as a real backend.
type Fake struct {
	Repo string // the repo this fake serves; other repos list empty

	mu         sync.Mutex
	issues     map[int]*RemoteIssue // by number
	comments   map[int][]*RemoteComment
	nextNumber int
	nextID     int

	// knobs (set before a call; consumed where noted)
	RejectAssignees bool // Create/Update with an assignee fails as KindInvalidAssignee
	AlreadyLinked   bool // AddSubIssue fails as KindAlreadyLinked
	FailCommentPost int  // upcoming CreateComment calls to fail
	FailCommentList int  // upcoming ListComments calls to fail
	FailUpdate      int  // upcoming Update calls to fail
	FailCreate      int  // upcoming Create calls to fail

	// observations
	Creates       int
	Updates       int
	CommentPosts  int
	SubIssueLinks int
	Requests      []string
}

// NewFake builds a fake serving repo.
func NewFake(repo string) *Fake {
	return &Fake{
		Repo:       repo,
		issues:     map[int]*RemoteIssue{},
		comments:   map[int][]*RemoteComment{},
		nextNumber: 1, // GitHub numbers issues from 1
		nextID:     1000,
	}
}

// assertRemote conformance at compile time.
var _ Remote = (*Fake)(nil)

// AddIssue seeds one remote issue (a deep copy; the caller keeps its own).
func (f *Fake) AddIssue(number int, title, body, state string) *RemoteIssue {
	return f.AddIssueFull(number, title, body, state, nil)
}

// AddIssueFull seeds a remote issue with the pull-relevant extras (author,
// timestamps, comment count, assignees, labels).
func (f *Fake) AddIssueFull(number int, title, body, state string, mutate func(*RemoteIssue)) *RemoteIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss := &RemoteIssue{
		ID:        f.nextID,
		Number:    number,
		URL:       f.fakeURL(number),
		Title:     title,
		Body:      body,
		State:     state,
		Labels:    []string{},
		CreatedAt: "2026-01-01T00:00:00Z",
	}
	if state == "closed" {
		iss.ClosedAt = "2026-01-02T00:00:00Z"
	}
	if mutate != nil {
		mutate(iss)
	}
	f.nextID++
	if number >= f.nextNumber {
		f.nextNumber = number + 1
	}
	f.issues[number] = iss
	// Keep the reported count in sync with seeded comments.
	iss.CommentCount = len(f.comments[number])
	return iss.Clone()
}

// AddComment seeds one remote comment on an issue (backend id minted in order).
func (f *Fake) AddComment(number int, body, author, createdAt string) *RemoteComment {
	f.mu.Lock()
	defer f.mu.Unlock()
	rc := &RemoteComment{
		ID:        strconv.Itoa(len(f.comments[number]) + 1 + 10000*number),
		Body:      body,
		Author:    author,
		CreatedAt: createdAt,
	}
	f.comments[number] = append(f.comments[number], rc)
	if iss, ok := f.issues[number]; ok {
		iss.CommentCount = len(f.comments[number])
	}
	return rc
}

// Issue returns a copy of one seeded issue (for assertions after a run).
func (f *Fake) Issue(number int) (RemoteIssue, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	iss, ok := f.issues[number]
	if !ok {
		return RemoteIssue{}, false
	}
	return *iss.Clone(), true
}

// Comments returns copies of one issue's remote comments.
func (f *Fake) Comments(number int) []RemoteComment {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]RemoteComment, 0, len(f.comments[number]))
	for _, c := range f.comments[number] {
		out = append(out, *c)
	}
	return out
}

func (f *Fake) fakeURL(number int) string {
	return fmt.Sprintf("https://remote.test/%s/issues/%d", f.Repo, number)
}

func (f *Fake) record(format string, args ...any) {
	f.Requests = append(f.Requests, fmt.Sprintf(format, args...))
}

// List returns every issue (copies) for the served repo.
func (f *Fake) List(ctx context.Context, repo string) ([]*RemoteIssue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list %s", repo)
	if repo != f.Repo {
		return nil, nil
	}
	out := make([]*RemoteIssue, 0, len(f.issues))
	for _, iss := range f.issues {
		out = append(out, iss.Clone())
	}
	return out, nil
}

// ListComments returns every comment on one issue.
func (f *Fake) ListComments(ctx context.Context, repo string, number int) ([]*RemoteComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list-comments %s#%d", repo, number)
	if f.FailCommentList > 0 {
		f.FailCommentList--
		return nil, fmt.Errorf("fake: comment list failure for #%d", number)
	}
	out := make([]*RemoteComment, 0, len(f.comments[number]))
	for _, c := range f.comments[number] {
		cc := *c
		out = append(out, &cc)
	}
	return out, nil
}

// Create makes a new issue with the next number.
func (f *Fake) Create(ctx context.Context, repo string, p Payload) (*RemoteIssue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("create %s %q", repo, p.Title)
	if f.FailCreate > 0 {
		f.FailCreate--
		return nil, fmt.Errorf("fake: create failure")
	}
	if p.Assignee != "" && f.RejectAssignees {
		return nil, &Error{Kind: KindInvalidAssignee, Err: fmt.Errorf("fake: %q is not a valid user", p.Assignee)}
	}
	number := f.nextNumber
	f.nextNumber++
	iss := &RemoteIssue{
		ID:        f.nextID,
		Number:    number,
		URL:       f.fakeURL(number),
		Title:     p.Title,
		Body:      p.Body,
		State:     "open", // mirrors GitHub: create is always open
		Labels:    append([]string(nil), p.Labels...),
		Assignees: assignees(p),
	}
	f.nextID++
	f.issues[number] = iss
	f.Creates++
	return iss.Clone(), nil
}

// Update edits an existing issue (no-op state preserve on missing issue → error).
func (f *Fake) Update(ctx context.Context, repo string, number int, p Payload) (*RemoteIssue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("update %s#%d", repo, number)
	if f.FailUpdate > 0 {
		f.FailUpdate--
		return nil, fmt.Errorf("fake: update failure for #%d", number)
	}
	iss, ok := f.issues[number]
	if !ok {
		return nil, fmt.Errorf("fake: no issue #%d in %s", number, repo)
	}
	if p.Assignee != "" && f.RejectAssignees {
		return nil, &Error{Kind: KindInvalidAssignee, Err: fmt.Errorf("fake: %q is not a valid user", p.Assignee)}
	}
	iss.Title = p.Title
	iss.Body = p.Body
	iss.State = p.State
	iss.Labels = append([]string(nil), p.Labels...)
	iss.Assignees = assignees(p)
	f.Updates++
	return iss.Clone(), nil
}

// CreateComment posts one comment body.
func (f *Fake) CreateComment(ctx context.Context, repo string, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("comment %s#%d", repo, number)
	if f.FailCommentPost > 0 {
		f.FailCommentPost--
		return fmt.Errorf("fake: comment post failure for #%d", number)
	}
	rc := &RemoteComment{ID: strconv.Itoa(100000 + f.CommentPosts), Body: body, Author: "fake-user", CreatedAt: "2026-01-01T00:00:00Z"}
	f.comments[number] = append(f.comments[number], rc)
	if iss, ok := f.issues[number]; ok {
		iss.CommentCount = len(f.comments[number])
	}
	f.CommentPosts++
	return nil
}

// AddSubIssue links childID under parentNumber.
func (f *Fake) AddSubIssue(ctx context.Context, repo string, parentNumber, childID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("sub-issue %s#%d<-%d", repo, parentNumber, childID)
	if f.AlreadyLinked {
		return &Error{Kind: KindAlreadyLinked, Err: fmt.Errorf("fake: #%d already a sub-issue", childID)}
	}
	f.SubIssueLinks++
	return nil
}

// ParseRef recognizes the fake's own URL shape.
func (f *Fake) ParseRef(ref string) (string, int, bool) {
	const prefix = "https://remote.test/"
	s := strings.TrimSpace(ref)
	if !strings.HasPrefix(s, prefix) {
		return "", 0, false
	}
	path := strings.TrimRight(strings.TrimSuffix(strings.TrimPrefix(s, prefix), ".git"), "/")
	parts := strings.Split(path, "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", 0, false
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil || n <= 0 || parts[0] == "" || parts[1] == "" {
		return "", 0, false
	}
	return parts[0] + "/" + parts[1], n, true
}

// assignees maps a payload's single assignee onto the remote multi-assignee
// field (the documented lossy inverse: one bleat assignee = one entry).
func assignees(p Payload) []string {
	if strings.TrimSpace(p.Assignee) == "" {
		return []string{}
	}
	return []string{p.Assignee}
}

// Clone deep-copies one RemoteIssue.
func (r *RemoteIssue) Clone() *RemoteIssue {
	c := *r
	c.Labels = append([]string(nil), r.Labels...)
	c.Assignees = append([]string(nil), r.Assignees...)
	return &c
}
