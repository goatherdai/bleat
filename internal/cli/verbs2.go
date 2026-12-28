package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/store"
)

// filterFrom builds a query filter from the list/ready flag vocabulary.
func (e *Env) filterFrom(f *flags, openOnly bool) (store.Filter, error) {
	flt := store.Filter{
		Statuses:      f.all("status"),
		Type:          f.last("type"),
		Assignee:      f.last("assignee"),
		NoAssignee:    f.truthy("no-assignee") || f.truthy("unassigned"),
		Labels:        f.all("labels"),
		LabelAny:      f.all("label-any"),
		TitleContains: f.last("title"),
		Parent:        f.last("parent"),
		Sort:          f.last("sort"),
	}
	val, present, err := limitFrom(f)
	if err != nil {
		return flt, err
	}
	if present {
		flt.Limit = val
	}
	prio, err := parseIntFlag(f, "priority")
	if err != nil {
		return flt, err
	}
	flt.Priority = prio
	// The empty-status default is the facade's ONE shared policy; a
	// caller-supplied status set wins inside both helpers.
	if openOnly {
		flt = bleat.DefaultReadyFilter(flt)
	} else {
		flt = bleat.DefaultListFilter(flt)
	}
	return flt, nil
}

func (e *Env) cmdUpdate(f *flags, operands []string) int {
	id := idArg(operands)
	if id == "" {
		return e.usagef("update needs an issue id")
	}
	iss, ok := e.load(id)
	if !ok {
		return 1
	}
	claim := f.truthy("claim")
	if claim && iss.IsClosed() {
		return e.failf("cannot claim closed issue %s", id)
	}
	now := time.Now()
	changed := false
	if v := f.last("status"); v != "" {
		if v != store.StatusOpen && v != store.StatusInProgress && v != store.StatusClosed {
			return e.usagef("invalid --status %q: use open, in_progress or closed", v)
		}
		iss.Status = v
		changed = true
	}
	if v, err := parseIntFlag(f, "priority"); err != nil {
		return e.usagef("%v", err)
	} else if v != nil {
		if *v < 0 || *v > 4 {
			return e.usagef("priority must be 0-4")
		}
		iss.Priority = *v
		changed = true
	}
	if f.present("title") && strings.TrimSpace(f.last("title")) == "" {
		return e.failf("title cannot be empty")
	}
	for name, dst := range map[string]*string{
		"assignee":     &iss.Assignee,
		"title":        &iss.Title,
		"description":  &iss.Description,
		"design":       &iss.Design,
		"acceptance":   &iss.Acceptance,
		"external-ref": &iss.ExternalRef,
	} {
		if f.present(name) {
			*dst = f.last(name)
			changed = true
		}
	}
	if v := f.last("notes"); v != "" {
		if iss.Notes == "" {
			iss.Notes = v
		} else {
			iss.Notes += "\n" + v
		}
		changed = true
	}
	if claim {
		changed = true
	}
	if !changed {
		return e.failf("nothing to update")
	}
	iss.UpdatedAt = store.NewT(now)
	if claim {
		if err := e.Store.Claim(iss, e.Actor, now); err != nil {
			return e.fail(err)
		}
	} else if err := e.Store.Save(iss); err != nil {
		return e.fail(err)
	}
	if code := e.commitWrite("bleat: update " + id); code != 0 {
		return code
	}
	ix, ok := e.index()
	if !ok {
		return 1
	}
	if e.json {
		e.printJSON(store.IssueJSON(iss, ix))
		return 0
	}
	printIssueLine(e, iss)
	return 0
}

func (e *Env) cmdClose(f *flags, operands []string) int {
	ids := operandIDs(operands)
	if len(ids) == 0 {
		return e.usagef("close needs an issue id")
	}
	for _, id := range ids {
		iss, ok := e.load(id)
		if !ok {
			return 1
		}
		if err := e.Store.CloseIssue(iss, f.last("reason"), time.Now()); err != nil {
			return e.fail(err)
		}
	}
	if code := e.commitWrite("bleat: close " + strings.Join(ids, ",")); code != 0 {
		return code
	}
	return e.renderStateChange(ids)
}

func (e *Env) cmdReopen(f *flags, operands []string) int {
	ids := operandIDs(operands)
	if len(ids) == 0 {
		return e.usagef("reopen needs an issue id")
	}
	for _, id := range ids {
		iss, ok := e.load(id)
		if !ok {
			return 1
		}
		if err := e.Store.Reopen(iss, time.Now()); err != nil {
			return e.fail(err)
		}
	}
	if code := e.commitWrite("bleat: reopen " + strings.Join(ids, ",")); code != 0 {
		return code
	}
	return e.renderStateChange(ids)
}

