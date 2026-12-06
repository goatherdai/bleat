package store

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// kv is one object member: a key plus its already-rendered JSON value.
type kv struct {
	k string
	v string
}

// addKV appends a member when keep is true, preserving caller-controlled order.
func addKV(o []kv, k, v string, keep bool) []kv {
	if !keep {
		return o
	}
	return append(o, kv{k: k, v: v})
}

// jsonStr quotes s as a JSON string without HTML escaping, so stored bytes are
// stable and human-readable in git diffs.
func jsonStr(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				const hex = "0123456789abcdef"
				b.WriteByte(hex[(r>>4)&0xf])
				b.WriteByte(hex[r&0xf])
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func jsonInt(n int) string { return strconv.Itoa(n) }

func jsonBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func jsonStrs(ss []string) string {
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = jsonStr(s)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// renderObject renders members in the given order, pretty (2-space indent) or
// compact. Pretty output is what lands in git.
func renderObject(o []kv, pretty bool, indent int) string {
	if len(o) == 0 {
		return "{}"
	}
	if !pretty {
		parts := make([]string, len(o))
		for i, p := range o {
			parts[i] = jsonStr(p.k) + ":" + p.v
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	pad := strings.Repeat("  ", indent+1)
	var b strings.Builder
	b.WriteString("{\n")
	for i, p := range o {
		b.WriteString(pad)
		b.WriteString(jsonStr(p.k))
		b.WriteString(": ")
		b.WriteString(p.v)
		if i < len(o)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString(strings.Repeat("  ", indent))
	b.WriteString("}")
	return b.String()
}

// renderList renders a list of objects.
func renderList(items [][]kv, pretty bool, indent int) string {
	if len(items) == 0 {
		return "[]"
	}
	if !pretty {
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = renderObject(it, false, 0)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	var b strings.Builder
	b.WriteString("[\n")
	for i, it := range items {
		b.WriteString(strings.Repeat("  ", indent+1))
		b.WriteString(renderObject(it, true, indent+1))
		if i < len(items)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString(strings.Repeat("  ", indent))
	b.WriteString("]")
	return b.String()
}

// rawDepKV renders a stored edge the way bd's list/ready envelopes do.
func rawDepKV(owner string, d Dependency) []kv {
	var o []kv
	o = addKV(o, "issue_id", jsonStr(owner), true)
	o = addKV(o, "depends_on_id", jsonStr(d.DependsOnID), true)
	o = addKV(o, "type", jsonStr(d.Type), true)
	o = addKV(o, "created_at", jsonStr(d.CreatedAt.Sec()), !d.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(d.CreatedBy), d.CreatedBy != "")
	o = addKV(o, "metadata", jsonStr("{}"), true)
	return o
}

// storedDepKV renders an edge in the stored form: the dependent's own id is
// implicit, so issue_id/metadata are envelope-only.
func storedDepKV(d Dependency) []kv {
	var o []kv
	o = addKV(o, "depends_on_id", jsonStr(d.DependsOnID), d.DependsOnID != "")
	o = addKV(o, "type", jsonStr(d.Type), d.Type != "")
	o = addKV(o, "created_at", jsonStr(d.CreatedAt.Nano()), !d.CreatedAt.IsZero())
	o = addKV(o, "created_by", jsonStr(d.CreatedBy), d.CreatedBy != "")
	return o
}

// commentKV renders a stored comment (file order).
func commentKV(c Comment) []kv {
	var o []kv
	o = addKV(o, "id", jsonStr(c.ID), c.ID != "")
	o = addKV(o, "author", jsonStr(c.Author), c.Author != "")
	o = addKV(o, "text", jsonStr(c.Text), c.Text != "")
	o = addKV(o, "created_at", jsonStr(c.CreatedAt.Nano()), !c.CreatedAt.IsZero())
	return o
}

// marshalNoEscape encodes v without HTML escaping, matching jsonStr so metadata
// values keep literal <, > and & instead of \u003c escapes.
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// metaKV renders a metadata object with sorted keys and no HTML escaping.
func metaKV(m Meta) string {
	if len(m) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var o []kv
	for _, k := range keys {
		b, err := marshalNoEscape(m[k])
		if err != nil {
			continue
		}
		o = append(o, kv{k: k, v: string(b)})
	}
	return renderObject(o, false, 0)
}

// extraKV renders captured unmodeled fields (Issue.Extra) with sorted keys, so
// the unknown-key tail of a stored file or export is deterministic.
func extraKV(m map[string]json.RawMessage) []kv {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var o []kv
	for _, k := range keys {
		o = append(o, kv{k: k, v: string(m[k])})
	}
	return o
}

// storedKV is the canonical stored shape: a fixed key order, empty fields
// omitted, and no derived values.
func storedKV(i *Issue, withType, pretty bool) []kv {
	var o []kv
	o = addKV(o, "_type", jsonStr("issue"), withType)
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
	deps := make([][]kv, 0, len(i.Dependencies))
	for _, d := range i.Dependencies {
		deps = append(deps, storedDepKV(d))
	}
	o = addKV(o, "dependencies", renderList(deps, pretty, 1), len(deps) > 0)
	comments := make([][]kv, 0, len(i.Comments))
	for _, c := range i.Comments {
		comments = append(comments, commentKV(c))
	}
	o = addKV(o, "comments", renderList(comments, pretty, 1), len(comments) > 0)
	if i.EstimatedMinutes != nil {
		o = addKV(o, "estimated_minutes", jsonInt(*i.EstimatedMinutes), true)
	}
	o = addKV(o, "metadata", metaKV(i.Metadata), len(i.Metadata) > 0)
	for _, e := range extraKV(i.Extra) {
		o = append(o, e)
	}
	return o
}

// StoredBytes is the on-disk representation: pretty, deterministic, newline
// terminated so a file diffs cleanly in git.
func StoredBytes(i *Issue) []byte {
	return []byte(renderObject(storedKV(i, false, true), true, 0) + "\n")
}

// ExportBytes is the JSONL representation used by `billy export`.
func ExportBytes(i *Issue) []byte {
	return []byte(renderObject(storedKV(i, true, false), false, 0))
}
