package bleat

import (
	"github.com/goatherdai/bleat/internal/git"
	"github.com/goatherdai/bleat/internal/store"
)

// The renderers below forward the store's deterministic JSON envelope emitters
// verbatim, so an embedding consumer emits the EXACT bytes the CLI prints:
// alphabetical keys, fixed 9-digit UTC timestamps, real booleans/numbers, and
// derived fields always present. Keeping the pinned form in one place
// (internal/store) means the CLI and any facade consumer can never drift.

// Revision is a deterministic content digest of the stored bytes.
func Revision(i *Issue) string { return store.Revision(i) }

// StoredBytes is the canonical on-disk representation behind Revision:
// pretty, deterministic, newline-terminated.
func StoredBytes(i *Issue) []byte { return store.StoredBytes(i) }

// ExportBytes is the canonical JSONL representation used by export.
func ExportBytes(i *Issue) []byte { return store.ExportBytes(i) }

// IssueJSON renders one issue object with its comments (create/update/show
// element).
func IssueJSON(i *Issue, ix *Index) string { return store.IssueJSON(i, ix) }

// IssuesJSON renders a list-shaped array; comments are omitted (the view rule).
func IssuesJSON(issues []*Issue, ix *Index) string { return store.IssuesJSON(issues, ix) }

// ShowJSON renders the show array: every element carries its comments.
func ShowJSON(issues []*Issue, ix *Index) string { return store.ShowJSON(issues, ix) }

// DepListJSON renders every edge touching i, in both directions.
func DepListJSON(i *Issue, all []*Issue) string { return store.DepListJSON(i, all) }

// DepActionJSON renders the dep add/remove result with a caller-supplied type.
func DepActionJSON(issueID, dependsOn, typ, action string) string {
	return store.DepActionJSON(issueID, dependsOn, typ, action)
}

// DepActionResultJSON renders the achieved dep action, reporting the actual
// edge type(s) rather than a defaulted filter.
func DepActionResultJSON(issueID, dependsOn string, res DepResult) string {
	return store.DepActionResultJSON(issueID, dependsOn, res)
}

// IssuesSummaryJSON renders lean list-shaped envelopes for machine consumers.
func IssuesSummaryJSON(issues []*Issue, ix *Index) string {
	return store.IssuesSummaryJSON(issues, ix)
}

// CommentJSON renders one comment object.
func CommentJSON(issueID string, c Comment) string { return store.CommentJSON(issueID, c) }

// CommentsJSON renders the comments array.
func CommentsJSON(issueID string, cs []Comment) string { return store.CommentsJSON(issueID, cs) }

// InitJSON renders the init result.
func InitJSON(path, prefix string, trackMemories bool) string {
	return store.InitJSON(path, prefix, trackMemories)
}

// WhereJSON renders the where result.
func WhereJSON(path, prefix string, issueCount int, mode string) string {
	return store.WhereJSON(path, prefix, issueCount, mode)
}

// ImportJSON renders the import result.
func ImportJSON(imported, skipped int) string { return store.ImportJSON(imported, skipped) }

// ImportDryRunJSON renders the import dry-run envelope.
func ImportDryRunJSON(p ImportPlan) string { return store.ImportDryRunJSON(p) }

// StatsJSON renders {"summary":{...}} for st.
func StatsJSON(st Stats) string { return store.StatsJSON(st) }

// RememberActionJSON renders a remember result ("created" or "updated").
func RememberActionJSON(existed bool, key, value string) string {
	return store.RememberActionJSON(existed, key, value)
}

// RecallResultJSON renders a recall result with a real boolean.
func RecallResultJSON(found bool, key, value string) string {
	return store.RecallResultJSON(found, key, value)
}

// ForgetResultJSON renders a forget result with a real boolean.
func ForgetResultJSON(deleted bool, key string) string {
	return store.ForgetResultJSON(deleted, key)
}

// MemoriesArrayJSON renders memories as an array of objects (not a flat map).
func MemoriesArrayJSON(ms []*Memory) string { return store.MemoriesArrayJSON(ms) }

// SyncJSON renders the git sync envelope.
func SyncJSON(r SyncResult) string { return git.SyncJSON(r) }

// DoctorJSON renders the doctor envelope.
func DoctorJSON(rep *DoctorReport) string { return store.DoctorJSON(rep) }
