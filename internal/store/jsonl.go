package store

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// ImportResult summarises one import run.
type ImportResult struct {
	Imported int
	Skipped  int
}

// ImportCensus counts the dependency-type normalizations an import would apply.
// Only edges whose stored spelling CHANGES are counted (an edge already typed
// blocks/related/parent is not a normalization).
type ImportCensus struct {
	BlockedBy   int
	ParentChild int
	RelatesTo   int
}

// ImportPlan is the in-memory census of a dry run: everything an import would
// do, with nothing written.
type ImportPlan struct {
	ExistingIDs   int            // input ids already present in the store
	WouldImport   int            // issues that would be written
	Skipped       int            // input lines with no usable id
	Normalization ImportCensus   // dep-type folds
	UnknownFields map[string]int // preserved Extra keys, counts across input
}

// parseJSONL decodes every line, keeping ids verbatim and normalizing in memory.
// It is the ONE parser both ImportJSONL and ImportDryRun use, so a dry run's
// census cannot drift from what a real import does.
func parseJSONL(r io.Reader) ([]*Issue, ImportCensus, int, error) {
	var census ImportCensus
	var issues []*Issue
	skipped := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		var i Issue
		if err := json.Unmarshal([]byte(text), &i); err != nil {
			return issues, census, skipped, fmt.Errorf("decode jsonl line %d: %w", line, err)
		}
		if strings.TrimSpace(i.ID) == "" {
			skipped++
			continue
		}
		i.ID = strings.TrimSpace(i.ID)
		for _, d := range i.Dependencies {
			switch rawDepType(d.Type) {
			case "blocked-by", "blocked_by", "blockedby", "depends-on", "depends_on", "dependson":
				census.BlockedBy++
			case "parent-child", "parent_child", "parentchild", "child":
				census.ParentChild++
			case "relates-to", "relates_to", "relatesto", "relates":
				census.RelatesTo++
			}
		}
		i.Normalize()
		issues = append(issues, &i)
	}
	if err := sc.Err(); err != nil {
		return issues, census, skipped, err
	}
	return issues, census, skipped, nil
}

// rawDepType is the trimmed lowercase spelling before normalization.
func rawDepType(t string) string { return strings.ToLower(strings.TrimSpace(t)) }

// ImportJSONL reads a bd JSONL export and writes one file per issue, keeping
// ids verbatim. Precomputed counts are dropped because the decoder ignores
// them; dep types and labels are normalized.
func (s *Store) ImportJSONL(r io.Reader) (ImportResult, error) {
	var res ImportResult
	issues, _, skipped, err := parseJSONL(r)
	if err != nil {
		return res, err
	}
	res.Skipped = skipped
	for _, i := range issues {
		if err := s.Save(i); err != nil {
			return res, err
		}
		res.Imported++
	}
	return res, nil
}

// PlanJSONL parses and normalizes in memory and reports what an import would
// do, writing nothing.
func (s *Store) PlanJSONL(r io.Reader) (ImportPlan, error) {
	plan := ImportPlan{UnknownFields: map[string]int{}}
	issues, census, skipped, err := parseJSONL(r)
	if err != nil {
		return plan, err
	}
	plan.Skipped = skipped
	plan.Normalization = census
	for _, i := range issues {
		plan.WouldImport++
		if s.Exists(i.ID) {
			plan.ExistingIDs++
		}
		for k := range i.Extra {
			plan.UnknownFields[k]++
		}
	}
	return plan, nil
}

// ImportFile imports a JSONL file ("-" means stdin).
func (s *Store) ImportFile(path string, stdin io.Reader) (ImportResult, error) {
	return importFrom(path, stdin, s.ImportJSONL)
}

// PlanFile is the dry-run counterpart of ImportFile ("-" means stdin).
func (s *Store) PlanFile(path string, stdin io.Reader) (ImportPlan, error) {
	return importFrom(path, stdin, s.PlanJSONL)
}

// importFrom opens path (or uses stdin) and delegates to one of the two readers,
// so the dry run and the real import open their input identically.
func importFrom[T any](path string, stdin io.Reader, fn func(io.Reader) (T, error)) (T, error) {
	if path == "" || path == "-" {
		return fn(stdin)
	}
	f, err := os.Open(path)
	if err != nil {
		var zero T
		return zero, err
	}
	defer f.Close()
	return fn(f)
}

// ImportDryRunJSON renders the dry-run envelope, alphabetical key order:
// dry_run, existing_ids, normalization, skipped, unknown_fields, would_import.
func ImportDryRunJSON(p ImportPlan) string {
	var o []kv
	o = addKV(o, "dry_run", jsonBool(true), true)
	o = addKV(o, "existing_ids", jsonInt(p.ExistingIDs), true)
	var n []kv
	n = addKV(n, "blocked_by", jsonInt(p.Normalization.BlockedBy), true)
	n = addKV(n, "parent_child", jsonInt(p.Normalization.ParentChild), true)
	n = addKV(n, "relates_to", jsonInt(p.Normalization.RelatesTo), true)
	o = addKV(o, "normalization", renderObject(n, false, 0), true)
	o = addKV(o, "skipped", jsonInt(p.Skipped), true)
	o = addKV(o, "unknown_fields", unknownFieldKV(p.UnknownFields), true)
	o = addKV(o, "would_import", jsonInt(p.WouldImport), true)
	return renderObject(o, false, 0)
}

// unknownFieldKV renders the preserved-key census with sorted keys.
func unknownFieldKV(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var o []kv
	for _, k := range keys {
		o = append(o, kv{k: k, v: jsonInt(m[k])})
	}
	return renderObject(o, false, 0)
}

// ExportJSONL writes every issue as one JSON line, sorted by id.
func (s *Store) ExportJSONL(w io.Writer) (int, error) {
	issues, err := s.LoadAll()
	if err != nil {
		return 0, err
	}
	sort.Slice(issues, func(a, b int) bool { return issues[a].ID < issues[b].ID })
	bw := bufio.NewWriter(w)
	n := 0
	for _, i := range issues {
		if _, err := bw.Write(ExportBytes(i)); err != nil {
			return n, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return n, err
		}
		n++
	}
	return n, bw.Flush()
}
