package store

import "strings"

// Search returns issues whose TITLE or ID contains query case-insensitively,
// after applying f. Description/notes/design are NOT searched: verified against
// bd 1.3.1, where a word present only in a description does not match. No
// status constraint means every status, including closed, is eligible.
func (ix *Index) Search(query string, f Filter, limit int) []*Issue {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]*Issue, 0, len(ix.Issues))
	if needle == "" {
		return out
	}
	for _, i := range ix.Issues {
		if !strings.Contains(strings.ToLower(i.Title), needle) &&
			!strings.Contains(strings.ToLower(i.ID), needle) {
			continue
		}
		if !f.matches(i) {
			continue
		}
		out = append(out, i)
	}
	sortIssues(out, f.Sort)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
