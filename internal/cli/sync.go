package cli

import "github.com/goatherdai/bleat"

// cmdSync implements `bleat sync --push|--pull|--all [--remote] [--dry-run]`.
// Direction is explicit: no flags (or more than one) is a usage error (exit 2).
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

	// Canonical mode: sync the canonical clone, not the local checkout (writes
	// commit there, so the local repo has nothing to publish).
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
