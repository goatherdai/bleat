package store

import (
	"hash/fnv"
	"sort"
	"strconv"
)

// Revision is a deterministic content hash of the stored bytes (FNV-64) as a
// signed int64 string — a content digest for CAS.
func Revision(i *Issue) string {
	h := fnv.New64a()
	h.Write(StoredBytes(i))
	return strconv.FormatInt(int64(h.Sum64()), 10)
}

// sortKV orders members alphabetically and stably. Stability keeps tie order
// deterministic; a duplicate member name is impossible by construction, since
// every known key is added once and the preserved (Extra) tail is never emitted
// in an envelope, so the alphabetical result is also duplicate-free.
func sortKV(o []kv) { sort.SliceStable(o, func(a, b int) bool { return o[a].k < o[b].k }) }

// issueKV is THE issue object: stored fields (omitted when empty) plus the six
// derived fields that are ALWAYS present. includeComments is the only view
// difference (show includes the array; list-shaped verbs omit it).
func issueKV(i *Issue, ix *Index, includeComments bool) []kv {
	var o []kv
	o = addKV(o, "id", jsonStr(i.ID), i.ID != "")
	o = addKV(o, "title", jsonStr(i.Title), i.Title != "")
	o = addKV(o, "description", jsonStr(i.Description), i.Description != "")
	o = addKV(o, "design", jsonStr(i.Design), i.Design != "")
	o = addKV(o, "acceptance_criteria", jsonStr(i.Acceptance), i.Acceptance != "")
	o = addKV(o, "notes", jsonStr(i.Notes), i.Notes != "")
	o = addKV(o, "status", jsonStr(i.Status), i.Status != "")
	o = addKV(o, "priority", jsonInt(i.Priority), true)
	o = addKV(o, "issue_type", jsonStr(i.IssueType), i.IssueType != "")
	o = addKV(o, "assignee", jsonStr(i.Assignee), i.Assignee != "")
	o = addKV(o, "owner", jsonStr(i.Owner), i.Owner != "")
	o = addKV(o, "created_at", jsonStr(i.CreatedAt.Nano()), !i.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(i.CreatedBy), i.CreatedBy != "")
	o = addKV(o, "updated_at", jsonStr(i.UpdatedAt.Nano()), !i.UpdatedAt.IsZero())
	o = addKV(o, "started_at", jsonStr(i.StartedAt.Nano()), !i.StartedAt.IsZero())
	o = addKV(o, "closed_at", jsonStr(i.ClosedAt.Nano()), !i.ClosedAt.IsZero())
	o = addKV(o, "close_reason", jsonStr(i.CloseReason), i.CloseReason != "")
	o = addKV(o, "external_ref", jsonStr(i.ExternalRef), i.ExternalRef != "")
	o = addKV(o, "labels", jsonStrs(i.Labels), len(i.Labels) > 0)
	if i.EstimatedMinutes != nil {
		o = addKV(o, "estimated_minutes", jsonInt(*i.EstimatedMinutes), true)
	}
	if len(i.Metadata) > 0 {
		o = addKV(o, "metadata", metaKV(i.Metadata), true)
	}
	if len(i.Dependencies) > 0 {
		deps := make([][]kv, 0, len(i.Dependencies))
		for _, d := range i.Dependencies {
			deps = append(deps, depEdgeKV(d.DependsOnID, d))
		}
		o = addKV(o, "dependencies", renderList(deps, false, 0), true)
	}
	if includeComments && len(i.Comments) > 0 {
		cs := make([][]kv, 0, len(i.Comments))
		for _, c := range i.Comments {
			cs = append(cs, commentKV(c, i.ID))
		}
		o = addKV(o, "comments", renderList(cs, false, 0), true)
	}
	// API.md: migration-preserved unknown fields live ONLY in stored files and
	// export — they are NEVER emitted in a CLI envelope.
	// Derived fields: ALWAYS present, never stored.
	o = addKV(o, "is_blocked", jsonBool(ix.IsBlocked(i.ID)), true)
	o = addKV(o, "blocked_by", jsonStrs(ix.Blockers(i.ID)), true)
	o = addKV(o, "dependency_count", jsonInt(ix.DependencyCount(i.ID)), true)
	o = addKV(o, "dependent_count", jsonInt(ix.DependentCount(i.ID)), true)
	o = addKV(o, "comment_count", jsonInt(ix.CommentCount(i.ID)), true)
	o = addKV(o, "revision", jsonStr(Revision(i)), true)
	sortKV(o)
	return o
}

