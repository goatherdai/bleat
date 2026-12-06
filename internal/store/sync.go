package store

import "encoding/json"

// syncMetaKey is the metadata sub-object that carries a per-issue GitHub mirror
// bookmark. Storing it inside the issue's metadata (rather than a side file)
// means the push state rides git with the issue file, exactly like every other
// stored field.
const syncMetaKey = "sync"

// SyncState is the bookmark `bleat github push` keeps for one issue: the sha256
// of the last payload it pushed, when it pushed it, and the remote issue number
// (when known). The canonical URL lives in the issue's ExternalRef; Number is
// kept here too so a mirror number survives even if ExternalRef is edited.
type SyncState struct {
	Hash     string // sha256 of the last-pushed composed payload ("sha256:<hex>")
	PushedAt string // RFC3339 UTC of the last successful push
	Number   int    // remote GitHub issue number, 0 when not yet known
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
	st.Hash, _ = m["hash"].(string)
	st.PushedAt, _ = m["pushed_at"].(string)
	st.Number = metaInt(m["number"])
	if st.Hash == "" && st.PushedAt == "" && st.Number == 0 {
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
	if st.Hash != "" {
		m["hash"] = st.Hash
	}
	if st.PushedAt != "" {
		m["pushed_at"] = st.PushedAt
	}
	if st.Number != 0 {
		m["number"] = st.Number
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
