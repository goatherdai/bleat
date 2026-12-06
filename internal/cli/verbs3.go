package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/goatherdai/billy/internal/store"
)

// searchDefaultLimit is bd's silent default: verified live — 50 rows, no
// stderr truncation hint (unlike ready).
const searchDefaultLimit = 50

// cmdSearch implements B1: substring match over TITLE and ID only, every status
// by default, default limit 50 with silent truncation.
func (e *Env) cmdSearch(f *flags, operands []string) int {
	query := textArg(operands, 0)
	if query == "" {
		return e.failf("search needs a query")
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
	limit := searchDefaultLimit
	if f.present("limit") {
		n, err := strconv.Atoi(strings.TrimSpace(f.last("limit")))
		if err != nil || n < 0 {
			return e.failf("invalid --limit value %q", f.last("limit"))
		}
		limit = n // 0 lifts the cap
	}
	issues := ix.Search(query, flt, limit)
	if e.json {
		e.printJSON(store.IssuesJSON(issues, ix, store.ArrayOpts{Counts: true}))
		return 0
	}
	for _, i := range issues {
		printIssueLine(e, i)
	}
	return 0
}

// cmdRemember implements B2: store a memory, slugifying the text for the key
// unless --key names one. An existing key is updated in place.
func (e *Env) cmdRemember(f *flags, operands []string) int {
	text := textArg(operands, 0)
	if text == "" {
		return e.failf("remember needs text")
	}
	m, existed, err := e.Store.Remember(text, f.last("key"), time.Now())
	if err != nil {
		return e.fail(err)
	}
	action := "remembered"
	if existed {
		action = "updated"
	}
	if e.json {
		e.printJSON(store.RememberJSON(action, m.Key, m.Value))
		return 0
	}
	if existed {
		e.printf("✓ Updated memory %s\n", m.Key)
	} else {
		e.printf("✓ Remembered %s\n", m.Key)
	}
	return 0
}

// cmdRecall implements B3: found=false is NOT an error (exit 0).
func (e *Env) cmdRecall(f *flags, operands []string) int {
	key := idArg(operands)
	if key == "" {
		return e.failf("recall needs a memory key")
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
		e.printJSON(store.RecallJSON(found, key, value))
		return 0
	}
	if !found {
		e.printf("no memory %s\n", key)
		return 0
	}
	e.printf("%s  %s\n", key, value)
	return 0
}

// cmdMemories implements B4: a flat map of key -> value, optionally filtered by
// a keyword (substring over key OR value; an assumption, see SPIKE.md).
func (e *Env) cmdMemories(f *flags, operands []string) int {
	mems, err := e.Store.SearchMemories(textArg(operands, 0))
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(store.MemoriesJSON(mems))
		return 0
	}
	for _, m := range mems {
		e.printf("%s  %s\n", m.Key, m.Value)
	}
	return 0
}

// cmdForget implements B5: deleted is the STRING "true"/"false" and a missing
// key still exits 0.
func (e *Env) cmdForget(f *flags, operands []string) int {
	key := idArg(operands)
	if key == "" {
		return e.failf("forget needs a memory key")
	}
	deleted, err := e.Store.Forget(key)
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(store.ForgetJSON(deleted, key))
		return 0
	}
	if !deleted {
		e.printf("no memory %s\n", key)
		return 0
	}
	e.printf("✓ Forgot %s\n", key)
	return 0
}

// cmdDoctor implements B7: exit 1 only when a check FAILS; warnings pass.
func (e *Env) cmdDoctor(f *flags) int {
	rep, err := e.Store.Doctor()
	if err != nil {
		return e.fail(err)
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