// depEdgeKV is the ONE dependency representation: the stored edge fields.
func depEdgeKV(dependsOn string, d Dependency) []kv {
	var o []kv
	o = addKV(o, "depends_on_id", jsonStr(dependsOn), dependsOn != "")
	o = addKV(o, "type", jsonStr(d.Type), d.Type != "")
	o = addKV(o, "created_at", jsonStr(d.CreatedAt.Nano()), !d.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(d.CreatedBy), d.CreatedBy != "")
	sortKV(o)
	return o
}

// IssueJSON renders one issue object (create/update/note/show element).
func IssueJSON(i *Issue, ix *Index) string {
	return renderObject(issueKV(i, ix, true), false, 0)
}

// IssuesJSON renders a list-shaped array; comments omitted (the view rule).
func IssuesJSON(issues []*Issue, ix *Index) string {
	items := make([][]kv, 0, len(issues))
	for _, i := range issues {
		items = append(items, issueKV(i, ix, false))
	}
	return renderList(items, false, 0)
}

// ShowJSON renders the show array: every element carries its comments.
func ShowJSON(issues []*Issue, ix *Index) string {
	items := make([][]kv, 0, len(issues))
	for _, i := range issues {
		items = append(items, issueKV(i, ix, true))
	}
	return renderList(items, false, 0)
}

// DepListJSON renders every edge touching i, both directions.
func DepListJSON(i *Issue, all []*Issue) string {
	items := make([][]kv, 0, len(i.Dependencies))
	for _, d := range i.Dependencies {
		items = append(items, depListEdge(d.DependsOnID, d, "depends-on"))
	}
	for _, other := range all {
		if other.ID == i.ID {
			continue
		}
		for _, d := range other.Dependencies {
			if d.DependsOnID == i.ID {
				items = append(items, depListEdge(other.ID, d, "dependent"))
			}
		}
	}
	return renderList(items, false, 0)
}

func depListEdge(other string, d Dependency, dir string) []kv {
	o := depEdgeKV(other, d)
	o = append(o, kv{k: "direction", v: jsonStr(dir)})
	sortKV(o)
	return o
}

// DepResult reports the ACHIEVED outcome of a dep add/remove. Type names the
// single canonical edge type involved (or the normalized filter on an
// unchanged typed remove, or "" when no type applies); Types lists every
// canonical type actually written, sorted and unique, and is empty on
// unchanged. Rendering via DepActionResultJSON never claims a type the edge(s)
// did not have.
type DepResult struct {
	Action string
	Type   string
	Types  []string
}

