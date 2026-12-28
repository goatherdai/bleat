package git

import (
	"encoding/json"
	"errors"
	"fmt"
)

// SyncResult is the neutral envelope for `bleat sync` (git push/pull).
// Fields are alphabetical so json.Marshal emits a stable key order like the
// other bleat envelopes.
type SyncResult struct {
	After     string `json:"after"`
	Before    string `json:"before"`
	Branch    string `json:"branch"`
	Direction string `json:"direction"`
	DryRun    bool   `json:"dry_run"`
	Pulled    bool   `json:"pulled"`
	Pushed    bool   `json:"pushed"`
	Remote    string `json:"remote"`
}

// SyncJSON renders the sync envelope. Booleans are real JSON booleans.
func SyncJSON(r SyncResult) string {
	b, err := json.Marshal(r)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// Sync pushes and/or pulls via the Git port. Direction is EXPLICIT ("push",
// "pull" or "all") — there is no implicit push+pull default. Dry-run computes
// the plan from last-known tracking refs and writes nothing (no push, no
// fetch, no rebase); pull first to refresh behind counts.
func Sync(g Git, dir, direction, remote string, dryRun bool) (SyncResult, error) {
	if direction != "push" && direction != "pull" && direction != "all" {
		return SyncResult{}, fmt.Errorf("sync direction must be push, pull or all")
	}
	if !IsOwnRepo(dir) {
		return SyncResult{}, errors.New("bleat sync: the store is not its own git repository (nested mode; run 'bleat init --remote')")
	}
	if remote == "" {
		remote = "origin"
	}
	branch, err := g.CurrentBranch(dir)
	if err != nil {
		return SyncResult{}, err
	}
	before, _ := g.RevParse(dir, "HEAD")
	res := SyncResult{Direction: direction, Remote: remote, Branch: branch, Before: before, After: before, DryRun: dryRun}

	if dryRun {
		st, err := g.Status(dir)
		if err != nil {
			return SyncResult{}, err
		}
		res.Pushed = (direction == "push" || direction == "all") && st.Ahead > 0
		res.Pulled = (direction == "pull" || direction == "all") && st.Behind > 0
		return res, nil
	}

	author, err := LoadAuthor(dir)
	if err != nil {
		return SyncResult{}, err
	}
	if direction == "pull" || direction == "all" {
		if err := g.PullRebase(dir, remote, branch, author); err != nil {
			// A conflicting rebase is ABORTED so the store is left exactly
			// as it was (no conflict markers, no rebase in progress); the
			// caller sees KindConflict and decides (docs/ISSUES-REPO.md:
			// abort-on-conflict, store untouched).
			var ge *Error
			if errors.As(err, &ge) && ge.Kind == KindConflict {
				_ = g.AbortRebase(dir)
			}
			return SyncResult{}, err
		}
		res.Pulled = true
	}
	if direction == "push" || direction == "all" {
		if _, err := PushWithRetry(g, dir, remote, branch, author); err != nil {
			return SyncResult{}, err
		}
		res.Pushed = true
	}
	res.After, _ = g.RevParse(dir, "HEAD")
	return res, nil
}
