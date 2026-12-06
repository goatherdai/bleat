package store

import (
	"hash/fnv"
	"strconv"
)

// ArrayOpts selects which optional blocks an array envelope carries, matching
// the per-verb shapes captured from bd 1.3.1.
type ArrayOpts struct {
	Counts    bool // dependency_count / dependent_count / comment_count
	Revision  bool // show only: "revision"
	Lease     bool // update --claim compat shims
	Enrich    bool // show / dep list: dependencies as nested issues
	BlockedBy bool // blocked: minimal shape + blocked_by
}

// leaseWindow is the compat-only claim lease billy v1 does not implement.
const leaseWindow = 5 * 60 // 1e9 * 5min in nanoseconds below

// Revision is a deterministic content hash of the stored bytes, rendered as a
// signed int64 string the way bd renders its revision counter.
func Revision(i *Issue) string {
	h := fnv.New64a()
	h.Write(StoredBytes(i))
	return strconv.FormatInt(int64(h.Sum64()), 10)
}

// issueKV renders the shared array-element shape in bd's fixed key order.
func issueKV(i *Issue, ix *Index, opt ArrayOpts) []kv {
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
	o = addKV(o, "created_at", jsonStr(i.CreatedAt.Sec()), !i.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(i.CreatedBy), i.CreatedBy != "")
	o = addKV(o, "updated_at", jsonStr(i.UpdatedAt.Sec()), !i.UpdatedAt.IsZero())
	o = addKV(o, "started_at", jsonStr(i.StartedAt.Sec()), !i.StartedAt.IsZero())
	if opt.Lease && !i.StartedAt.IsZero() {
		o = addKV(o, "lease_expires_at", jsonStr(i.StartedAt.Plus(leaseWindow*1e9).Sec()), true)
		o = addKV(o, "heartbeat_at", jsonStr(i.StartedAt.Sec()), true)
	}
	o = addKV(o, "closed_at", jsonStr(i.ClosedAt.Sec()), !i.ClosedAt.IsZero())
	o = addKV(o, "close_reason", jsonStr(i.CloseReason), i.CloseReason != "")
	o = addKV(o, "external_ref", jsonStr(i.ExternalRef), i.ExternalRef != "")
	o = addKV(o, "labels", jsonStrs(i.Labels), len(i.Labels) > 0)
	if len(i.Dependencies) > 0 {
		if opt.Enrich {
			o = addKV(o, "dependencies", renderList(enrichedDeps(i, ix), false, 0), true)
		} else {
			deps := make([][]kv, 0, len(i.Dependencies))
			for _, d := range i.Dependencies {
				deps = append(deps, rawDepKV(i.ID, d))
			}
			o = addKV(o, "dependencies", renderList(deps, false, 0), true)
		}
	}
	if opt.Counts {
		o = addKV(o, "dependency_count", jsonInt(ix.DependencyCount(i.ID)), true)
		o = addKV(o, "dependent_count", jsonInt(ix.DependentCount(i.ID)), true)
		o = addKV(o, "comment_count", jsonInt(ix.CommentCount(i.ID)), true)
	}
	if opt.Revision {
		o = addKV(o, "revision", jsonStr(Revision(i)), true)
		o = addKV(o, "comments_omitted", jsonBool(len(i.Comments) > 0), len(i.Comments) > 0)
	}
	return o
}

// enrichedDeps renders dependencies as nested issue objects (show, dep list).
func enrichedDeps(i *Issue, ix *Index) [][]kv {
	out := make([][]kv, 0, len(i.Dependencies))
	for _, d := range i.Dependencies {
		target, ok := ix.Get(d.DependsOnID)
		if !ok {
			out = append(out, []kv{{k: "id", v: jsonStr(d.DependsOnID)}, {k: "dependency_type", v: jsonStr(d.Type)}})
			continue
		}
		out = append(out, nestedIssueKV(target, d.Type))
	}
	return out
}

