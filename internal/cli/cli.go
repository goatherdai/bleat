package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/store"
)

// defaultVersion is the compiled-in version. A release build overrides the
// version variable below via -ldflags -X, and `go install ...@vX.Y.Z` users get
// the module version from build info (see installedVersion).
const defaultVersion = "0.1.0"

// version, commit and date are stamped into release binaries at build time
// with -ldflags -X. version's empty default is an explicit "not stamped"
// sentinel: effectiveVersion falls back to defaultVersion, so a working-tree
// build prints exactly "bleat version 0.1.0" while a release build prints the
// v-less tag it stamps in.
var (
	version = ""
	commit  = "none"
	date    = "unknown"

	// moduleVersion reports the version the go tool embedded; it is a variable
	// so tests can exercise the build-info fallback deterministically.
	moduleVersion = installedVersion
)

// installedVersion returns the module version the go tool embedded when the
// binary was built with `go install github.com/goatherdai/bleat/cmd/bleat@vX`
// — a release tag read from build info. It returns "" for a working-tree build
// (Main.Version is "(devel)" or a v0.0.0- pseudo-version), so a devel build
// keeps the compiled default and never claims a release version.
func installedVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return moduleVersionFrom(info.Main.Version)
}

// pseudoVersionRE matches the timestamp+revision suffix every Go pseudo-version
// ends with: -<yyyymmddhhmmss>-<12-hex> for a pre-tag build (v0.0.0-...,
// vX.Y.Z-0....) and -0.<yyyymmddhhmmss>-<12-hex> for a post-tag build
// (vX.Y.(Z+1)-0...., from `go install ...@main/@sha`). A real release tag has
// no such suffix.
var pseudoVersionRE = regexp.MustCompile(`[.\-][0-9]{14}-[0-9a-f]{12}$`)

// moduleVersionFrom normalizes a build-info Main.Version: "" for devel and for
// any pseudo-version (pre- or post-tag), and the v-less tag for a real module
// release. Go build metadata (+dirty for an unclean tree, +incompatible for a
// v2+ module without a go.mod) is not part of the version identity, so it is
// stripped before matching: pseudoVersionRE is $-anchored, and a +suffix would
// otherwise hide the timestamp+revision tail and let a pseudo-version leak
// through as a release tag (bleat-9gcw).
func moduleVersionFrom(mv string) string {
	if i := strings.IndexByte(mv, '+'); i >= 0 {
		mv = mv[:i]
	}
	if mv == "" || mv == "(devel)" || pseudoVersionRE.MatchString(mv) {
		return ""
	}
	return strings.TrimPrefix(mv, "v")
}

// effectiveVersion resolves the version to print: an explicit -ldflags stamp
// wins; otherwise a real module version from build info; otherwise the
// compiled default.
func effectiveVersion() string {
	if version != "" {
		return version
	}
	if mv := moduleVersion(); mv != "" {
		return mv
	}
	return defaultVersion
}

// versionString is the human-readable version line. The default (unstamped)
// build prints "bleat version 0.1.0"; a release build appends the commit and
// build date once they are stamped in.
func versionString() string {
	s := "bleat version " + effectiveVersion()
	if commit != "none" || date != "unknown" {
		s += " (" + commit + " " + date + ")"
	}
	return s
}

// Env is the process environment a command runs against.
type Env struct {
	Stdout io.Writer
	Stderr io.Writer
	// Stdin is the process input channel; the mcp verb serves the protocol
	// over it (nil means os.Stdin). Other verbs read stdin via os.Stdin.
	Stdin io.Reader
	Cwd   string
	Actor string
	Store *store.Store
	json  bool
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
	return &Env{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin, Cwd: cwd, Actor: actor}
}

