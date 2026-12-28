package remotesync

import (
	"context"
	"fmt"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// ApplyPush executes a plan against the remote, writing the mirror bookmarks
// into the store. It re-reads the store from disk, so bookmarks saved by an
// earlier action in the same run (and any prior state) are visible to the
// sub-issue linking pass. Callers treat the plan as current: plan → apply is
// one logical session (the CLI runs it single-shot; embedders must not interleave
// store writes between the two).
//
// The metadata.sync bookmark is advanced ONLY after every sub-write for an
// issue is confirmed: the close PATCH (for closed creates) and all comment
// POSTs. If any sub-write fails, the issue is saved with an EMPTY hash so the
// next run recomputes it as changed and retries the missing writes — partial
// success is never recorded as fully applied.
func ApplyPush(ctx context.Context, st *store.Store, rem Remote, plan *PushPlan) (*PushReport, error) {
	ix, err := st.Index()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*store.Issue, len(ix.Issues))
	for _, i := range ix.Issues {
		byID[i.ID] = i
	}
	return applyPush(ctx, ix, byID, st, rem, plan)
}

// applyPush runs the plan over a caller-supplied index (the CLI reuses its
// own read). byID must share ix.Issues' pointers so saveSync's in-place
// bookmark updates stay visible to the sub-issue pass.
func applyPush(ctx context.Context, ix *store.Index, byID map[string]*store.Issue, st *store.Store, rem Remote, plan *PushPlan) (*PushReport, error) {
	rep := &PushReport{Repo: plan.Repo, RepoSource: plan.RepoSource, Warnings: append([]string{}, plan.Warnings...)}

	for idx := range plan.Actions {
		a := &plan.Actions[idx]
		iss := byID[a.IssueID]
		switch a.Kind {
		case ActionSkip:
			rep.Skipped++
			rep.Results = append(rep.Results, PushResult{ID: a.IssueID, Action: "skipped", RemoteNumber: a.RemoteNumber, RemoteURL: a.RemoteURL})

		case ActionCreate:
			remote, warns, err := createWithFallback(ctx, rem, plan.Repo, a.Payload)
			rep.Warnings = append(rep.Warnings, warns...)
			if err != nil {
				return rep, fmt.Errorf("creating %s: %w (push is resume-safe: re-run `bleat github push`)", a.IssueID, err)
			}
			a.RemoteID = remote.ID
			url := remote.URL
			// GitHub's create endpoint always makes an open issue; a closed
			// local issue needs a follow-up PATCH to mirror its state. Its
			// failure must NOT be recorded as applied.
			closeOK := true
			if a.Payload.State == "closed" {
				if _, w2, err := updateWithFallback(ctx, rem, plan.Repo, remote.Number, a.Payload); err != nil {
					closeOK = false
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: created #%d but could not set closed state: %v (will retry)", a.IssueID, remote.Number, err))
				} else {
					rep.Warnings = append(rep.Warnings, w2...)
				}
			}
			commented, commentsOK := pushComments(ctx, rem, plan.Repo, remote.Number, a.Comments, &rep.Warnings)
			rep.CommentsCreated += commented
			if err := saveSync(st, iss, plan.Repo, url, a.Hash, remote.Number, closeOK && commentsOK); err != nil {
				return rep, err
			}
			rep.Created++
			rep.Results = append(rep.Results, PushResult{ID: a.IssueID, Action: "created", RemoteNumber: remote.Number, RemoteURL: url, CommentsCreated: commented})

		case ActionUpdate:
			remote, warns, err := updateWithFallback(ctx, rem, plan.Repo, a.RemoteNumber, a.Payload)
			rep.Warnings = append(rep.Warnings, warns...)
			if err != nil {
				return rep, fmt.Errorf("updating %s (#%d): %w (push is resume-safe: re-run `bleat github push`)", a.IssueID, a.RemoteNumber, err)
			}
			a.RemoteID = remote.ID
			url := remote.URL
			if url == "" {
				url = a.RemoteURL
			}
			commented, commentsOK := pushComments(ctx, rem, plan.Repo, remote.Number, a.Comments, &rep.Warnings)
			rep.CommentsCreated += commented
			// A degraded update (comment fetch failed) has an UNKNOWN comment
			// set: never record a full hash, or the deferred comments would be
			// skipped forever. An empty hash forces the next run to reconcile
			// via re-fetch.
			if err := saveSync(st, iss, plan.Repo, url, a.Hash, remote.Number, commentsOK && !a.Degraded); err != nil {
				return rep, err
			}
			rep.Updated++
			rep.Results = append(rep.Results, PushResult{ID: a.IssueID, Action: "updated", RemoteNumber: remote.Number, RemoteURL: url, CommentsCreated: commented})
		}
	}

	// Second pass: link parent-child edges as sub-issues now that every
	// mirrored issue has a remote id. This covers skipped issues too — an issue
	// whose parent became mirrored after it was first pushed still gets linked.
	// Best-effort: every failure is a warning, never a push failure.
	for idx := range plan.Actions {
		a := &plan.Actions[idx]
		if a.RemoteID == 0 {
			continue
		}
		iss := byID[a.IssueID]
		for _, d := range iss.Dependencies {
			if d.Type != store.DepParent || d.DependsOnID == iss.ID {
				continue
			}
			parentNum := remoteNumberForSync(ix, d.DependsOnID)
			if parentNum == 0 {
				// Only warn for issues we actually touched this run; a skipped
				// issue with an unmirrored parent would otherwise warn forever.
				if a.Kind != ActionSkip {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: parent %s is not mirrored yet — sub-issue link skipped", iss.ID, d.DependsOnID))
				}
				continue
			}
			if err := rem.AddSubIssue(ctx, plan.Repo, parentNum, a.RemoteID); err != nil {
				// Only the already-linked classification is a no-op success
				// for this idempotent link; every other failure is a warning.
				if errorKind(err) != KindAlreadyLinked {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: sub-issue link under #%d failed: %v", iss.ID, parentNum, err))
				}
			}
		}
	}
	return rep, nil
}

