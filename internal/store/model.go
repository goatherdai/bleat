// Package store implements billy's file-per-issue database: one deterministic
// JSON file per issue under .issues/, with every derived value (blocked/ready,
// counts, the reverse dependency index) computed at read time.
package store

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

// SchemaVersion is stamped on single-object JSON envelopes (create, comment).
const SchemaVersion = 1

// Issue statuses. "blocked" is derived at read time and never stored.
const (
	StatusOpen       = "open"
	StatusInProgress = "in_progress"
	StatusClosed     = "closed"
)

// Dependency types. An edge is stored once, on the dependent issue.
const (
	DepBlocks  = "blocks"
	DepRelated = "related"
	DepParent  = "parent"
)

// T is an RFC3339 timestamp with optional sub-second precision. The zero value
// means "unset" and is omitted from stored files and envelopes.
type T struct{ time.Time }

// NewT stamps tm in UTC.
func NewT(tm time.Time) T { return T{tm.UTC()} }

// IsZero reports whether the timestamp is unset.
func (t T) IsZero() bool { return t.Time.IsZero() }

// Nano renders nanosecond precision (stored files, create/comment envelopes).
func (t T) Nano() string {
	if t.IsZero() {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339Nano)
}

// Sec renders second precision (array envelopes, matching bd 1.3.1).
func (t T) Sec() string {
	if t.IsZero() {
		return ""
	}
	return t.Time.UTC().Format("2006-01-02T15:04:05Z")
}

// Plus shifts t by d; the zero value stays zero.
func (t T) Plus(d time.Duration) T {
	if t.IsZero() {
		return t
	}
	return T{t.Time.Add(d)}
}

// MarshalJSON renders the timestamp, so tests may compare via encoding/json.
func (t T) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte(`""`), nil
	}
	return []byte(jsonStr(t.Nano())), nil
}

// UnmarshalJSON accepts an RFC3339 string, "" or null.
func (t *T) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" || s == `""` {
		t.Time = time.Time{}
		return nil
	}
	var str string
	if err := json.Unmarshal(b, &str); err != nil {
		return err
	}
	str = strings.TrimSpace(str)
	if str == "" {
		t.Time = time.Time{}
		return nil
	}
	tm, err := time.Parse(time.RFC3339Nano, str)
	if err != nil {
		return err
	}
	t.Time = tm
	return nil
}

// Meta is a free-form JSON object. bd stores metadata both as an object and as
// a stringified object, so both forms decode. Numbers decode as json.Number so
// they round-trip without float64 precision loss.
type Meta map[string]any

// decodeNumberObject decodes a JSON object keeping numbers as json.Number.
func decodeNumberObject(b []byte, out *map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(out)
}

// UnmarshalJSON accepts an object, a stringified object, "" or null.
func (m *Meta) UnmarshalJSON(b []byte) error {
	trim := strings.TrimSpace(string(b))
	if trim == "null" || trim == `""` || trim == "" {
		*m = nil
		return nil
	}
	if strings.HasPrefix(trim, `"`) {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		var out map[string]any
		if err := decodeNumberObject([]byte(s), &out); err != nil {
			*m = nil
			return nil
		}
		*m = out
		return nil
	}
	var out map[string]any
	if err := decodeNumberObject(b, &out); err != nil {
		return err
	}
	*m = out
	return nil
}

// Dependency is one edge, stored ONCE on the dependent issue.
type Dependency struct {
	DependsOnID string `json:"depends_on_id"`
	Type        string `json:"type"`
	CreatedAt   T      `json:"created_at"`
	CreatedBy   string `json:"created_by"`
}

// Comment is an append-only conversation entry.
type Comment struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	CreatedAt T      `json:"created_at"`
}

