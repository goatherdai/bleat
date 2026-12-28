package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Doctor check statuses. A warn never fails the command; a fail does.
const (
	CheckOK   = "ok"
	CheckWarn = "warn"
	CheckFail = "fail"
)

// Check is one integrity finding.
type Check struct {
	Name    string
	Status  string
	Details string
}

// DoctorReport is the whole doctor verdict.
type DoctorReport struct {
	Healthy bool
	Checks  []Check
}

// Failed counts failing checks.
func (r *DoctorReport) Failed() int {
	n := 0
	for _, c := range r.Checks {
		if c.Status == CheckFail {
			n++
		}
	}
	return n
}

func (r *DoctorReport) add(name, status, details string) {
	r.Checks = append(r.Checks, Check{Name: name, Status: status, Details: details})
}

// limitJoin joins items, naming how many were dropped past n.
func limitJoin(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, "; ")
	}
	return strings.Join(items[:n], "; ") + fmt.Sprintf(" (+%d more)", len(items)-n)
}

// Doctor validates the database: parse failures, id/file/prefix mismatches,
// dangling and duplicate dependency edges, the memories gitignore contract and
// a census of preserved unmodeled fields. It reads RAW files, so the
// normalisation Load applies (which would collapse duplicate edges) never hides
// a defect. bd's `doctor` is unsupported in embedded mode; this shape is
// bleat-defined.
func (s *Store) Doctor() (*DoctorReport, error) {
	rep := &DoctorReport{}
	cfg, cfgErr := s.Config()
	switch {
	case cfgErr != nil:
		rep.add("config", CheckFail, "config.json: "+cfgErr.Error())
	case !validPrefix(cfg.Prefix):
		rep.add("config", CheckFail, fmt.Sprintf("prefix %q is not a valid prefix", cfg.Prefix))
	default:
		if _, err := os.Stat(filepath.Join(s.Dir, ConfigName)); err != nil {
			rep.add("config", CheckOK, "no config.json; defaulting to prefix "+cfg.Prefix)
		} else {
			rep.add("config", CheckOK, "prefix "+cfg.Prefix)
		}
	}

	stems := map[string]bool{}
	extraFields := map[string]int{}
	var issues []*Issue
	var malformed, idMismatch, prefixMismatch []string
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || name == ConfigName || strings.HasPrefix(name, ".") ||
			!strings.HasSuffix(name, ".json") {
			continue
		}
		stem := strings.TrimSuffix(name, ".json")
		stems[stem] = true
		raw, err := os.ReadFile(filepath.Join(s.Dir, name))
		if err != nil {
			malformed = append(malformed, name+": "+err.Error())
			continue
		}
		var iss Issue
		if err := json.Unmarshal(raw, &iss); err != nil {
			malformed = append(malformed, name+": "+err.Error())
			continue
		}
		if iss.ID == "" {
			iss.ID = stem
		}
		if iss.ID != stem {
			idMismatch = append(idMismatch, fmt.Sprintf("%s holds id %q", name, iss.ID))
		}
		if cfgErr == nil && !strings.HasPrefix(iss.ID, cfg.Prefix+"-") {
			prefixMismatch = append(prefixMismatch,
				fmt.Sprintf("%s does not start with %q", iss.ID, cfg.Prefix+"-"))
		}
		for k := range iss.Extra {
			extraFields[k]++
		}
		issues = append(issues, &iss)
	}

	if len(malformed) > 0 {
		rep.add("issues", CheckFail, limitJoin(malformed, 5))
	} else {
		rep.add("issues", CheckOK, fmt.Sprintf("%d issue file(s) parse", len(issues)))
	}
	if len(idMismatch) > 0 {
		rep.add("issue_ids", CheckFail, limitJoin(idMismatch, 5))
	} else {
		rep.add("issue_ids", CheckOK, "every file's id matches its name")
	}
	if len(prefixMismatch) > 0 {
		rep.add("prefix", CheckFail, limitJoin(prefixMismatch, 5))
	} else {
		rep.add("prefix", CheckOK, "every id uses the configured prefix")
	}

	var orphans, dupes, badTypes []string
	for _, iss := range issues {
		seen := map[string]bool{}
		for _, d := range iss.Dependencies {
			if !stems[d.DependsOnID] {
				orphans = append(orphans, iss.ID+" -> "+d.DependsOnID)
			}
			key := d.DependsOnID + "\x00" + NormalizeDepType(d.Type)
			if seen[key] {
				dupes = append(dupes, iss.ID+" -> "+d.DependsOnID)
			}
			seen[key] = true
			if !ValidDepType(d.Type) {
				badTypes = append(badTypes, fmt.Sprintf("%s -> %s (%q)", iss.ID, d.DependsOnID, d.Type))
			}
		}
	}
	// Dangling and duplicate edges never gate reads (a dangling edge is
	// "cannot say" and must not deadlock work), so they warn, never fail.
	switch {
	case len(orphans) > 0 && len(dupes) > 0:
		rep.add("dependencies", CheckWarn,
			"dangling edge target(s): "+limitJoin(orphans, 5)+
				"; duplicate edge(s): "+limitJoin(dupes, 5))
	case len(orphans) > 0:
		rep.add("dependencies", CheckWarn, "dangling edge target(s): "+limitJoin(orphans, 5))
	case len(dupes) > 0:
		rep.add("dependencies", CheckWarn, "duplicate edge(s): "+limitJoin(dupes, 5))
	default:
		rep.add("dependencies", CheckOK, "no dangling or duplicate edges")
	}
	// Unknown edge types never gate reads, so they warn (never fail) — legacy
	// stores written before --type validation can be cleaned up deliberately.
	if len(badTypes) > 0 {
		rep.add("dep_types", CheckWarn,
			"unknown edge type(s): "+limitJoin(badTypes, 5)+" (use "+strings.Join(DepTypes, ", ")+")")
	} else {
		rep.add("dep_types", CheckOK, "every edge uses a known type")
	}

	tracked := cfgErr == nil && cfg.TrackMemories
	mems, err := s.ListMemories()
	if err != nil {
		return nil, err
	}
	switch {
	case tracked && s.MemoriesIgnored():
		rep.add("memories", CheckWarn,
			"track_memories is enabled but memories/ is still gitignored; remove the ignore line so memories are committed")
	case tracked:
		rep.add("memories", CheckOK, "track_memories is enabled; memories are committed")
	case s.MemoriesIgnored():
		rep.add("memories", CheckOK, "memories/ is gitignored")
	case len(mems) > 0:
		rep.add("memories", CheckWarn,
			fmt.Sprintf("%d memory file(s) are NOT gitignored and track_memories is unset", len(mems)))
	default:
		rep.add("memories", CheckOK, "no memories stored")
	}

	if len(extraFields) > 0 {
		names := make([]string, 0, len(extraFields))
		for k := range extraFields {
			names = append(names, fmt.Sprintf("%s(%d)", k, extraFields[k]))
		}
		sort.Strings(names)
		rep.add("unknown_fields", CheckOK,
			fmt.Sprintf("%d unmodeled field(s) preserved: %s", len(extraFields), strings.Join(names, ", ")))
	} else {
		rep.add("unknown_fields", CheckOK, "no unmodeled fields preserved")
	}

	rep.Healthy = rep.Failed() == 0
	return rep, nil
}

// DoctorJSON renders the doctor envelope: one object whose checks array holds
// alphabetically keyed objects (details, name, status).
func DoctorJSON(rep *DoctorReport) string {
	checks := make([]Check, len(rep.Checks))
	copy(checks, rep.Checks)
	sort.Slice(checks, func(a, b int) bool { return checks[a].Name < checks[b].Name })
	items := make([][]kv, 0, len(checks))
	for _, c := range checks {
		var o []kv
		o = addKV(o, "details", jsonStr(c.Details), c.Details != "")
		o = addKV(o, "name", jsonStr(c.Name), true)
		o = addKV(o, "status", jsonStr(c.Status), true)
		items = append(items, o)
	}
	var o []kv
	o = addKV(o, "checks", renderList(items, false, 0), true)
	o = addKV(o, "healthy", jsonBool(rep.Healthy), true)
	return renderObject(o, false, 0)
}
