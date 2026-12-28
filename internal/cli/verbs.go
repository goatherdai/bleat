package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

func (e *Env) cmdInit(f *flags, operands []string) int {
	remote := f.last("remote")
	// BLEAT_DIR names the store directly and WINS ABSOLUTELY (the discovery
	// principle, applied to init): a pointer at the cwd's repo root must not
	// hijack an init aimed at another store — the dogfood migration caught
	// exactly that (running tests from a nested-mode repo with BLEAT_DIR set).
	bleatDir := strings.TrimSpace(os.Getenv("BLEAT_DIR"))
	if bleatDir != "" && (remote != "" || f.last("dir") != "") {
		return e.usagef("--remote/--dir conflict with BLEAT_DIR (which already names the store)")
	}
	// Nested mode: --remote creates it; an existing pointer at the code-repo
	// root makes plain `bleat init` (re)materialize the issues repo checkout.
	nested := remote != ""
	if !nested && bleatDir == "" {
		repoRoot := ""
		if e.Cwd != "" {
			repoRoot = git.MainWorktree(e.Cwd)
		}
		if repoRoot != "" && store.PointerExists(repoRoot) {
			nested = true
		}
	}
	dir := f.last("dir")
	if nested && dir != "" {
		return e.usagef("--dir is not valid in nested mode (the store materializes at the code repo root)")
	}
	prefix := f.last("prefix")
	if prefix == "" && len(operands) > 0 {
		prefix = operands[0]
	}
	trackMemories := f.truthy("track-memories") || f.truthy("track_memories")

	var st *bleat.Store
	var err error
	if nested {
		st, err = bleat.InitNested(e.Cwd, remote, prefix, trackMemories)
	} else {
		if dir == "" {
			dir = store.DefaultDir(e.Cwd)
		}
		st, err = bleat.InitWith(dir, prefix, trackMemories)
	}
	if err != nil {
		return e.fail(err)
	}
	cfg, err := st.Config()
	if err != nil {
		return e.fail(err)
	}
	if e.json {
		e.printJSON(store.InitJSON(st.Dir(), cfg.Prefix, cfg.TrackMemories))
		return 0
	}
	if nested {
		fmt.Fprintf(e.Stdout, "Initialized nested bleat store at %s (prefix: %s, remote: %s)\n",
			st.Dir(), cfg.Prefix, pointerRemoteOr(e.Cwd, "(unset)"))
		return 0
	}
	fmt.Fprintf(e.Stdout, "Initialized bleat store at %s (prefix: %s)\n", st.Dir(), cfg.Prefix)
	if !nested && bleatDir == "" && git.MainWorktree(e.Cwd) != "" {
		fmt.Fprintf(e.Stdout, "tip: inside a git repo, 'bleat init --remote <url>' creates the nested issues repo (git-native sync)\n")
	}
	return 0
}

// pointerRemoteOr reads the nested pointer's remote for init's success text.
func pointerRemoteOr(cwd, fallback string) string {
	repoRoot := git.MainWorktree(cwd)
	if repoRoot == "" {
		return fallback
	}
	if p, err := store.ReadPointer(repoRoot); err == nil && p.Remote != "" {
		return p.Remote
	}
	return fallback
}

func (e *Env) cmdCreate(f *flags, operands []string) int {
	title := f.last("title")
	if title == "" && len(operands) > 0 {
		title = operands[0]
	}
	if strings.TrimSpace(title) == "" {
		return e.usagef("title required")
	}
	cfg, err := e.Store.Config()
	if err != nil {
		return e.fail(err)
	}
	prio, err := parseIntFlag(f, "priority")
	if err != nil {
		return e.usagef("%v", err)
	}
	if prio != nil && (*prio < 0 || *prio > 4) {
		return e.usagef("priority must be 0-4")
	}
	providedID := strings.TrimSpace(f.last("id"))
	var forward, reverse []bleat.DepSpec
	for _, raw := range f.all("deps") {
		spec := bleat.ParseDepSpec(raw)
		if spec.ID == "" || spec.ID == providedID {
			continue
		}
		if _, err := store.ValidateDepType(spec.Type); err != nil {
			return e.usagef("%v", err)
		}
		if !e.exists(spec.ID) {
			return e.failf("unknown dependency target: %s", spec.ID)
		}
		if spec.Reverse {
			reverse = append(reverse, spec)
		} else {
			forward = append(forward, spec)
		}
	}
	id := providedID
	reserved := false
	if id == "" {
		id, err = e.Store.NewID(cfg.Prefix)
		if err != nil {
			return e.fail(err)
		}
		reserved = true
	} else if e.exists(id) {
		return e.failf("issue %s already exists", id)
	}
	now := time.Now()
	iss := &store.Issue{
		ID:          id,
		Title:       title,
		Description: f.last("description"),
		Design:      f.last("design"),
		Acceptance:  f.last("acceptance"),
		Status:      store.StatusOpen,
		Priority:    2,
		IssueType:   "task",
		Assignee:    f.last("assignee"),
		Owner:       f.last("owner"),
		ExternalRef: f.last("external-ref"),
		CreatedAt:   store.NewT(now),
		CreatedBy:   e.Actor,
		UpdatedAt:   store.NewT(now),
		Labels:      store.NormalizeLabels(f.all("labels")),
	}
	if prio != nil {
		iss.Priority = *prio
	}
	if t := f.last("type"); t != "" {
		iss.IssueType = t
	}
	if est := strings.TrimSpace(f.last("estimate")); est != "" {
		n, err := strconv.Atoi(est)
		if err != nil || n < 0 {
			return e.usagef("invalid --estimate value %q", est)
		}
		if n > 0 {
			iss.EstimatedMinutes = &n
		}
	}
	for _, spec := range forward {
		iss.AddDependency(store.Dependency{
			DependsOnID: spec.ID, Type: spec.Type,
			CreatedAt: store.NewT(now), CreatedBy: e.Actor,
		})
	}
	rollback := func() {
		if reserved {
			_ = os.Remove(e.path(id))
		}
	}
	if err := e.Store.Save(iss); err != nil {
		rollback()
		return e.fail(err)
	}
	for _, spec := range reverse {
		other, ok := e.load(spec.ID)
		if !ok {
			rollback()
			return 1
		}
		if other.AddDependency(store.Dependency{
			DependsOnID: id, Type: store.DepBlocks,
			CreatedAt: store.NewT(now), CreatedBy: e.Actor,
		}) {
			if err := e.Store.Save(other); err != nil {
				rollback()
				return e.fail(err)
			}
		}
	}
	if code := e.commitWrite("bleat: create " + id); code != 0 {
		return code
	}
	if e.json {
		ix, ok := e.index()
		if !ok {
			return 1
		}
		if i2, found := ix.Get(id); found {
			iss = i2
		}
		e.printJSON(store.IssueJSON(iss, ix))
		return 0
	}
	fmt.Fprintf(e.Stdout, "%s\n", iss.ID)
	return 0
}