// Issue is one tracked issue: exactly what the file holds, no derived fields.
type Issue struct {
	ID               string       `json:"id"`
	Title            string       `json:"title,omitempty"`
	Description      string       `json:"description,omitempty"`
	Design           string       `json:"design,omitempty"`
	Acceptance       string       `json:"acceptance_criteria,omitempty"`
	Notes            string       `json:"notes,omitempty"`
	Status           string       `json:"status,omitempty"`
	Priority         int          `json:"priority"`
	IssueType        string       `json:"issue_type,omitempty"`
	Assignee         string       `json:"assignee,omitempty"`
	Owner            string       `json:"owner,omitempty"`
	CreatedAt        T            `json:"created_at"`
	CreatedBy        string       `json:"created_by,omitempty"`
	UpdatedAt        T            `json:"updated_at"`
	StartedAt        T            `json:"started_at,omitempty"`
	ClosedAt         T            `json:"closed_at,omitempty"`
	CloseReason      string       `json:"close_reason,omitempty"`
	ExternalRef      string       `json:"external_ref,omitempty"`
	Labels           []string     `json:"labels,omitempty"`
	Dependencies     []Dependency `json:"dependencies,omitempty"`
	Comments         []Comment    `json:"comments,omitempty"`
	EstimatedMinutes *int         `json:"estimated_minutes,omitempty"`
	Metadata         Meta         `json:"metadata,omitempty"`
}

// IsOpen reports whether the issue is in the open state.
func (i *Issue) IsOpen() bool { return i.Status == StatusOpen }

// IsClosed reports whether the issue is closed.
func (i *Issue) IsClosed() bool { return i.Status == StatusClosed }

// HasDep reports whether the issue already carries an edge to dependsOn.
func (i *Issue) HasDep(dependsOn string) bool {
	for _, d := range i.Dependencies {
		if d.DependsOnID == dependsOn {
			return true
		}
	}
	return false
}

// AddDependency appends an edge unless one to the same issue exists.
func (i *Issue) AddDependency(d Dependency) bool {
	if i.HasDep(d.DependsOnID) {
		return false
	}
	d.Type = NormalizeDepType(d.Type)
	i.Dependencies = append(i.Dependencies, d)
	return true
}

// RemoveDependency drops edges to dependsOn, filtered by typ when non-empty.
func (i *Issue) RemoveDependency(dependsOn, typ string) bool {
	kept := i.Dependencies[:0]
	removed := false
	for _, d := range i.Dependencies {
		if d.DependsOnID == dependsOn && (typ == "" || NormalizeDepType(typ) == d.Type) {
			removed = true
			continue
		}
		kept = append(kept, d)
	}
	i.Dependencies = kept
	return removed
}

// NormalizeDepType folds the dep-type vocabulary onto billy's three types.
func NormalizeDepType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "blocks", "blocked-by", "blocked_by", "blockedby", "depends-on", "depends_on", "dependson":
		return DepBlocks
	case "related", "relates-to", "relates_to", "relatesto", "relates":
		return DepRelated
	case "parent-child", "parent_child", "parent", "child", "parentchild":
		return DepParent
	}
	return strings.ToLower(strings.TrimSpace(t))
}

// NormalizeLabels trims, de-duplicates and drops state labels that duplicate
// the priority/type fields (the audit's `priority::2` / `type::bug` class).
func NormalizeLabels(labels []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "priority::") || strings.HasPrefix(low, "type::") {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}

// Normalize fills defaults and folds legacy vocabularies in place. Duplicate
// edges (same target and type) are collapsed so derived counts do not inflate.
func (i *Issue) Normalize() {
	if i.Status == "" || i.Status == "blocked" {
		i.Status = StatusOpen
	}
	if i.IssueType == "" {
		i.IssueType = "task"
	}
	if i.Priority < 0 || i.Priority > 4 {
		i.Priority = 2
	}
	i.Labels = NormalizeLabels(i.Labels)
	seen := map[string]bool{}
	kept := i.Dependencies[:0]
	for _, d := range i.Dependencies {
		d.Type = NormalizeDepType(d.Type)
		key := d.DependsOnID + "\x00" + d.Type
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, d)
	}
	i.Dependencies = kept
	if i.CreatedAt.IsZero() {
		i.CreatedAt = i.UpdatedAt
	}
	if i.UpdatedAt.IsZero() {
		i.UpdatedAt = i.CreatedAt
	}
}
