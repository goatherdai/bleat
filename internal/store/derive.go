package store

import (
	"sort"
	"strings"
)

// Index is the read-time view over a full scan: reverse dependency edges and
// derived counters live here and are never persisted.
type Index struct {
	Issues     []*Issue
	byID       map[string]*Issue
	depCount   map[string]int
	dependents map[string][]string
	// location / needsSync carry canonical-store provenance, populated only
	// when the index was built from a merged local+canonical read (nil means
	// file-only, so no provenance is emitted).
	location  map[string]string // id -> "local" | "canonical" | "both"
	needsSync map[string]bool   // id -> true when canonical-only or divergent
}

// NewIndex derives lookup tables from a set of issues.
func NewIndex(issues []*Issue) *Index {
	ix := &Index{
		Issues:     issues,
		byID:       make(map[string]*Issue, len(issues)),
		depCount:   make(map[string]int, len(issues)),
		dependents: make(map[string][]string, len(issues)),
	}
	for _, i := range issues {
		ix.byID[i.ID] = i
	}
	for _, i := range issues {
		for _, d := range i.Dependencies {
			ix.depCount[i.ID]++
			ix.dependents[d.DependsOnID] = append(ix.dependents[d.DependsOnID], i.ID)
		}
	}
	return ix
}

// Get returns the issue with id.
func (ix *Index) Get(id string) (*Issue, bool) {
	i, ok := ix.byID[id]
	return i, ok
}

// HasProvenance reports whether this index carries canonical-store provenance
// (false for file-only stores).
func (ix *Index) HasProvenance() bool { return ix.location != nil }

// Location returns the provenance tag for id; ok is false in file-only mode.
func (ix *Index) Location(id string) (string, bool) {
	v, ok := ix.location[id]
	return v, ok
}

// NeedsSync reports whether id needs propagation; ok is false in file-only mode.
func (ix *Index) NeedsSync(id string) (bool, bool) {
	v, ok := ix.needsSync[id]
	return v, ok
}

// DependencyCount is how many issues this one depends on.
func (ix *Index) DependencyCount(id string) int { return ix.depCount[id] }

// DependentCount is how many issues depend on this one (derived reverse index).
func (ix *Index) DependentCount(id string) int { return len(ix.dependents[id]) }

// CommentCount is the size of the inline comment array.
func (ix *Index) CommentCount(id string) int {
	if i, ok := ix.byID[id]; ok {
		return len(i.Comments)
	}
	return 0
}

