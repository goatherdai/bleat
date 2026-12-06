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
	case "init":
		return env.cmdInit(f, operands)
	case "where":
		return env.cmdWhere()
	}

	// Reject an unknown verb BEFORE discovery so a typo in an uninitialised
	// tree reports the typo, not "no beads database found".
	switch verb {
	case "create", "show", "list", "ready", "blocked", "update", "close",
		"reopen", "dep", "comment", "comments", "note", "stats", "import", "export":
	default:
		fmt.Fprintf(env.Stderr, "Error: unknown command %q\n", verb)
		env.usage()
		return 1
	}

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

	switch verb {
	case "create":
		return env.cmdCreate(f, operands)
	case "show":
		return env.cmdShow(f, operands)
	case "list":
		return env.cmdList(f)
	case "ready":
		return env.cmdReady(f)
	case "blocked":
		return env.cmdBlocked(f)
	case "update":
		return env.cmdUpdate(f, operands)
	case "close":
		return env.cmdClose(f, operands)
	case "reopen":
		return env.cmdReopen(f, operands)
	case "dep":
		return env.cmdDep(f, operands)
	case "comment":
		return env.cmdComment(f, operands)
	case "comments":
		return env.cmdComments(f, operands)
	case "note":
		return env.cmdNote(f, operands)
	case "stats":
		return env.cmdStats(f)
	case "import":
		return env.cmdImport(f, operands)
	case "export":
		return env.cmdExport(f)
	}
	fmt.Fprintf(env.Stderr, "Error: unknown command %q\n", verb)
	env.usage()
	return 1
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
		e.printJSON(fmt.Sprintf(`{"prefix":%q,"path":%q}`, cfg.Prefix, st.Dir))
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
