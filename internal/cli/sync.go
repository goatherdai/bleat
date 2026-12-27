package cli

import (
	"errors"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// cmdSync implements `bleat sync --push|--pull|--all [--remote] [--dry-run]`.
// Direction is explicit: no flags (or more than one) is a usage error (exit 2).
//
// Nested mode is the one verb besides init that MATERIALIZES (D4): a fresh
// clone carries the pointer but no checkout, and sync needs the checkout to
// sync. So sync resolves the store itself and materializes it when a pointer
// is present; without a pointer it is the plain exit-3 + init hint.
func (e *Env) cmdSync(f *flags, operands []string) int {
	direction := ""
	count := 0
	for _, candidate := range []string{"push", "pull", "all"} {
		if f.truthy(candidate) {
			direction = candidate
			count++
		}
	}
	if count != 1 || len(operands) != 0 {
		return e.usagef("usage: bleat sync --push|--pull|--all [--remote=<name>] [--dry-run]")
	}

	st, err := bleat.Resolve(e.Cwd)
	if err != nil {
		if !errors.Is(err, store.ErrNotInitialized) {
			return e.fail(err)
		}
		// No store on the path: materialize when a nested pointer names one.
		repoRoot := ""
		if e.Cwd != "" {
			repoRoot = git.MainWorktree(e.Cwd)
		}
		if repoRoot == "" || !store.PointerExists(repoRoot) {
			return e.notInitialized()
		}
		nested, err := bleat.InitNested(e.Cwd, "", "", false)
		if err != nil {
			return e.fail(err)
		}
		e.Store = &store.Store{Dir: nested.Dir()}
	} else {
		e.Store = st
	}

	// Canonical mode: sync the canonical clone, not the local checkout (writes
	// commit there, so the local repo has nothing to publish). Nested mode
	// resolves to the .issues checkout itself — its own git repository — so
	// sync touches ONLY the issues repo, never the code repo.
	ws, err := e.Store.WriteStore()
	if err != nil {
		return e.fail(err)
	}
	res, err := bleat.Sync(ws.Dir, direction, f.last("remote"), f.truthy("dry-run"))
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(bleat.SyncJSON(res))
		return 0
	}
	e.printf("sync %s: pushed=%t pulled=%t %s -> %s\n",
		res.Direction, res.Pushed, res.Pulled, res.Before, res.After)
	return 0
}