func (e *Env) cmdShow(f *flags, operands []string) int {
	ids := operandIDs(operands)
	if len(ids) == 0 {
		return e.usagef("show needs an issue id")
	}
	ix, ok := e.index()
	if !ok {
		return 1
	}
	var out []*store.Issue
	for _, id := range ids {
		i, found := ix.Get(id)
		if !found {
			return e.failf("issue not found: %s", id)
		}
		out = append(out, i)
	}
	if e.json {
		e.printJSON(store.ShowJSON(out, ix))
		return 0
	}
	for _, i := range out {
		printIssueLine(e, i)
		if i.Description != "" {
			fmt.Fprintf(e.Stdout, "  %s\n", i.Description)
		}
		for _, d := range i.Dependencies {
			fmt.Fprintf(e.Stdout, "  %s: %s\n", d.Type, d.DependsOnID)
		}
	}
	return 0
}

// printIssuesJSON selects the full issue envelope or the lean --summary shape
// for list-shaped verbs. Non-JSON output is already a one-line summary.
func (e *Env) printIssuesJSON(f *flags, issues []*store.Issue, ix *store.Index) {
	if f.truthy("summary") {
		e.printJSON(store.IssuesSummaryJSON(issues, ix))
		return
	}
	e.printJSON(store.IssuesJSON(issues, ix))
}

func (e *Env) cmdList(f *flags) int {
	ix, ok := e.index()
	if !ok {
		return 1
	}
	flt, err := e.filterFrom(f, false)
	if err != nil {
		return e.usagef("%v", err)
	}
	issues := ix.List(flt)
	if e.json {
		e.printIssuesJSON(f, issues, ix)
		return 0
	}
	for _, i := range issues {
		printIssueLine(e, i)
	}
	return 0
}

func (e *Env) cmdReady(f *flags) int {
	ix, ok := e.index()
	if !ok {
		return 1
	}
	flt, err := e.filterFrom(f, true)
	if err != nil {
		return e.usagef("%v", err)
	}
	val, present, err := limitFrom(f)
	if err != nil {
		return e.usagef("%v", err)
	}
	// The cap is the facade's ONE shared predicate (bleat.CapReady, fed by
	// bleat.ReadyDefaultLimit): an explicit 0 lifts it, exactly like the
	// old capped flag. limitFrom above keeps the CLI's flag-worded error.
	limit := bleat.ReadyDefaultLimit
	if present {
		limit = val
	}
	flt.Limit = 0
	all := ix.ListReady(flt)
	shown := bleat.CapReady(all, limit)
	if len(shown) < len(all) {
		fmt.Fprintf(e.Stderr, "Showing %d of %d ready issues. Use --limit 0 for all.\n", len(shown), len(all))
	}
	if e.json {
		e.printIssuesJSON(f, shown, ix)
		return 0
	}
	for _, i := range shown {
		printIssueLine(e, i)
	}
	return 0
}

func (e *Env) cmdBlocked(f *flags) int {
	ix, ok := e.index()
	if !ok {
		return 1
	}
	issues := ix.Blocked()
	if e.json {
		e.printIssuesJSON(f, issues, ix)
		return 0
	}
	for _, i := range issues {
		fmt.Fprintf(e.Stdout, "%s  %s  blocked by %s\n", i.ID, i.Title, strings.Join(ix.Blockers(i.ID), ","))
	}
	return 0
}

// operandIDs splits operands on commas into a flat id list.
func operandIDs(operands []string) []string {
	var out []string
	for _, raw := range operands {
		for _, id := range strings.Split(raw, ",") {
			id = strings.TrimSpace(id)
			if id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

func idArg(operands []string) string {
	if len(operands) == 0 {
		return ""
	}
	return strings.TrimSpace(operands[0])
}

func textArg(operands []string, from int) string {
	if len(operands) <= from {
		return ""
	}
	return strings.TrimSpace(strings.Join(operands[from:], " "))
}

// limitFrom parses the shared --limit flag: absent → (0,false,nil); present 0
// means unlimited; a non-numeric or negative value is an error the caller maps
// to exit 2. One parser so every verb agrees on the contract.
func limitFrom(f *flags) (int, bool, error) {
	if !f.present("limit") {
		return 0, false, nil
	}
	raw := strings.TrimSpace(f.last("limit"))
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, true, fmt.Errorf("invalid --limit value %q", f.last("limit"))
	}
	return n, true, nil
}
