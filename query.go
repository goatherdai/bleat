package bleat

import (
	"fmt"
	"strconv"
)

// The CLI's default-limit policy, shared with embedding consumers (the MCP
// server applies the same caps): ready defaults to 100 rows, search to 50,
// and list is uncapped. An explicit limit of 0 lifts the cap everywhere.
const (
	ReadyDefaultLimit  = 100
	SearchDefaultLimit = 50
)

// DefaultListFilter fills an empty status set with the list policy
// (open + in_progress; closed excluded). A caller-supplied status set wins.
func DefaultListFilter(f Filter) Filter {
	if len(f.Statuses) == 0 {
		f.Statuses = []string{StatusOpen, StatusInProgress}
	}
	return f
}

// DefaultReadyFilter fills an empty status set with the ready policy
// (open only). A caller-supplied status set wins.
func DefaultReadyFilter(f Filter) Filter {
	if len(f.Statuses) == 0 {
		f.Statuses = []string{StatusOpen}
	}
	return f
}

// CapReady truncates ready rows to limit (0 means all) — the ready
// default-limit policy as ONE shared predicate: internal/cli's cmdReady and
// the MCP ready tool both cap through it, so the shown/total behavior cannot
// drift between surfaces. INVARIANT: ready callers must NOT set Filter.Limit
// — both surfaces pass an uncapped filter to Index.ListReady and cap HERE,
// so ListReady's own truncation branch stays bypassed.
func CapReady(rows []*Issue, limit int) []*Issue {
	if limit > 0 && len(rows) > limit {
		return rows[:limit]
	}
	return rows
}

// ValidateLimit rejects a negative limit, mirroring the CLI's shared
// --limit parser (0 means unlimited; non-numeric input cannot reach a typed
// consumer). The message is the CLI wording with the flag spelling adapted
// for flag-free callers (docs/MCP.md, Errors); %q quoting is kept.
func ValidateLimit(n int) error {
	if n < 0 {
		return fmt.Errorf("invalid limit value %q", strconv.Itoa(n))
	}
	return nil
}

// StateChangeIssues gathers the close/reopen result over a caller-supplied
// index: the found issues for ids, in ids order, missing ids SKIPPED —
// unlike the show gather (cmdShow / MCP show), which ERRORS on a missing
// id; the two policies are deliberately different, do not unify them. It is
// the ONE gather shared by the CLI's renderStateChange and the MCP
// close/reopen tools (each acquires its own fresh index); render it with
// ShowJSON — object verbs include comments (the view rule omits them only
// on list-shaped verbs).
func StateChangeIssues(ix *Index, ids []string) []*Issue {
	out := make([]*Issue, 0, len(ids))
	for _, id := range ids {
		if i, found := ix.Get(id); found {
			out = append(out, i)
		}
	}
	return out
}

// WhereInfo is the assembled `bleat where` result: the store directory, its
// prefix, the issue count and the store mode (nested | legacy | file-only).
// Render it with WhereJSON.
type WhereInfo struct {
	Path       string
	Prefix     string
	IssueCount int
	Mode       StoreMode
}

// Where assembles the where result from Config and a full scan, the
// composition `bleat where` performs.
func (s *Store) Where() (WhereInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg, err := s.config()
	if err != nil {
		return WhereInfo{}, err
	}
	all, err := s.loadAll()
	if err != nil {
		return WhereInfo{}, err
	}
	mode, _ := DetectMode(s.Dir())
	return WhereInfo{Path: s.Dir(), Prefix: cfg.Prefix, IssueCount: len(all), Mode: mode}, nil
}