// nestedIssueKV is a full issue body without its own edges or counts.
func nestedIssueKV(i *Issue, depType string) []kv {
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
	o = addKV(o, "created_at", jsonStr(i.CreatedAt.Sec()), !i.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(i.CreatedBy), i.CreatedBy != "")
	o = addKV(o, "updated_at", jsonStr(i.UpdatedAt.Sec()), !i.UpdatedAt.IsZero())
	o = addKV(o, "started_at", jsonStr(i.StartedAt.Sec()), !i.StartedAt.IsZero())
	o = addKV(o, "closed_at", jsonStr(i.ClosedAt.Sec()), !i.ClosedAt.IsZero())
	o = addKV(o, "close_reason", jsonStr(i.CloseReason), i.CloseReason != "")
	o = addKV(o, "external_ref", jsonStr(i.ExternalRef), i.ExternalRef != "")
	o = addKV(o, "labels", jsonStrs(i.Labels), len(i.Labels) > 0)
	o = addKV(o, "dependency_type", jsonStr(depType), depType != "")
	return o
}

// blockedKV is the minimal shape `billy blocked --json` emits.
func blockedKV(i *Issue, ix *Index) []kv {
	var o []kv
	o = addKV(o, "id", jsonStr(i.ID), i.ID != "")
	o = addKV(o, "title", jsonStr(i.Title), i.Title != "")
	o = addKV(o, "description", jsonStr(i.Description), i.Description != "")
	o = addKV(o, "status", jsonStr(i.Status), i.Status != "")
	o = addKV(o, "priority", jsonInt(i.Priority), true)
	o = addKV(o, "issue_type", jsonStr(i.IssueType), i.IssueType != "")
	o = addKV(o, "created_at", jsonStr(i.CreatedAt.Sec()), !i.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(i.CreatedBy), i.CreatedBy != "")
	o = addKV(o, "updated_at", jsonStr(i.UpdatedAt.Sec()), !i.UpdatedAt.IsZero())
	blockers := ix.Blockers(i.ID)
	o = addKV(o, "blocked_by_count", jsonInt(len(blockers)), true)
	o = addKV(o, "blocked_by", jsonStrs(blockers), true)
	return o
}

// IssuesJSON renders an array envelope.
func IssuesJSON(issues []*Issue, ix *Index, opt ArrayOpts) string {
	items := make([][]kv, 0, len(issues))
	for _, i := range issues {
		if opt.BlockedBy {
			items = append(items, blockedKV(i, ix))
			continue
		}
		items = append(items, issueKV(i, ix, opt))
	}
	return renderList(items, false, 0)
}

// DepListJSON renders `billy dep list` output: the other side of each edge.
func DepListJSON(i *Issue, ix *Index) string {
	items := enrichedDeps(i, ix)
	return renderList(items, false, 0)
}

