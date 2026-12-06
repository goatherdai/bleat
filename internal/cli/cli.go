// Package cli implements billy's bd-compatible command line: verb dispatch,
// bd-shaped flag parsing, and the JSON envelopes beads-mcp consumes.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/goatherdai/billy/internal/store"
)

// Version is the bd-compatibility declaration; the MCP gate parses the first
// semver out of `billy version` and requires >= 0.9.0.
const Version = "bd version 1.3.1-billy.0 (spike)"

// Env is the process environment a command runs against.
type Env struct {
	Stdout io.Writer
	Stderr io.Writer
	Cwd    string
	Actor  string
	Store  *store.Store
	json   bool
}

// DefaultEnv builds an Env from the real process.
func DefaultEnv() *Env {
	cwd, _ := os.Getwd()
	actor := os.Getenv("USER")
	if actor == "" {
		actor = os.Getenv("USERNAME")
	}
	if actor == "" {
		actor = "unknown"
	}
	return &Env{Stdout: os.Stdout, Stderr: os.Stderr, Cwd: cwd, Actor: actor}
}

// Run dispatches one command line and returns the process exit code.
func Run(args []string, env *Env) int {
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if len(args) == 0 {
		env.usage()
		return 1
	}
	f := parseArgs(args)
	if len(f.problems) > 0 {
		for _, p := range f.problems {
			fmt.Fprintf(env.Stderr, "Error: %s\n", p)
		}
		return 1
	}
	if a := f.last("actor"); a != "" {
		env.Actor = a
	}
	env.json = f.truthy("json")
	if len(f.positional) == 0 {
		// A flags-only argv (e.g. `billy --json`) has no verb; never index it.
		switch {
		case f.truthy("help") || f.truthy("h"):
			env.usage()
			return 0
		case f.truthy("version"):
			fmt.Fprintln(env.Stdout, Version)
			return 0
		default:
			env.usage()
			return 1
		}
	}
	verb := f.positional[0]
	operands := f.positional[1:]

	switch verb {
	case "version", "--version":
		fmt.Fprintln(env.Stdout, Version)
		return 0
	case "help", "-h", "--help":
		env.usage()
		return 0
	}

	// The same registry drives the unknown-verb check, discovery and dispatch,
	// so the verb set lives in exactly one place. An unknown verb is rejected
	// BEFORE discovery so a typo in an uninitialised tree reports the typo, not
	// "no beads database found".
	cmd, ok := commands[verb]
	if !ok {
		fmt.Fprintf(env.Stderr, "Error: unknown command %q\n", verb)
		env.usage()
		return 1
	}
	if cmd.needsStore {
		st, err := store.Discover(env.Cwd)
		if err != nil {
			if errors.Is(err, store.ErrNotInitialized) {
				env.notInitialized()
				return 1
			}
			env.fail(err)
			return 1
		}
		env.Store = st
	}
	return cmd.run(env, f, operands)
}

// command is one verb: how to run it and whether it needs a discovered store.
type command struct {
	run        func(*Env, *flags, []string) int
	needsStore bool
}

// commands is the single verb registry. init and where resolve their own store
// (init creates it, where inspects it), so they are the only primaries that
// skip the shared discovery step.
var commands = map[string]command{
	"init":     {func(e *Env, f *flags, ops []string) int { return e.cmdInit(f, ops) }, false},
	"where":    {func(e *Env, _ *flags, _ []string) int { return e.cmdWhere() }, false},
	"create":   {func(e *Env, f *flags, ops []string) int { return e.cmdCreate(f, ops) }, true},
	"show":     {func(e *Env, f *flags, ops []string) int { return e.cmdShow(f, ops) }, true},
	"list":     {func(e *Env, f *flags, _ []string) int { return e.cmdList(f) }, true},
	"ready":    {func(e *Env, f *flags, _ []string) int { return e.cmdReady(f) }, true},
	"blocked":  {func(e *Env, f *flags, _ []string) int { return e.cmdBlocked(f) }, true},
	"update":   {func(e *Env, f *flags, ops []string) int { return e.cmdUpdate(f, ops) }, true},
	"close":    {func(e *Env, f *flags, ops []string) int { return e.cmdClose(f, ops) }, true},
	"reopen":   {func(e *Env, f *flags, ops []string) int { return e.cmdReopen(f, ops) }, true},
	"dep":      {func(e *Env, f *flags, ops []string) int { return e.cmdDep(f, ops) }, true},
	"comment":  {func(e *Env, f *flags, ops []string) int { return e.cmdComment(f, ops) }, true},
	"comments": {func(e *Env, f *flags, ops []string) int { return e.cmdComments(f, ops) }, true},
	"note":     {func(e *Env, f *flags, ops []string) int { return e.cmdNote(f, ops) }, true},
	"stats":    {func(e *Env, f *flags, _ []string) int { return e.cmdStats(f) }, true},
	"import":   {func(e *Env, f *flags, ops []string) int { return e.cmdImport(f, ops) }, true},
	"export":   {func(e *Env, f *flags, _ []string) int { return e.cmdExport(f) }, true},
	"search":   {func(e *Env, f *flags, ops []string) int { return e.cmdSearch(f, ops) }, true},
	"remember": {func(e *Env, f *flags, ops []string) int { return e.cmdRemember(f, ops) }, true},
	"recall":   {func(e *Env, f *flags, ops []string) int { return e.cmdRecall(f, ops) }, true},
	"memories": {func(e *Env, f *flags, ops []string) int { return e.cmdMemories(f, ops) }, true},
	"forget":   {func(e *Env, f *flags, ops []string) int { return e.cmdForget(f, ops) }, true},
	"prime":    {func(e *Env, _ *flags, _ []string) int { return e.cmdPrime() }, true},
	"doctor":   {func(e *Env, f *flags, _ []string) int { return e.cmdDoctor(f) }, true},
}