// renderStateChange emits the array of issue objects a close/reopen returns.
// Object verbs include comments (the view rule omits them only on list-shaped
// verbs), so this uses the show presenter, not the list one.
func (e *Env) renderStateChange(ids []string) int {
	ix, ok := e.index()
	if !ok {
		return 1
	}
	// The gather is the facade's ONE shared predicate (also used by the
	// MCP close/reopen tools), over the index this verb already loaded.
	out := bleat.StateChangeIssues(ix, ids)
	if e.json {
		e.printJSON(store.ShowJSON(out, ix))
		return 0
	}
	for _, i := range out {
		printIssueLine(e, i)
	}
	return 0
}

func (e *Env) cmdDep(f *flags, operands []string) int {
	if len(operands) < 2 {
		return e.usagef("usage: bleat dep add|remove|list <id> [<other-id>]")
	}
	sub, id := operands[0], operands[1]
	switch sub {
	case "add":
		if len(operands) < 3 {
			return e.usagef("usage: bleat dep add <id> <depends-on-id>")
		}
		iss, ok := e.load(id)
		if !ok {
			return 1
		}
		typ, err := store.ValidateDepType(f.last("type"))
		if err != nil {
			return e.usagef("%v", err)
		}
		target := operands[2]
		if !e.exists(target) {
			return e.failf("unknown dependency target: %s", target)
		}
		res := store.DepResult{Action: "unchanged", Type: store.DepEdgeType(iss, target)}
		if res.Type == "" && iss.AddDependency(store.Dependency{
			DependsOnID: target,
			Type:        typ,
			CreatedAt:   store.NewT(time.Now()),
			CreatedBy:   e.Actor,
		}) {
			res = store.DepResult{Type: typ, Types: []string{typ}, Action: "added"}
			iss.UpdatedAt = store.NewT(time.Now())
			if err := e.Store.Save(iss); err != nil {
				return e.fail(err)
			}
			if code := e.commitWrite("bleat: dep add " + id); code != 0 {
				return code
			}
		}
		if e.json {
			e.printJSON(store.DepActionResultJSON(id, target, res))
		}
		return 0
	case "remove":
		if len(operands) < 3 {
			return e.usagef("usage: bleat dep remove <id> <depends-on-id>")
		}
		iss, ok := e.load(id)
		if !ok {
			return 1
		}
		rmType := ""
		if raw := f.last("type"); raw != "" {
			var err error
			rmType, err = store.ValidateDepType(raw)
			if err != nil {
				return e.usagef("%v", err)
			}
		}
		target := operands[2]
		types := store.DepTypesToRemove(iss, target, rmType)
		res := store.DepResult{Type: rmType, Action: "unchanged"}
		if len(types) > 0 {
			res = store.DepResult{Types: types, Action: "removed"}
			if len(types) == 1 {
				res.Type = types[0]
			}
			if iss.RemoveDependency(target, rmType) {
				iss.UpdatedAt = store.NewT(time.Now())
				if err := e.Store.Save(iss); err != nil {
					return e.fail(err)
				}
				if code := e.commitWrite("bleat: dep remove " + id); code != 0 {
					return code
				}
			}
		}
		if e.json {
			e.printJSON(store.DepActionResultJSON(id, target, res))
		}
		return 0
	case "list":
		ix, ok := e.index()
		if !ok {
			return 1
		}
		iss, found := ix.Get(id)
		if !found {
			return e.failf("issue not found: %s", id)
		}
		if e.json {
			e.printJSON(store.DepListJSON(iss, ix.Issues))
			return 0
		}
		for _, d := range iss.Dependencies {
			e.printf("%s: %s\n", d.Type, d.DependsOnID)
		}
		return 0
	}
	return e.usagef("unknown dep subcommand %q", sub)
}

func (e *Env) cmdComment(f *flags, operands []string) int {
	id := idArg(operands)
	if id == "" {
		return e.usagef("comment needs an issue id")
	}
	text := textArg(operands, 1)
	if text == "" {
		return e.usagef("comment needs text")
	}
	iss, ok := e.load(id)
	if !ok {
		return 1
	}
	c := store.Comment{ID: store.NewUUID(), Author: e.Actor, Text: text, CreatedAt: store.NewT(time.Now())}
	iss.Comments = append(iss.Comments, c)
	iss.UpdatedAt = store.NewT(time.Now())
	if err := e.Store.Save(iss); err != nil {
		return e.fail(err)
	}
	if code := e.commitWrite("bleat: comment " + iss.ID); code != 0 {
		return code
	}
	if e.json {
		e.printJSON(store.CommentJSON(iss.ID, c))
		return 0
	}
	e.printf("✓ Comment added to %s\n", iss.ID)
	return 0
}

