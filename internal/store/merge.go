package store

import "sort"

// Canonical-store provenance tags (D-read, docs/DESIGN.md).
const (
	LocLocal     = "local"
	LocCanonical = "canonical"
	LocBoth      = "both"
)

// MergeIssues merges the local and canonical issue sets. Canonical is
// write-authoritative: on a same-id conflict the canonical issue wins, and
// divergence (differing revisions) is flagged needs_sync. Returns the merged
// list sorted by id, plus the provenance maps.
func MergeIssues(local, canonical []*Issue) (merged []*Issue, loc map[string]string, needsSync map[string]bool) {
	canonByID := make(map[string]*Issue, len(canonical))
	for _, i := range canonical {
		canonByID[i.ID] = i
	}
	localByID := make(map[string]*Issue, len(local))
	for _, i := range local {
		localByID[i.ID] = i
	}

	loc = make(map[string]string)
	needsSync = make(map[string]bool)
	seen := make(map[string]bool, len(canonical))

	// Canonical first: authoritative for content, present for every canonical id.
	for _, i := range canonical {
		merged = append(merged, i)
		seen[i.ID] = true
		if li, ok := localByID[i.ID]; ok {
			loc[i.ID] = LocBoth
			needsSync[i.ID] = Revision(i) != Revision(li)
		} else {
			loc[i.ID] = LocCanonical
			needsSync[i.ID] = true
		}
	}
	// Local-only: not in canonical yet.
	for _, i := range local {
		if seen[i.ID] {
			continue
		}
		merged = append(merged, i)
		loc[i.ID] = LocLocal
		needsSync[i.ID] = true
	}

	sort.Slice(merged, func(a, b int) bool { return merged[a].ID < merged[b].ID })
	return merged, loc, needsSync
}

// NewMergedIndex builds a read-time index from a merged local+canonical read,
// carrying the provenance maps so envelopes can emit location/needs_sync.
func NewMergedIndex(local, canonical []*Issue) *Index {
	merged, loc, needsSync := MergeIssues(local, canonical)
	ix := NewIndex(merged)
	ix.location = loc
	ix.needsSync = needsSync
	return ix
}