// Run dispatches one command line and returns the process exit code:
// 0 success, 1 general error, 2 usage/flag error, 3 not initialized.
func Run(args []string, env *Env) int {
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if len(args) == 0 {
		env.usage()
		return 2
	}
	f := parseArgs(args)
	if len(f.problems) > 0 {
		for _, p := range f.problems {
			fmt.Fprintf(env.Stderr, "Error: %s\n", p)
		}
		return 2
	}
	if a := f.last("actor"); a != "" {
		env.Actor = a
	}
	env.json = f.truthy("json")
	if f.truthy("help") || f.truthy("h") {
		env.usage()
		return 0
	}
	if len(f.positional) == 0 {
		switch {
		case f.truthy("help") || f.truthy("h"):
			env.usage()
			return 0
		case f.truthy("version"):
			fmt.Fprintln(env.Stdout, versionString())
			return 0
		default:
			env.usage()
			return 2
		}
	}
	verb := f.positional[0]
	operands := f.positional[1:]

	switch verb {
	case "version", "--version":
		fmt.Fprintln(env.Stdout, versionString())
		return 0
	case "help", "-h", "--help":
		env.usage()
		return 0
	}
	if f.present("dir") && verb != "init" {
		return env.usagef("--dir is only valid for init")
	}

	cmd, ok := commands[verb]
	if !ok {
		fmt.Fprintf(env.Stderr, "Error: unknown command %q\n", verb)
		env.usage()
		return 2
	}
	if cmd.needsStore {
		st, err := bleat.Resolve(env.Cwd)
		if err != nil {
			if errors.Is(err, store.ErrNotInitialized) {
				return env.notInitialized()
			}
			return env.fail(err)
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

// commands is the single verb registry.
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
	"export":   {func(e *Env, f *flags, ops []string) int { return e.cmdExport(f, ops) }, true},
	"search":   {func(e *Env, f *flags, ops []string) int { return e.cmdSearch(f, ops) }, true},
	"remember": {func(e *Env, f *flags, ops []string) int { return e.cmdRemember(f, ops) }, true},
	"recall":   {func(e *Env, f *flags, ops []string) int { return e.cmdRecall(f, ops) }, true},
	"memories": {func(e *Env, f *flags, ops []string) int { return e.cmdMemories(f, ops) }, true},
	"forget":   {func(e *Env, f *flags, ops []string) int { return e.cmdForget(f, ops) }, true},
	"prime":    {func(e *Env, _ *flags, _ []string) int { return e.cmdPrime() }, true},
	"doctor":   {func(e *Env, f *flags, _ []string) int { return e.cmdDoctor(f) }, true},
	"github":   {func(e *Env, f *flags, ops []string) int { return e.cmdGithub(f, ops) }, true},
	"sync":     {func(e *Env, f *flags, ops []string) int { return e.cmdSync(f, ops) }, false}, // resolves (and in nested mode materializes) itself
	"mcp":      {func(e *Env, f *flags, _ []string) int { return e.cmdMCP(f) }, false},
}

func (e *Env) usage() {
	fmt.Fprintln(e.Stderr, "bleat — a git-native issue tracker")
	fmt.Fprintln(e.Stderr, "")
	fmt.Fprintln(e.Stderr, "  init --prefix=<p>                    create .issues/")
	fmt.Fprintln(e.Stderr, "  init --remote=<url>                  nested issues repo: write the pointer + materialize")
	fmt.Fprintln(e.Stderr, "  create <title> [flags]               new issue")
	fmt.Fprintln(e.Stderr, "  show|comments <id>...                read issues")
	fmt.Fprintln(e.Stderr, "  list|ready|blocked [filters]         query issues")
	fmt.Fprintln(e.Stderr, "  update <id> [--claim]                modify an issue")
	fmt.Fprintln(e.Stderr, "  close|reopen <id>...                 state changes")
	fmt.Fprintln(e.Stderr, "  dep add|remove|list <id> [<other>]   dependency edges")
	fmt.Fprintln(e.Stderr, "  comment|note <id> <text>             append prose")
	fmt.Fprintln(e.Stderr, "  search <query> [--status= --label=]  title/id substring search")
	fmt.Fprintln(e.Stderr, "  remember <text> [--key=<k>]          store a memory")
	fmt.Fprintln(e.Stderr, "  recall|forget <key>                  read or delete a memory")
	fmt.Fprintln(e.Stderr, "  memories [keyword]                   list memories")
	fmt.Fprintln(e.Stderr, "  prime | doctor | stats | where | version")
	fmt.Fprintln(e.Stderr, "  github push [--dry-run] [--repo=o/n]  mirror issues to GitHub")
	fmt.Fprintln(e.Stderr, "  sync --push|--pull|--all [--remote]   git push/pull (--dry-run)")
	fmt.Fprintln(e.Stderr, "  import <file.jsonl> | export [file]  JSONL interchange")
	fmt.Fprintln(e.Stderr, "  mcp                                  MCP server over stdio")
}

// notInitialized is the not-initialized contract: exit 3, this stderr.
func (e *Env) notInitialized() int {
	fmt.Fprintln(e.Stderr, "Error: "+bleat.ErrNotInitialized.Error())
	fmt.Fprintf(e.Stderr, "Hint: %s\n", bleat.NotInitializedHint)
	return 3
}

// fail reports a normal command error (exit 1).
func (e *Env) fail(err error) int {
	fmt.Fprintf(e.Stderr, "Error: %v\n", err)
	return 1
}

// failf reports a normal command error (exit 1).
func (e *Env) failf(format string, a ...any) int {
	fmt.Fprintf(e.Stderr, "Error: "+format+"\n", a...)
	return 1
}

// usagef reports a usage/flag error (exit 2).
func (e *Env) usagef(format string, a ...any) int {
	fmt.Fprintf(e.Stderr, "Error: "+format+"\n", a...)
	return 2
}

// load fetches one issue or reports the not-found error. It reads from the
// write target (canonical when managed) so write compositions see authoritative
// content.
func (e *Env) load(id string) (*store.Issue, bool) {
	ws, err := e.Store.WriteStore()
	if err != nil {
		e.fail(err)
		return nil, false
	}
	i, err := ws.Load(id)
	if err != nil {
		e.fail(err)
		return nil, false
	}
	return i, true
}

// exists reports whether id has a file in the write target.
func (e *Env) exists(id string) bool {
	ws, err := e.Store.WriteStore()
	if err != nil {
		return false
	}
	return ws.Exists(id)
}

// path returns the file that holds id in the write target (used by rollback).
func (e *Env) path(id string) string {
	ws, err := e.Store.WriteStore()
	if err != nil {
		return e.Store.Path(id)
	}
	return ws.Path(id)
}

// index loads the whole database and derives the read-time index (merging the
// canonical store when this store is canonical-managed).
func (e *Env) index() (*store.Index, bool) {
	ix, err := e.Store.Index()
	if err != nil {
		e.fail(err)
		return nil, false
	}
	return ix, true
}

func (e *Env) printJSON(s string) { fmt.Fprintln(e.Stdout, s) }

func (e *Env) cmdWhere() int {
	st, err := bleat.Resolve(e.Cwd)
	if err != nil {
		if errors.Is(err, store.ErrNotInitialized) {
			return e.notInitialized()
		}
		return e.fail(err)
	}
	cfg, err := st.Config()
	if err != nil {
		return e.fail(err)
	}
	issues, err := st.LoadAll()
	if err != nil {
		return e.fail(err)
	}
	mode, _ := bleat.DetectMode(st.Dir)
	if e.json {
		e.printJSON(store.WhereJSON(st.Dir, cfg.Prefix, len(issues), string(mode)))
		return 0
	}
	fmt.Fprintf(e.Stdout, "bleat store: %s (prefix: %s, %d issue(s), mode: %s)\n", st.Dir, cfg.Prefix, len(issues), mode)
	return 0
}

// parseIntFlag parses an optional integer flag.
func parseIntFlag(f *flags, name string) (*int, error) {
	raw := f.last(name)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid --%s value %q", name, f.last(name))
	}
	return &n, nil
}
