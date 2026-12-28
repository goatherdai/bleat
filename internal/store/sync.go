package store

import "encoding/json"

// syncMetaKey is the metadata sub-object that carries a per-issue GitHub mirror
// bookmark. Storing it inside the issue's metadata (rather than a side file)
// means the push state rides git with the issue file, exactly like every other
// stored field.
const syncMetaKey = "sync"

// SyncState is the bookmark `bleat github push` keeps for one issue: the
// backend/repo identity of the mirror, the remote issue number, the sha256 of
// the last payload it pushed, when it pushed it, and the last-pushed field
// snapshot used as the 3-way merge base by two-way sync (M7).
//
// The canonical URL lives in the issue's ExternalRef; Number is kept here too
// so a mirror number survives even if ExternalRef is edited. Old bookmarks
// with only hash/pushed_at/number still parse (empty Provider/Repo/Base).
type SyncState struct {
	Provider string         // remote backend, e.g. "github" (backend-neutral seam)
	Repo     string         // "owner/name" on that backend
	Number   int            // remote issue number, 0 when not yet known
	Hash     string         // sha256 of the last-pushed composed payload ("sha256:<hex>")
	PushedAt string         // RFC3339 UTC of the last successful push
	Base     map[string]any // last-pushed bleat field values (3-way merge base, M7/D1)
	// Pulled maps a remote comment id to the LOCAL comment id pull created
	// for it (M7/D2 reverse dedup): a pulled comment carries no marker, so
	// the map is what makes pull-twice a no-op and keeps push from
	// re-posting remote-originated comments. Additive; absent on old
	// bookmarks.
	Pulled map[string]string
}

// SyncBase returns the field snapshot that is the merge base for two-way sync.
// Only fields that participate in reconciliation are included; empty values are
// kept so the snapshot is deterministic and comparable.
func (i *Issue) SyncBase() map[string]any {
	return map[string]any{
		"title":               i.Title,
		"description":         i.Description,
		"design":              i.Design,
		"acceptance_criteria": i.Acceptance,
		"status":              i.Status,
		"assignee":            i.Assignee,
		"labels":              append([]string(nil), i.Labels...),
	}
}

// SyncPulled returns the pull-adopted comment map (remote comment id →
// local comment id); nil when the issue was never pulled from.
func (i *Issue) SyncPulled() map[string]string {
	if sy, ok := i.GetSync(); ok {
		return sy.Pulled
	}
	return nil
}

// GetSync returns the stored GitHub bookmark, if any. A metadata.sync value
// that is not an object is ignored (treated as absent) rather than corrupting
// a push.
func (i *Issue) GetSync() (SyncState, bool) {
	if i.Metadata == nil {
		return SyncState{}, false
	}
	raw, ok := i.Metadata[syncMetaKey]
	if !ok {
		return SyncState{}, false
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return SyncState{}, false
	}
	st := SyncState{}
	st.Provider, _ = m["provider"].(string)
	st.Repo, _ = m["repo"].(string)
	st.Hash, _ = m["hash"].(string)
	st.PushedAt, _ = m["pushed_at"].(string)
	st.Number = metaInt(m["number"])
	if b, ok := m["base"].(map[string]any); ok {
		st.Base = b
	}
	if pm, ok := m["pulled"].(map[string]any); ok {
		st.Pulled = map[string]string{}
		for k, v := range pm {
			if s, ok := v.(string); ok {
				st.Pulled[k] = s
			}
		}
	}
	if st.Hash == "" && st.PushedAt == "" && st.Number == 0 && st.Provider == "" && st.Repo == "" && st.Base == nil && st.Pulled == nil {
		return SyncState{}, false
	}
	return st, true
}

// SetSync writes the bookmark into metadata.sync, preserving any other
// metadata keys. Empty fields are omitted so the block stays minimal and its
// serialization is byte-stable across a load/save round trip (json.Number on
// load renders identically to the int stored here).
func (i *Issue) SetSync(st SyncState) {
	if i.Metadata == nil {
		i.Metadata = Meta{}
	}
	m := map[string]any{}
	if st.Provider != "" {
		m["provider"] = st.Provider
	}
	if st.Repo != "" {
		m["repo"] = st.Repo
	}
	if st.Number != 0 {
		m["number"] = st.Number
	}
	if st.Hash != "" {
		m["hash"] = st.Hash
	}
	if st.PushedAt != "" {
		m["pushed_at"] = st.PushedAt
	}
	if len(st.Base) > 0 {
		m["base"] = st.Base
	}
	if len(st.Pulled) > 0 {
		// Re-serialize through JSON so the map is plain string/any data,
		// keeping the stored form byte-stable across round trips.
		pm := make(map[string]any, len(st.Pulled))
		for k, v := range st.Pulled {
			pm[k] = v
		}
		m["pulled"] = pm
	}
	i.Metadata[syncMetaKey] = m
}

// metaInt coerces the numeric representations metadata values can take after a
// round trip (json.Number, float64 from a plain decode, or int when freshly
// set) into an int.
func metaInt(v any) int {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}