func (e *Env) cmdComments(f *flags, operands []string) int {
	id := idArg(operands)
	if id == "" {
		return e.usagef("comments needs an issue id")
	}
	iss, ok := e.load(id)
	if !ok {
		return 1
	}
	if e.json {
		e.printJSON(store.CommentsJSON(iss.ID, iss.Comments))
		return 0
	}
	for _, c := range iss.Comments {
		e.printf("%s  %s  %s\n", c.CreatedAt.Nano(), c.Author, c.Text)
	}
	return 0
}

func (e *Env) cmdNote(f *flags, operands []string) int {
	id := idArg(operands)
	if id == "" {
		return e.usagef("note needs an issue id")
	}
	text := textArg(operands, 1)
	if text == "" {
		return e.usagef("note needs text")
	}
	iss, ok := e.load(id)
	if !ok {
		return 1
	}
	if iss.Notes == "" {
		iss.Notes = text
	} else {
		iss.Notes += "\n" + text
	}
	iss.UpdatedAt = store.NewT(time.Now())
	if err := e.Store.Save(iss); err != nil {
		return e.fail(err)
	}
	if code := e.commitWrite("bleat: note " + iss.ID); code != 0 {
		return code
	}
	ix, ok := e.index()
	if !ok {
		return 1
	}
	if e.json {
		e.printJSON(store.IssueJSON(iss, ix))
		return 0
	}
	e.printf("✓ Note added to %s — %s\n", iss.ID, iss.Title)
	return 0
}

func (e *Env) cmdStats(f *flags) int {
	ix, ok := e.index()
	if !ok {
		return 1
	}
	st := ix.ComputeStats()
	if e.json {
		e.printJSON(store.StatsJSON(st))
		return 0
	}
	e.printf("total %d  open %d  in_progress %d  ready %d  blocked %d  closed %d\n",
		st.Total, st.Open, st.InProgress, st.Ready, st.Blocked, st.Closed)
	return 0
}

func (e *Env) cmdImport(f *flags, operands []string) int {
	path := f.last("file")
	if path == "" {
		path = idArg(operands)
	}
	if path == "" {
		return e.usagef("import needs a file path")
	}
	if f.truthy("dry-run") {
		plan, err := e.Store.PlanFile(path, os.Stdin)
		if err != nil {
			return e.fail(err)
		}
		if e.json {
			e.printJSON(store.ImportDryRunJSON(plan))
			return 0
		}
		e.printf("dry run: would import %d issue(s), skip %d, %d already exist\n",
			plan.WouldImport, plan.Skipped, plan.ExistingIDs)
		e.printf("normalization: blocked_by %d, parent_child %d, relates_to %d\n",
			plan.Normalization.BlockedBy, plan.Normalization.ParentChild, plan.Normalization.RelatesTo)
		if len(plan.UnknownFields) > 0 {
			keys := make([]string, 0, len(plan.UnknownFields))
			for k := range plan.UnknownFields {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				e.printf("unknown field %s: %d\n", k, plan.UnknownFields[k])
			}
		}
		return 0
	}
	res, err := e.Store.ImportFile(path, os.Stdin)
	if err != nil {
		return e.fail(err)
	}
	if code := e.commitWrite("bleat: import"); code != 0 {
		return code
	}
	if e.json {
		e.printJSON(store.ImportJSON(res.Imported, res.Skipped))
		return 0
	}
	e.printf("imported %d issue(s), skipped %d\n", res.Imported, res.Skipped)
	return 0
}

func (e *Env) cmdExport(f *flags, operands []string) int {
	out := f.last("output")
	if out == "" {
		out = idArg(operands)
	}
	if out == "" {
		n, err := e.Store.ExportJSONL(e.Stdout)
		if err != nil {
			return e.fail(err)
		}
		fmt.Fprintf(e.Stderr, "exported %d issue(s)\n", n)
		return 0
	}
	fh, err := os.Create(out)
	if err != nil {
		return e.fail(err)
	}
	defer fh.Close()
	n, err := e.Store.ExportJSONL(fh)
	if err != nil {
		return e.fail(err)
	}
	e.printf("exported %d issue(s) to %s\n", n, out)
	return 0
}