// DepActionJSON is the dep add/remove result with a caller-supplied type.
func DepActionJSON(issueID, dependsOn, typ, action string) string {
	var o []kv
	o = addKV(o, "issue_id", jsonStr(issueID), true)
	o = addKV(o, "depends_on_id", jsonStr(dependsOn), true)
	o = addKV(o, "type", jsonStr(typ), typ != "")
	o = addKV(o, "action", jsonStr(action), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// DepActionResultJSON renders the achieved dep action: `type` is the actual
// canonical edge type when one type is involved, `types` is the sorted array of
// all affected types when more than one edge type was removed, and neither
// field appears when no type applies (an absent any-type remove).
func DepActionResultJSON(issueID, dependsOn string, res DepResult) string {
	typ := res.Type
	if len(res.Types) == 1 {
		typ = res.Types[0]
	}
	var o []kv
	o = addKV(o, "issue_id", jsonStr(issueID), true)
	o = addKV(o, "depends_on_id", jsonStr(dependsOn), true)
	o = addKV(o, "action", jsonStr(res.Action), true)
	o = addKV(o, "type", jsonStr(typ), typ != "" && len(res.Types) <= 1)
	if len(res.Types) > 1 {
		o = addKV(o, "types", jsonStrs(res.Types), true)
	}
	sortKV(o)
	return renderObject(o, false, 0)
}

// IssuesSummaryJSON renders lean list-shaped envelopes for machine consumers:
// identity, sortable state fields, labels, timestamps and derived counts —
// without prose (description/design/acceptance/notes), edges, comments,
// metadata.sync transport bookkeeping or revision.
func IssuesSummaryJSON(issues []*Issue, ix *Index) string {
	items := make([][]kv, 0, len(issues))
	for _, i := range issues {
		var o []kv
		o = addKV(o, "id", jsonStr(i.ID), i.ID != "")
		o = addKV(o, "title", jsonStr(i.Title), i.Title != "")
		o = addKV(o, "status", jsonStr(i.Status), i.Status != "")
		o = addKV(o, "priority", jsonInt(i.Priority), true)
		o = addKV(o, "issue_type", jsonStr(i.IssueType), i.IssueType != "")
		o = addKV(o, "assignee", jsonStr(i.Assignee), i.Assignee != "")
		o = addKV(o, "labels", jsonStrs(i.Labels), len(i.Labels) > 0)
		o = addKV(o, "created_at", jsonStr(i.CreatedAt.Nano()), !i.CreatedAt.IsZero())
		o = addKV(o, "updated_at", jsonStr(i.UpdatedAt.Nano()), !i.UpdatedAt.IsZero())
		o = addKV(o, "is_blocked", jsonBool(ix.IsBlocked(i.ID)), true)
		o = addKV(o, "dependency_count", jsonInt(ix.DependencyCount(i.ID)), true)
		o = addKV(o, "dependent_count", jsonInt(ix.DependentCount(i.ID)), true)
		o = addKV(o, "comment_count", jsonInt(ix.CommentCount(i.ID)), true)
		sortKV(o)
		items = append(items, o)
	}
	return renderList(items, false, 0)
}

// CommentJSON renders one comment object for `bleat comment`.
func CommentJSON(issueID string, c Comment) string {
	o := commentKV(c, issueID)
	sortKV(o)
	return renderObject(o, false, 0)
}

// CommentsJSON renders the comments array.
func CommentsJSON(issueID string, cs []Comment) string {
	items := make([][]kv, 0, len(cs))
	for _, c := range cs {
		o := commentKV(c, issueID)
		sortKV(o)
		items = append(items, o)
	}
	return renderList(items, false, 0)
}

// InitJSON renders the init result.
func InitJSON(path, prefix string, trackMemories bool) string {
	var o []kv
	o = addKV(o, "path", jsonStr(path), true)
	o = addKV(o, "prefix", jsonStr(prefix), true)
	o = addKV(o, "track_memories", jsonBool(trackMemories), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// WhereJSON renders the where result. mode names the store's relation to
// its code repo: nested | legacy | file-only (additive documented field,
// docs/API.md).
func WhereJSON(path, prefix string, issueCount int, mode string) string {
	var o []kv
	o = addKV(o, "issue_count", jsonInt(issueCount), true)
	o = addKV(o, "mode", jsonStr(mode), true)
	o = addKV(o, "path", jsonStr(path), true)
	o = addKV(o, "prefix", jsonStr(prefix), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// ImportJSON renders the import result.
func ImportJSON(imported, skipped int) string {
	var o []kv
	o = addKV(o, "imported", jsonInt(imported), true)
	o = addKV(o, "skipped", jsonInt(skipped), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// StatsJSON renders {"summary":{...}}.
func StatsJSON(st Stats) string {
	var s []kv
	s = addKV(s, "blocked", jsonInt(st.Blocked), true)
	s = addKV(s, "closed", jsonInt(st.Closed), true)
	s = addKV(s, "in_progress", jsonInt(st.InProgress), true)
	s = addKV(s, "open", jsonInt(st.Open), true)
	s = addKV(s, "ready", jsonInt(st.Ready), true)
	s = addKV(s, "total", jsonInt(st.Total), true)
	sortKV(s)
	var o []kv
	o = addKV(o, "summary", renderObject(s, false, 0), true)
	return renderObject(o, false, 0)
}

// RememberActionJSON renders remember: action is "created" or "updated".
func RememberActionJSON(existed bool, key, value string) string {
	action := "created"
	if existed {
		action = "updated"
	}
	var o []kv
	o = addKV(o, "action", jsonStr(action), true)
	o = addKV(o, "key", jsonStr(key), true)
	o = addKV(o, "value", jsonStr(value), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// RecallResultJSON renders recall with a real boolean.
func RecallResultJSON(found bool, key, value string) string {
	var o []kv
	o = addKV(o, "found", jsonBool(found), true)
	o = addKV(o, "key", jsonStr(key), true)
	o = addKV(o, "value", jsonStr(value), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// ForgetResultJSON renders forget with a real boolean.
func ForgetResultJSON(deleted bool, key string) string {
	var o []kv
	o = addKV(o, "deleted", jsonBool(deleted), true)
	o = addKV(o, "key", jsonStr(key), true)
	sortKV(o)
	return renderObject(o, false, 0)
}

// MemoriesArrayJSON renders memories as an ARRAY of objects (not a flat map).
func MemoriesArrayJSON(ms []*Memory) string {
	items := make([][]kv, 0, len(ms))
	for _, m := range ms {
		var o []kv
		o = addKV(o, "key", jsonStr(m.Key), true)
		o = addKV(o, "value", jsonStr(m.Value), true)
		o = addKV(o, "created_at", jsonStr(m.CreatedAt.Nano()), !m.CreatedAt.IsZero())
		o = addKV(o, "updated_at", jsonStr(m.UpdatedAt.Nano()), !m.UpdatedAt.IsZero())
		sortKV(o)
		items = append(items, o)
	}
	return renderList(items, false, 0)
}
