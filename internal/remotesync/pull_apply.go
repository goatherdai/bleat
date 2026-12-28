package remotesync

import (
	"context"
	"fmt"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// Pull apply (M7/3, docs/DESIGN.md D5/D6). ApplyPull executes a pull plan
// against the STORE only — the plan already carries every remote fact it
// needs, so apply performs no network calls at all. Two guarantees:
//
//   - ATOMIC ON CONFLICT: if the plan carries any field conflict, apply
//     writes NOTHING and returns *ConflictError (the CLI renders the
//     conflicts envelope and exits 1). Conflicts are plan-level, so the
//     check happens before the first write.
//   - BOOKKEEPING ADVANCES ONLY ON SUCCESS: an issue's metadata.sync is
//     advanced (hash+base to the merged state, pulled map extended) as part
//     of the same Save that persists the issue — never before, never
//     partially. number/pushed_at stay the last successful PUSH facts (D5);
//     an adoption keeps hash empty (never pushed) and seeds base with the
//     adopted state.
//
// Plan → apply is one logical session: apply trusts the plan's merged
// issues. A mid-run disk failure can leave earlier actions applied; a
// re-run re-plans from disk state (resume-safe — every applied action is
// idempotent under re-planning).

// ConflictError is the atomic-abort signal: the plan contained per-field
// conflicts, so nothing was written. Conflicts carries the envelope payload.
type ConflictError struct {
	Conflicts []FieldConflict
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("pull aborted: %d field conflict(s) — resolve locally or on the remote, then re-run", len(e.Conflicts))
}

// PullResult is one issue's outcome in a pull apply report.
type PullResult struct {
	ID              string
	Action          string
	RemoteNumber    int
	RemoteURL       string
	CommentsCreated int
}

// PullReport is the outcome of a pull apply run.
type PullReport struct {
	Repo            string
	RepoSource      string
	Created         int
	Updated         int
	Skipped         int
	CommentsCreated int
	Results         []PullResult
	Warnings        []string
}

// ApplyPull executes the plan. It returns *ConflictError when the plan
// carries conflicts (nothing written).
func ApplyPull(ctx context.Context, st *store.Store, plan *PullPlan) (*PullReport, error) {
	if plan.HasConflicts() {
		return nil, &ConflictError{Conflicts: plan.Conflicts}
	}
	rep := &PullReport{
		Repo:       plan.Repo,
		RepoSource: plan.RepoSource,
		Warnings:   append([]string{}, plan.Warnings...),
	}
	for i := range plan.Actions {
		a := &plan.Actions[i]
		switch a.Kind {
		case PullSkip:
			rep.Skipped++
			rep.Results = append(rep.Results, PullResult{
				ID: a.IssueID, Action: "skipped", RemoteNumber: a.RemoteNumber, RemoteURL: a.RemoteURL,
			})

		case PullCreate:
			// An adoption writes a brand-new issue file; a collision with an
			// id minted at plan time means the store changed underneath —
			// fail loudly rather than overwrite (Save would clobber).
			if st.Exists(a.IssueID) {
				return rep, fmt.Errorf("adopting %s: id already exists (the store changed since planning) — re-run `bleat github pull`", a.IssueID)
			}
			iss := a.Merged
			now := store.NewT(time.Now().UTC())
			iss.UpdatedAt = now
			if iss.CreatedAt.IsZero() {
				iss.CreatedAt = now
			}
			iss.ExternalRef = a.RemoteURL
			// Adoption bookmark: identity + the adopted state as the merge
			// base; hash stays EMPTY (never pushed) so the first push
			// canonicalizes the mirror body and completes the facts.
			iss.SetSync(store.SyncState{
				Provider: "github",
				Repo:     plan.Repo,
				Number:   a.RemoteNumber,
				Hash:     "",
				Base:     iss.SyncBase(),
				Pulled:   pulledMap(iss, a.Comments),
			})
			if err := st.Save(iss); err != nil {
				return rep, fmt.Errorf("adopting %s: %w", a.IssueID, err)
			}
			rep.Created++
			rep.CommentsCreated += len(a.Comments)
			rep.Results = append(rep.Results, PullResult{
				ID: a.IssueID, Action: "created", RemoteNumber: a.RemoteNumber, RemoteURL: a.RemoteURL, CommentsCreated: len(a.Comments),
			})

		case PullUpdate:
			iss := a.Merged
			now := store.NewT(time.Now().UTC())
			iss.UpdatedAt = now
			// Bookkeeping rides the same save as the merged content. The
			// hash is what a PUSH of this merged issue would compose (over
			// the store as it stands now, so blocked-by lines see this
			// run's earlier adoptions).
			if a.Advance {
				ixNow, err := st.Index()
				if err != nil {
					return rep, err
				}
				iss.SetSync(store.SyncState{
					Provider: "github",
					Repo:     plan.Repo,
					Number:   a.RemoteNumber,
					Hash:     payloadHash(composePayload(iss, ixNow)),
					PushedAt: lastPushedAt(iss),
					Base:     iss.SyncBase(),
					Pulled:   pulledMap(iss, a.Comments),
				})
			} else {
				// A pending local edit keeps the last-push facts (the next
				// push mirrors it and completes the bookmark); only the
				// pulled map extends.
				sy, ok := iss.GetSync()
				if !ok {
					sy = store.SyncState{Provider: "github", Repo: plan.Repo, Number: a.RemoteNumber}
				}
				sy.Pulled = mergePulled(sy.Pulled, a.Comments)
				iss.SetSync(sy)
			}
			if err := st.Save(iss); err != nil {
				return rep, fmt.Errorf("updating %s: %w", a.IssueID, err)
			}
			rep.Updated++
			rep.CommentsCreated += len(a.Comments)
			rep.Results = append(rep.Results, PullResult{
				ID: a.IssueID, Action: "updated", RemoteNumber: a.RemoteNumber, RemoteURL: a.RemoteURL, CommentsCreated: len(a.Comments),
			})
		}
	}
	return rep, nil
}

// lastPushedAt preserves the bookmark's pushed_at (the last successful PUSH
// fact, D5) across a pull-side advance.
func lastPushedAt(iss *store.Issue) string {
	if sy, ok := iss.GetSync(); ok {
		return sy.PushedAt
	}
	return ""
}

// pulledMap builds the full pulled map for an issue: existing entries plus
// this run's adoptions.
func pulledMap(iss *store.Issue, adopted []PullComment) map[string]string {
	var existing map[string]string
	if sy, ok := iss.GetSync(); ok {
		existing = sy.Pulled
	}
	return mergePulled(existing, adopted)
}

// mergePulled extends an existing pulled map with new adoptions.
func mergePulled(existing map[string]string, adopted []PullComment) map[string]string {
	if len(existing) == 0 && len(adopted) == 0 {
		return nil
	}
	out := make(map[string]string, len(existing)+len(adopted))
	for k, v := range existing {
		out[k] = v
	}
	for _, pc := range adopted {
		if pc.RemoteID != "" {
			out[pc.RemoteID] = pc.Comment.ID
		}
	}
	return out
}
