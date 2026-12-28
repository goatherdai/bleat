package cli

import (
	"time"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/store"
)

// cmdSearch: substring match over TITLE and ID, every status by default.
func (e *Env) cmdSearch(f *flags, operands []string) int {
	query := textArg(operands, 0)
	if query == "" {
		return e.usagef("search needs a query")
	}
	ix, ok := e.index()
	if !ok {
		return 1
	}
	flt := store.Filter{
		Statuses: f.all("status"),
		Labels:   f.all("labels"),
		Sort:     f.last("sort"),
	}
	limit := bleat.SearchDefaultLimit // silent default: 50 rows, no hint
	val, present, err := limitFrom(f)
	if err != nil {
		return e.usagef("%v", err)
	}
	if present {
		limit = val // 0 lifts the cap
	}
	issues := ix.Search(query, flt, limit)
	if e.json {
		e.printJSON(store.IssuesJSON(issues, ix))
		return 0
	}
	for _, i := range issues {
		printIssueLine(e, i)
	}
	return 0
}

// cmdRemember stores a memory, deriving the key from the text unless --key.
func (e *Env) cmdRemember(f *flags, operands []string) int {
	text := textArg(operands, 0)
	if text == "" {
		return e.usagef("remember needs text")
	}
	m, existed, err := e.Store.Remember(text, f.last("key"), time.Now())
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(store.RememberActionJSON(existed, m.Key, m.Value))
		return 0
	}
	if existed {
		e.printf("✓ Updated memory %s\n", m.Key)
	} else {
		e.printf("✓ Remembered %s\n", m.Key)
	}
	return 0
}

// cmdRecall: found=false is NOT an error (exit 0).
func (e *Env) cmdRecall(f *flags, operands []string) int {
	key := idArg(operands)
	if key == "" {
		return e.usagef("recall needs a memory key")
	}
	m, found, err := e.Store.LoadMemory(key)
	if err != nil {
		return e.fail(err)
	}
	value := ""
	if found && m != nil {
		value = m.Value
	}
	if e.json {
		e.printJSON(store.RecallResultJSON(found, key, value))
		return 0
	}
	if !found {
		e.printf("no memory %s\n", key)
		return 0
	}
	e.printf("%s  %s\n", key, value)
	return 0
}

// cmdMemories lists memories as an ARRAY of objects.
func (e *Env) cmdMemories(f *flags, operands []string) int {
	mems, err := e.Store.SearchMemories(textArg(operands, 0))
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(store.MemoriesArrayJSON(mems))
		return 0
	}
	for _, m := range mems {
		e.printf("%s  %s\n", m.Key, m.Value)
	}
	return 0
}

// cmdForget: deleted is a real boolean; a missing key still exits 0.
func (e *Env) cmdForget(f *flags, operands []string) int {
	key := idArg(operands)
	if key == "" {
		return e.usagef("forget needs a memory key")
	}
	deleted, err := e.Store.Forget(key)
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(store.ForgetResultJSON(deleted, key))
		return 0
	}
	if !deleted {
		e.printf("no memory %s\n", key)
		return 0
	}
	e.printf("✓ Forgot %s\n", key)
	return 0
}

// cmdDoctor: exit 1 only when a check FAILS; warnings pass. Nested mode
// appends the git-level checks (pointer, ignore, checkout, origin, branch,
// sync status) to the plain store checks.
func (e *Env) cmdDoctor(f *flags) int {
	rep, err := e.Store.Doctor()
	if err != nil {
		return e.fail(err)
	}
	switch mode, _ := bleat.DetectMode(e.Store.Dir); mode {
	case bleat.ModeNested:
		checks, err := bleat.NestedChecks(e.Store.Dir)
		if err != nil {
			return e.fail(err)
		}
		rep.Checks = append(rep.Checks, checks...)
		rep.Healthy = rep.Failed() == 0
	case bleat.ModeLegacy:
		rep.Checks = append(rep.Checks, bleat.LegacyCheck())
		rep.Healthy = false
	}
	code := 0
	if !rep.Healthy {
		code = 1
	}
	if e.json {
		e.printJSON(store.DoctorJSON(rep))
		return code
	}
	for _, c := range rep.Checks {
		if c.Details == "" {
			e.printf("%-4s %-15s\n", c.Status, c.Name)
			continue
		}
		e.printf("%-4s %-15s %s\n", c.Status, c.Name, c.Details)
	}
	if rep.Healthy {
		e.printf("doctor: healthy (%d checks)\n", len(rep.Checks))
	} else {
		e.printf("doctor: unhealthy (%d failed of %d checks)\n", rep.Failed(), len(rep.Checks))
	}
	return code
}
