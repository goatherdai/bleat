// Package remotesync is the facade-first GitHub/remote sync engine (M7,
// docs/DESIGN.md "GitHub sync — M7 two-way pull"). The push plan/apply logic
// that once lived in internal/cli lives here so the CLI, the MCP server and
// an embedded consumer (yaah) all share ONE implementation; the CLI keeps
// only flags, repo resolution, envelope rendering and the commit call.
//
// The package is split in two halves:
//
//   - the backend-neutral PORT: the Remote interface, the neutral
//     RemoteIssue/RemoteComment/Payload types, the neutral error kinds, and
//     the plan/apply policies (identity matching, create-missing comment
//     dedup, and — from M7/2 — the field-level 3-way merge). Nothing here
//     assumes GitHub: another backend (or a test fake) implements Remote and
//     the same policy runs.
//   - the GitHub ADAPTER: ghClient (stdlib-only REST, auth, rate-limit,
//     pagination) wrapped in GitHubRemote, plus the GitHub-specific URL
//     shapes (parseIssueRef, ParseRef). All GitHub assumptions stay here.
//
// The facade re-exports this package's surface (aliases + Store methods), so
// embedders get sync in-process; the facade stays stdlib-only because this
// package is stdlib-only (net/http).
package remotesync

import (
	"context"
	"errors"
	"fmt"
)

// RemoteIssue is the backend-neutral view of one issue on a remote tracker.
// Push reads ID (sub-issue linking), Number, URL and Body (marker scan);
// pull additionally reads Title, State, Labels, Assignees and Locked for the
// 3-way merge, plus Author/CreatedAt/ClosedAt (adoption keeps remote facts)
// and CommentCount (a zero count lets the planner skip the comment fetch).
// IsPullRequest excludes issues-list entries that are really pull requests.
type RemoteIssue struct {
	ID            int
	Number        int
	URL           string // canonical html url, e.g. https://github.com/o/n/issues/1
	Title         string
	Body          string
	State         string // "open" | "closed"
	Labels        []string
	Assignees     []string
	Locked        bool
	IsPullRequest bool
	Author        string // creator login (adoption's created_by)
	CreatedAt     string // RFC3339 (adoption's created_at)
	ClosedAt      string // RFC3339, empty while open (adoption's closed_at)
	CommentCount  int    // backend-reported comment count; 0 skips the fetch
}

// RemoteComment is one comment on a remote issue. Pull maps Author (login)
// onto the bleat comment author and CreatedAt (RFC3339) onto the timestamp;
// ID is the backend-stable comment id recorded in metadata.sync.pulled so a
// pulled comment is never adopted twice and never re-posted by push.
type RemoteComment struct {
	ID        string
	Body      string
	Author    string
	CreatedAt string
}

// Payload is the exact content a push mirrors for one issue. Its fields are
// the input to the resume hash, so the hash covers everything a re-push of
// the CONTENT could change. Comments are handled separately (the
// missing-comment set is folded into the skip decision by PlanPush).
type Payload struct {
	Title    string
	Body     string
	Labels   []string
	State    string // "open" | "closed"
	Assignee string
}

// Remote is the backend-neutral port the plan/apply policies run against:
// list issues and comments, create/update an issue, add a comment, and link
// a sub-issue. One implementation exists today (GitHubRemote); Fake backs the
// tests. A backend that cannot express an operation returns an error, never
// a silent no-op.
type Remote interface {
	// List returns every issue in repo (all states, paginated by the
	// adapter), excluding entries the backend flags as pull requests.
	List(ctx context.Context, repo string) ([]*RemoteIssue, error)
	// ListComments returns every comment on one remote issue.
	ListComments(ctx context.Context, repo string, number int) ([]*RemoteComment, error)
	// Create makes a new remote issue and returns the created view.
	Create(ctx context.Context, repo string, p Payload) (*RemoteIssue, error)
	// Update edits an existing remote issue and returns the updated view.
	Update(ctx context.Context, repo string, number int, p Payload) (*RemoteIssue, error)
	// CreateComment posts one comment body on a remote issue.
	CreateComment(ctx context.Context, repo string, number int, body string) error
	// AddSubIssue links childID (the child's backend-stable id) under
	// parentNumber. Idempotence is the caller's concern: AlreadyLinked
	// errors are treated as success by the apply policy.
	AddSubIssue(ctx context.Context, repo string, parentNumber, childID int) error
	// ParseRef validates a canonical issue URL for THIS backend and extracts
	// repo (owner/name form) and the issue number. ok is false for any URL
	// this backend does not own, so a foreign-repo or foreign-provider
	// external_ref is never trusted for identity (M7 schema validation).
	ParseRef(ref string) (repo string, number int, ok bool)
}

// ErrorKind is the backend-neutral classification of a remote error the sync
// policy reacts to. Everything else is an unclassified failure.
type ErrorKind string

const (
	// KindInvalidAssignee: the payload's assignee was rejected by the
	// backend (e.g. not a valid user). The apply policy retries once
	// without the assignee and warns.
	KindInvalidAssignee ErrorKind = "invalid_assignee"
	// KindAlreadyLinked: a sub-issue link failed only because the child is
	// already a sub-issue. The apply policy treats it as a no-op success.
	KindAlreadyLinked ErrorKind = "already_linked"
)

// Error is a remote error carrying its backend-neutral classification.
// Adapters wrap backend-specific failures in it; policies match on Kind.
type Error struct {
	Kind ErrorKind
	Err  error
}

func (e *Error) Error() string {
	if e.Kind != "" {
		return fmt.Sprintf("%s: %v", e.Kind, e.Err)
	}
	return e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// errorKind extracts the classification from a remote error (nil-safe).
func errorKind(err error) ErrorKind {
	var re *Error
	if errors.As(err, &re) {
		return re.Kind
	}
	return ""
}