func (e *Env) usage() {
	fmt.Fprintln(e.Stderr, "billy — git-native, bd-compatible issue tracker")
	fmt.Fprintln(e.Stderr, "")
	fmt.Fprintln(e.Stderr, "  init --prefix=<p>                    create .issues/")
	fmt.Fprintln(e.Stderr, "  create --title=<t> [flags]           new issue")
	fmt.Fprintln(e.Stderr, "  show|comments <id>                   read one issue")
	fmt.Fprintln(e.Stderr, "  list|ready|blocked [filters]         query issues")
	fmt.Fprintln(e.Stderr, "  update <id> [--claim]                modify an issue")
	fmt.Fprintln(e.Stderr, "  close <id> [--reason=<r>]            close an issue")
	fmt.Fprintln(e.Stderr, "  reopen <id>                          reopen an issue")
	fmt.Fprintln(e.Stderr, "  dep add|remove|list <id> [<other>]   dependency edges")
	fmt.Fprintln(e.Stderr, "  comment|note <id> <text>             append prose")
	fmt.Fprintln(e.Stderr, "  search <query> [--status= --label=]  title/id substring search")
	fmt.Fprintln(e.Stderr, "  remember <text> [--key=<k>]          store a memory")
	fmt.Fprintln(e.Stderr, "  recall|forget <key>                  read or delete a memory")
	fmt.Fprintln(e.Stderr, "  memories [keyword]                   list memories")
	fmt.Fprintln(e.Stderr, "  prime                                workflow context block")
	fmt.Fprintln(e.Stderr, "  doctor                               integrity checks")
	fmt.Fprintln(e.Stderr, "  stats | import | export | where | version")
}

// notInitialized mirrors bd's uninitialized contract: exit 1, empty stdout,
// this stderr. (Exit 3 belongs to `bd hooks run`, not to read verbs.)
func (e *Env) notInitialized() {
	fmt.Fprintln(e.Stderr, "Error: no beads database found")
	fmt.Fprintln(e.Stderr, "Hint: run 'billy where' to inspect the resolved workspace, or 'billy init' to create a new database")
	fmt.Fprintln(e.Stderr, "      or set BEADS_DIR to point to your .issues directory")
}

// fail reports a normal command error.
func (e *Env) fail(err error) int {
	fmt.Fprintf(e.Stderr, "Error: %v\n", err)
	return 1
}

func (e *Env) failf(format string, a ...any) int {
	fmt.Fprintf(e.Stderr, "Error: "+format+"\n", a...)
	return 1
}

// needOperands guards the positional contract of a verb.
func (e *Env) needOperands(operands []string, n int, verb string) bool {
	if len(operands) < n {
		e.failf("%s needs %d argument(s)", verb, n)
		return false
	}
	return true
}

// load fetches one issue or reports the bd-ish not-found error.
func (e *Env) load(id string) (*store.Issue, bool) {
	i, err := e.Store.Load(id)
	if err != nil {
		e.fail(err)
		return nil, false
	}
	return i, true
}

// index loads the whole database and derives the read-time index.
func (e *Env) index() (*store.Index, bool) {
	issues, err := e.Store.LoadAll()
	if err != nil {
		e.fail(err)
		return nil, false
	}
	return store.NewIndex(issues), true
}

func (e *Env) printJSON(s string) {
	fmt.Fprintln(e.Stdout, s)
}

func (e *Env) cmdWhere() int {
	st, err := store.Discover(e.Cwd)
	if err != nil {
		if errors.Is(err, store.ErrNotInitialized) {
			e.notInitialized()
			return 1
		}
		e.fail(err)
		return 1
	}
	cfg, err := st.Config()
	if err != nil {
		e.fail(err)
		return 1
	}
	if e.json {
		// bd's shape, alphabetical. billy has no separate database file: files
		// ARE the store, so both path and database_path name the .issues dir.
		e.printJSON(fmt.Sprintf(`{"database_path":%q,"path":%q,"prefix":%q,"schema_version":1}`, st.Dir, st.Dir, cfg.Prefix))
		return 0
	}
	fmt.Fprintf(e.Stdout, "billy database: %s (prefix: %s)\n", st.Dir, cfg.Prefix)
	return 0
}

// parseIntFlag parses an optional integer flag.
func parseIntFlag(f *flags, name string) (*int, error) {
	raw := f.last(name)
	if raw == "" {
		return nil, nil
	}
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "P"), "p")
	n, err := strconv.Atoi(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid --%s value %q", name, f.last(name))
	}
	return &n, nil
}
