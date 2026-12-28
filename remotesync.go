package bleat

import (
	"context"

	"github.com/goatherdai/bleat/internal/remotesync"
)

// Remote sync surface (M7, docs/DESIGN.md "GitHub sync — M7 two-way pull").
//
// The sync ENGINE lives in internal/remotesync behind a backend-neutral port;
// this file is its facade exposure, so the CLI, the MCP server and embedded
// consumers (yaah) share ONE implementation. The aliases promote the port's
// types as the permanent additive-only public contract; the Store methods run
// the engine under the facade lock. Everything here is stdlib-only (the
// GitHub adapter is raw net/http; no SDK anywhere).
type (
	// Remote is the backend-neutral port: list issues/comments, create or
	// update an issue, add a comment, link a sub-issue, validate a ref.
	Remote = remotesync.Remote
	// RemoteIssue is the neutral view of one remote issue.
	RemoteIssue = remotesync.RemoteIssue
	// RemoteComment is one remote comment (author + created_at for pull).
	RemoteComment = remotesync.RemoteComment
	// Payload is the exact content a push mirrors for one issue.
	Payload = remotesync.Payload
	// PushPlan is a computed push: one action per issue plus warnings.
	PushPlan = remotesync.PushPlan
	// PushAction is the planner's decision for one issue.
	PushAction = remotesync.PushAction
	// PushComment is one comment body ready to post, marker appended.
	PushComment = remotesync.PushComment
	// PushReport is the outcome of an applied push.
	PushReport = remotesync.PushReport
	// PushResult is one issue's outcome in a push report.
	PushResult = remotesync.PushResult
	// GitHubRemote is the GitHub adapter for Remote.
	GitHubRemote = remotesync.GitHubRemote
)

// Remote error kinds the sync policy reacts to (backend-neutral).
const (
	KindInvalidAssignee = remotesync.KindInvalidAssignee
	KindAlreadyLinked   = remotesync.KindAlreadyLinked
)

// Planner action kinds (the PushAction.Kind vocabulary).
const (
	ActionCreate = remotesync.ActionCreate
	ActionUpdate = remotesync.ActionUpdate
	ActionSkip   = remotesync.ActionSkip
)

// NewGitHubRemote builds the GitHub adapter for token against baseURL; an
// empty baseURL means the public api.github.com.
func NewGitHubRemote(token, baseURL string) *GitHubRemote {
	return remotesync.NewGitHubRemote(token, baseURL)
}

// PlanPush computes the push plan for every issue against rem: what would be
// created, updated or skipped and why, including the comment set each action
// would post. It writes NOTHING — neither the store nor the remote — so it is
// the dry-run report and the apply input in one (preview-vs-apply parity).
//
// Plan → apply is ONE logical session: apply trusts the plan's payloads. An
// embedder must not interleave store writes between the two calls.
func (s *Store) PlanPush(ctx context.Context, rem Remote, repo string) (*PushPlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return remotesync.PlanPush(ctx, s.s, rem, repo)
}

// ApplyPush executes a plan against the remote and saves the mirror
// bookmarks (external_ref + metadata.sync) into the store. It runs under the
// facade write lock, so it is atomic with respect to other facade
// operations. The commit of those writes (nested mode: inside the issues
// repo) stays the CALLER's choice — the CLI commits once per verb, an
// embedder under bleat.Commit/Store helpers.
func (s *Store) ApplyPush(ctx context.Context, rem Remote, plan *PushPlan) (*PushReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remotesync.ApplyPush(ctx, s.s, rem, plan)
}

// Pull surface (M7/2–M7/3): the aliases and methods for two-way
// reconciliation. PlanPull is the dry-run artifact AND the apply input;
// ApplyPull writes the store only (no network) and aborts atomically on any
// conflict.
type (
	// PullPlan is a computed pull: one action per remote issue plus the
	// flattened conflicts and warnings.
	PullPlan = remotesync.PullPlan
	// PullAction is the planner's decision for one remote issue.
	PullAction = remotesync.PullAction
	// PullComment is one remote comment the plan adopts into bleat.
	PullComment = remotesync.PullComment
	// PullReport is the outcome of an applied pull.
	PullReport = remotesync.PullReport
	// PullResult is one issue's outcome in a pull report.
	PullResult = remotesync.PullResult
	// FieldConflict is one field changed on both sides since the base.
	FieldConflict = remotesync.FieldConflict
	// ConflictError is the atomic-abort signal: nothing was written.
	ConflictError = remotesync.ConflictError
)

// Pull action kinds.
const (
	PullCreate = remotesync.PullCreate // adopt a remote-only issue into bleat
	PullUpdate = remotesync.PullUpdate // merge remote changes into a local issue
	PullSkip   = remotesync.PullSkip
)

// PlanPull computes the two-way reconciliation against rem for repo: what
// would be adopted, merged or skipped and why, the comments it would adopt,
// and the per-field conflicts that would force an atomic abort. It writes
// NOTHING — not the store, not the remote — so it is the dry-run report and
// the apply input in one. Plan → apply is one logical session.
func (s *Store) PlanPull(ctx context.Context, rem Remote, repo string) (*PullPlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return remotesync.PlanPull(ctx, s.s, rem, repo)
}

// ApplyPull executes a pull plan against the store (no network: the plan
// carries every remote fact). ATOMIC ON CONFLICT: a plan with conflicts
// writes nothing and returns *ConflictError. Bookkeeping
// (metadata.sync hash/base/pulled) advances only with the issue's own save.
// It runs under the facade write lock; the commit of the writes stays the
// caller's choice.
func (s *Store) ApplyPull(ctx context.Context, plan *PullPlan) (*PullReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remotesync.ApplyPull(ctx, s.s, plan)
}