// CreateJSON renders the create envelope: ONE object, alphabetical keys,
// nanosecond timestamps, schema_version last per alphabetical order.
func CreateJSON(i *Issue) string {
	var o []kv
	o = addKV(o, "acceptance_criteria", jsonStr(i.Acceptance), i.Acceptance != "")
	o = addKV(o, "assignee", jsonStr(i.Assignee), i.Assignee != "")
	o = addKV(o, "closed_at", jsonStr(i.ClosedAt.Nano()), !i.ClosedAt.IsZero())
	o = addKV(o, "close_reason", jsonStr(i.CloseReason), i.CloseReason != "")
	if len(i.Comments) > 0 {
		comments := make([][]kv, 0, len(i.Comments))
		for _, c := range i.Comments {
			comments = append(comments, commentKV(c))
		}
		o = addKV(o, "comments", renderList(comments, false, 0), true)
	}
	o = addKV(o, "created_at", jsonStr(i.CreatedAt.Nano()), !i.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(i.CreatedBy), i.CreatedBy != "")
	if len(i.Dependencies) > 0 {
		deps := make([][]kv, 0, len(i.Dependencies))
		for _, d := range i.Dependencies {
			deps = append(deps, rawDepKV(i.ID, d))
		}
		o = addKV(o, "dependencies", renderList(deps, false, 0), true)
	}
	o = addKV(o, "description", jsonStr(i.Description), i.Description != "")
	o = addKV(o, "design", jsonStr(i.Design), i.Design != "")
	if i.EstimatedMinutes != nil {
		o = addKV(o, "estimated_minutes", jsonInt(*i.EstimatedMinutes), true)
	}
	o = addKV(o, "external_ref", jsonStr(i.ExternalRef), i.ExternalRef != "")
	o = addKV(o, "id", jsonStr(i.ID), i.ID != "")
	o = addKV(o, "issue_type", jsonStr(i.IssueType), i.IssueType != "")
	o = addKV(o, "labels", jsonStrs(i.Labels), len(i.Labels) > 0)
	o = addKV(o, "metadata", metaKV(i.Metadata), len(i.Metadata) > 0)
	o = addKV(o, "notes", jsonStr(i.Notes), i.Notes != "")
	o = addKV(o, "owner", jsonStr(i.Owner), i.Owner != "")
	o = addKV(o, "priority", jsonInt(i.Priority), true)
	o = addKV(o, "schema_version", jsonInt(SchemaVersion), true)
	o = addKV(o, "started_at", jsonStr(i.StartedAt.Nano()), !i.StartedAt.IsZero())
	o = addKV(o, "status", jsonStr(i.Status), i.Status != "")
	o = addKV(o, "title", jsonStr(i.Title), i.Title != "")
	o = addKV(o, "updated_at", jsonStr(i.UpdatedAt.Nano()), !i.UpdatedAt.IsZero())
	return renderObject(o, false, 0)
}

// CommentJSON renders the comment envelope: one object, alphabetical keys.
func CommentJSON(issueID string, c Comment) string {
	var o []kv
	o = addKV(o, "author", jsonStr(c.Author), c.Author != "")
	o = addKV(o, "created_at", jsonStr(c.CreatedAt.Sec()), !c.CreatedAt.IsZero())
	o = addKV(o, "id", jsonStr(c.ID), c.ID != "")
	o = addKV(o, "issue_id", jsonStr(issueID), issueID != "")
	o = addKV(o, "schema_version", jsonInt(SchemaVersion), true)
	o = addKV(o, "text", jsonStr(c.Text), c.Text != "")
	return renderObject(o, false, 0)
}

// CommentsJSON renders `billy comments --json`: chronological array.
func CommentsJSON(issueID string, cs []Comment) string {
	items := make([][]kv, 0, len(cs))
	for _, c := range cs {
		var o []kv
		o = addKV(o, "id", jsonStr(c.ID), c.ID != "")
		o = addKV(o, "issue_id", jsonStr(issueID), issueID != "")
		o = addKV(o, "author", jsonStr(c.Author), c.Author != "")
		o = addKV(o, "text", jsonStr(c.Text), c.Text != "")
		o = addKV(o, "created_at", jsonStr(c.CreatedAt.Sec()), !c.CreatedAt.IsZero())
		items = append(items, o)
	}
	return renderList(items, false, 0)
}

// StatsJSON renders the stats envelope; alphabetical inside summary.
func StatsJSON(st Stats) string {
	var o []kv
	o = addKV(o, "average_lead_time_hours", jsonInt(0), true)
	o = addKV(o, "blocked_issues", jsonInt(st.Blocked), true)
	o = addKV(o, "closed_issues", jsonInt(st.Closed), true)
	o = addKV(o, "deferred_issues", jsonInt(0), true)
	o = addKV(o, "epics_eligible_for_closure", jsonInt(0), true)
	o = addKV(o, "in_progress_issues", jsonInt(st.InProgress), true)
	o = addKV(o, "open_issues", jsonInt(st.Open), true)
	o = addKV(o, "pinned_issues", jsonInt(0), true)
	o = addKV(o, "ready_issues", jsonInt(st.Ready), true)
	o = addKV(o, "total_issues", jsonInt(st.Total), true)
	var top []kv
	top = addKV(top, "schema_version", jsonInt(SchemaVersion), true)
	top = addKV(top, "summary", renderObject(o, false, 0), true)
	return renderObject(top, false, 0)
}