// Blockers lists the dependency ids that gate readiness. Only `blocks` edges
// gate: related/parent/discovered-from/duplicates are non-blocking. A dangling
// edge (a target with no file) never blocks: "cannot say" must not deadlock
// work. Self-edges are ignored; targets are de-duplicated.
func (ix *Index) Blockers(id string) []string {
	i, ok := ix.byID[id]
	if !ok {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range i.Dependencies {
		if d.Type != DepBlocks {
			continue
		}
		if d.DependsOnID == id || seen[d.DependsOnID] {
			continue
		}
		t, ok := ix.byID[d.DependsOnID]
		if !ok {
			continue
		}
		if t.Status != StatusClosed {
			seen[d.DependsOnID] = true
			out = append(out, d.DependsOnID)
		}
	}
	return out
}

// IsBlocked reports whether at least one blocker is still open.
func (ix *Index) IsBlocked(id string) bool { return len(ix.Blockers(id)) > 0 }

// Ready returns OPEN issues with no open blocker. in_progress is excluded.
func (ix *Index) Ready() []*Issue {
	var out []*Issue
	for _, i := range ix.Issues {
		if i.Status != StatusOpen || ix.IsBlocked(i.ID) {
			continue
		}
		out = append(out, i)
	}
	sortIssues(out, "hybrid")
	return out
}

// Blocked returns OPEN issues with at least one open blocker.
func (ix *Index) Blocked() []*Issue {
	var out []*Issue
	for _, i := range ix.Issues {
		if i.Status != StatusOpen || !ix.IsBlocked(i.ID) {
			continue
		}
		out = append(out, i)
	}
	sortIssues(out, "hybrid")
	return out
}

// Filter is the query surface shared by list and ready.
type Filter struct {
	Statuses      []string
	Priority      *int
	Type          string
	Assignee      string
	NoAssignee    bool
	Labels        []string
	LabelAny      []string
	TitleContains string
	Parent        string
	Limit         int
	Sort          string
}

func (f Filter) matches(i *Issue) bool {
	if len(f.Statuses) > 0 {
		ok := false
		for _, s := range f.Statuses {
			if strings.EqualFold(s, i.Status) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if f.Priority != nil && i.Priority != *f.Priority {
		return false
	}
	if f.Type != "" && !strings.EqualFold(f.Type, i.IssueType) {
		return false
	}
	if f.Assignee != "" && !strings.EqualFold(f.Assignee, i.Assignee) {
		return false
	}
	if f.NoAssignee && i.Assignee != "" {
		return false
	}
	if len(f.Labels) > 0 {
		have := map[string]bool{}
		for _, l := range i.Labels {
			have[strings.ToLower(l)] = true
		}
		for _, want := range f.Labels {
			if !have[strings.ToLower(want)] {
				return false
			}
		}
	}
	if len(f.LabelAny) > 0 {
		found := false
		for _, l := range i.Labels {
			for _, want := range f.LabelAny {
				if strings.EqualFold(l, want) {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	if f.TitleContains != "" && !strings.Contains(strings.ToLower(i.Title), strings.ToLower(f.TitleContains)) {
		return false
	}
	if f.Parent != "" && !hasParentEdge(i, f.Parent) {
		return false
	}
	return true
}

func hasParentEdge(i *Issue, parent string) bool {
	for _, d := range i.Dependencies {
		if d.DependsOnID == parent && d.Type == DepParent {
			return true
		}
	}
	return false
}

// Matches reports whether one issue satisfies the filter.
func (f Filter) Matches(i *Issue) bool { return f.matches(i) }

// IsEmpty reports whether the filter constrains nothing.
func (f Filter) IsEmpty() bool {
	return len(f.Statuses) == 0 && f.Priority == nil && f.Type == "" &&
		f.Assignee == "" && !f.NoAssignee && len(f.Labels) == 0 &&
		len(f.LabelAny) == 0 && f.TitleContains == "" && f.Parent == ""
}

// List applies the filter, sorts and truncates.
func (ix *Index) List(f Filter) []*Issue {
	out := make([]*Issue, 0, len(ix.Issues))
	for _, i := range ix.Issues {
		if f.matches(i) {
			out = append(out, i)
		}
	}
	sortIssues(out, f.Sort)
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out
}

// ListReady applies the filter to the READY set only (open, unblocked), sorts
// and truncates, so a generic caller can honour Filter.Limit and Filter.Sort
// like List.
func (ix *Index) ListReady(f Filter) []*Issue {
	ready := make(map[string]bool)
	for _, i := range ix.Ready() {
		ready[i.ID] = true
	}
	out := make([]*Issue, 0, len(ready))
	for _, i := range ix.Issues {
		if f.matches(i) && ready[i.ID] {
			out = append(out, i)
		}
	}
	sortIssues(out, f.Sort)
	// Ready callers pass an UNCAPPED filter and apply their cap above this
	// layer (the ready-cap invariant is documented at that shared cap
	// predicate); this truncation branch serves generic Filter.Limit
	// callers only.
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out
}

func sortIssues(issues []*Issue, mode string) {
	less := func(a, b *Issue) bool {
		switch mode {
		case "oldest":
			return compareCreated(a, b)
		case "newest":
			return compareCreated(b, a)
		case "id":
			return a.ID < b.ID
		default: // hybrid and priority: priority first, then age, then id
			if a.Priority != b.Priority {
				return a.Priority < b.Priority
			}
			return compareCreated(a, b)
		}
	}
	sort.SliceStable(issues, func(a, b int) bool { return less(issues[a], issues[b]) })
}

func compareCreated(a, b *Issue) bool {
	at, bt := a.CreatedAt.Time, b.CreatedAt.Time
	if !at.Equal(bt) {
		if at.IsZero() || bt.IsZero() {
			return at.IsZero()
		}
		return at.Before(bt)
	}
	return a.ID < b.ID
}

// Stats is the aggregate summary behind `bleat stats`.
type Stats struct {
	Total      int
	Open       int
	InProgress int
	Closed     int
	Ready      int
	Blocked    int
}

// ComputeStats derives the summary counts.
func (ix *Index) ComputeStats() Stats {
	st := Stats{Total: len(ix.Issues)}
	for _, i := range ix.Issues {
		switch i.Status {
		case StatusOpen:
			st.Open++
		case StatusInProgress:
			st.InProgress++
		case StatusClosed:
			st.Closed++
		}
	}
	st.Ready = len(ix.Ready())
	st.Blocked = len(ix.Blocked())
	return st
}
