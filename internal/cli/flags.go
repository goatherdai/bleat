package cli

import (
	"fmt"
	"strings"
)

// flags is a permissive parse of one command line: repeatable values, boolean
// flags, and a trailing `--` end-of-options terminator. Unknown flags are a
// usage error (exit 2), so there are no silently accepted no-ops.
type flags struct {
	positional []string
	vals       map[string][]string
	bools      map[string]bool
	set        map[string]bool // value flags that appeared, even with empty value
	problems   []string        // unknown flags / dangling value flags
}

// canonical maps short and alias spellings onto one canonical name.
var canonical = map[string]string{
	"d": "description", "p": "priority", "t": "type", "l": "labels",
	"n": "notes", "a": "assignee", "label": "labels",
	"acceptance-criteria": "acceptance", "issue-type": "type",
	"desc": "description", "dry_run": "dry-run", "track_memories": "track-memories",
	"h": "help",
}

// valueFlags take the next token as their value when written without "=".
var valueFlags = map[string]bool{
	"description": true, "design": true, "acceptance": true, "external-ref": true,
	"assignee": true, "id": true, "labels": true, "deps": true, "priority": true,
	"type": true, "status": true, "title": true, "notes": true, "reason": true,
	"limit": true, "sort": true, "parent": true, "actor": true, "label-any": true,
	"output": true, "prefix": true, "file": true, "owner": true, "key": true,
	"dir": true, "estimate": true, "repo": true, "remote": true,
}

// knownFlags is every flag name bleat accepts (canonical). Anything else exits 2.
var knownFlags = map[string]bool{
	"json": true, "actor": true, "help": true, "h": true, "version": true,
	"prefix": true, "dir": true, "track-memories": true, "track_memories": true,
	"title": true, "description": true, "design": true, "acceptance": true,
	"priority": true, "type": true, "labels": true, "assignee": true, "owner": true,
	"id": true, "deps": true, "external-ref": true, "estimate": true,
	"status": true, "label-any": true, "unassigned": true, "no-assignee": true,
	"limit": true, "sort": true, "parent": true,
	"notes": true, "claim": true, "reason": true,
	"key": true, "output": true, "file": true, "dry-run": true, "dry_run": true,
	"repo": true, "push": true, "pull": true, "all": true, "remote": true,
	"summary": true,
}

func canonicalName(name string) string {
	if c, ok := canonical[name]; ok {
		return c
	}
	return name
}

// parseArgs walks argv. Everything after a bare `--` is positional.
func parseArgs(args []string) *flags {
	f := &flags{vals: map[string][]string{}, bools: map[string]bool{}, set: map[string]bool{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			f.positional = append(f.positional, args[i+1:]...)
			return f
		}
		if len(a) > 1 && a[0] == '-' {
			name := strings.TrimLeft(a, "-")
			val, hasVal := "", false
			if k, v, ok := strings.Cut(name, "="); ok {
				name, val, hasVal = k, v, true
			}
			name = canonicalName(name)
			if !knownFlags[name] {
				f.problems = append(f.problems, fmt.Sprintf("unknown flag --%s", name))
				continue
			}
			if !hasVal && valueFlags[name] {
				if i+1 < len(args) {
					val, hasVal = args[i+1], true
					i++
				} else {
					f.problems = append(f.problems, fmt.Sprintf("flag --%s needs a value", name))
				}
			}
			if hasVal {
				f.vals[name] = append(f.vals[name], val)
				f.set[name] = true
			} else {
				f.bools[name] = true
			}
			continue
		}
		f.positional = append(f.positional, a)
	}
	return f
}

// last returns the final value of a repeatable flag.
func (f *flags) last(k string) string {
	v := f.vals[canonicalName(k)]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

// present reports whether a value flag appeared, even with an empty value.
func (f *flags) present(k string) bool { return f.set[canonicalName(k)] }

// all returns every value of a repeatable flag, comma-split and trimmed.
func (f *flags) all(k string) []string {
	var out []string
	for _, raw := range f.vals[canonicalName(k)] {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// truthy reports a boolean flag, accepting --flag=true too.
func (f *flags) truthy(k string) bool {
	k = canonicalName(k)
	if f.bools[k] {
		return true
	}
	v := strings.ToLower(f.last(k))
	return v == "true" || v == "1" || v == "yes"
}