// saveSync persists the mirror bookmark. When fully is false — a close PATCH
// or a comment POST did not succeed — the stored hash is left EMPTY so the
// next run recomputes the issue as changed and retries the missing sub-writes
// instead of skipping it forever. ExternalRef + number are always recorded so
// the remote is still matched (no duplicate create).
func saveSync(st *store.Store, iss *store.Issue, repo, url, hash string, number int, fully bool) error {
	iss.ExternalRef = url
	stored := hash
	var base map[string]any
	if fully {
		base = iss.SyncBase()
	} else {
		stored = "" // incomplete sub-writes: force a retry on the next push
	}
	// The pulled map is PULL-owned bookkeeping (remote comment ids this
	// mirror adopted); a push must carry it forward untouched.
	pulled := iss.SyncPulled()
	iss.SetSync(store.SyncState{
		Provider: "github",
		Repo:     repo,
		Number:   number,
		Hash:     stored,
		PushedAt: time.Now().UTC().Format(time.RFC3339),
		Base:     base,
		Pulled:   pulled,
	})
	return st.Save(iss)
}

// createWithFallback creates an issue, retrying once without the assignee if
// the backend rejects the payload with an invalid-assignee error. The dropped
// assignee becomes a warning, never a failure.
func createWithFallback(ctx context.Context, rem Remote, repo string, p Payload) (*RemoteIssue, []string, error) {
	remote, err := rem.Create(ctx, repo, p)
	if err != nil && p.Assignee != "" && errorKind(err) == KindInvalidAssignee {
		p.Assignee = ""
		remote, err = rem.Create(ctx, repo, p)
		if err == nil {
			return remote, []string{"assignee dropped: not a valid GitHub user"}, nil
		}
	}
	return remote, nil, err
}

// updateWithFallback is the update counterpart of createWithFallback.
func updateWithFallback(ctx context.Context, rem Remote, repo string, number int, p Payload) (*RemoteIssue, []string, error) {
	remote, err := rem.Update(ctx, repo, number, p)
	if err != nil && p.Assignee != "" && errorKind(err) == KindInvalidAssignee {
		p.Assignee = ""
		remote, err = rem.Update(ctx, repo, number, p)
		if err == nil {
			return remote, []string{"assignee dropped: not a valid GitHub user"}, nil
		}
	}
	return remote, nil, err
}

// pushComments POSTs each marker-bearing comment, returning how many actually
// succeeded and whether every one did. A comment failure is a warning, not a
// push failure, but it clears the "fully applied" flag so the run retries.
func pushComments(ctx context.Context, rem Remote, repo string, number int, comments []PushComment, warns *[]string) (created int, allOK bool) {
	allOK = true
	for _, cm := range comments {
		if err := rem.CreateComment(ctx, repo, number, cm.Body); err != nil {
			*warns = append(*warns, fmt.Sprintf("#%d: comment %s failed: %v", number, cm.ID, err))
			allOK = false
			continue
		}
		created++
	}
	return created, allOK
}
