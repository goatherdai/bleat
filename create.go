package bleat

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// CreateSpec is the input to Create, mirroring the `bleat create` flag
// vocabulary. Pointer fields distinguish "absent" from "set to zero"; Deps
// entries use the CLI's `id` / `type:id` spec syntax (a `blocks:` prefix
// reverses the edge onto the target). Deps entries may be single specs or
// comma-separated lists — Create comma-splits each entry, mirroring the
// CLI's --deps parsing. Labels are taken as given (NormalizeLabels trims and
// de-duplicates).
type CreateSpec struct {
	Title       string
	Description string
	Design      string
	Acceptance  string
	ID          string // explicit id; generated from the store prefix when empty
	Type        string // issue type; defaults to "task"
	Priority    *int   // 0-4; defaults to 2
	Assignee    string
	Owner       string
	ExternalRef string
	Labels      []string
	Deps        []string
	Estimate    *int // estimated minutes; must be >= 0, 0 is omitted
	Actor       string
}

// Create composes the `bleat create` policy over the store primitives:
// Config().Prefix -> NewID reservation (or an explicit id) -> defaults ->
// forward deps -> Save -> reverse `blocks:` edges onto their targets. A failed
// Save rolls back a reserved id file. Validation messages mirror the CLI
// ("title required", "priority must be 0-4", "unknown dependency target: %s",
// "issue %s already exists") with the estimate wording flag-adapted
// (docs/MCP.md, Errors). The returned issue is
// the saved (normalized) one; render it with IssueJSON over a fresh Index for
// the CLI-identical envelope.
func (s *Store) Create(spec CreateSpec, now time.Time) (*Issue, error) {
	if strings.TrimSpace(spec.Title) == "" {
		return nil, errors.New("title required")
	}
	if spec.Priority != nil && (*spec.Priority < 0 || *spec.Priority > 4) {
		return nil, errors.New("priority must be 0-4")
	}
	// The CLI parses --estimate after reserving the id and leaks the
	// reservation on a bad value; validating up front keeps the same
	// rejection without the leak.
	if spec.Estimate != nil && *spec.Estimate < 0 {
		return nil, fmt.Errorf("invalid estimate value %q", strconv.Itoa(*spec.Estimate))
	}
	cfg, err := s.Config()
	if err != nil {
		return nil, err
	}
	providedID := strings.TrimSpace(spec.ID)
	var forward, reverse []depSpec
	for _, raw := range spec.Deps {
		for _, part := range strings.Split(raw, ",") {
			sp := parseDepSpec(part)
			if sp.id == "" || sp.id == providedID {
				continue
			}
			if !s.Exists(sp.id) {
				return nil, fmt.Errorf("unknown dependency target: %s", sp.id)
			}
			if sp.reverse {
				reverse = append(reverse, sp)
			} else {
				forward = append(forward, sp)
			}
		}
	}
	id := providedID
	reserved := false
	if id == "" {
		id, err = s.NewID(cfg.Prefix)
		if err != nil {
			return nil, err
		}
		reserved = true
	} else if s.Exists(id) {
		return nil, fmt.Errorf("issue %s already exists", id)
	}
	iss := &Issue{
		ID:          id,
		Title:       spec.Title,
		Description: spec.Description,
		Design:      spec.Design,
		Acceptance:  spec.Acceptance,
		Status:      store.StatusOpen,
		Priority:    2,
		IssueType:   "task",
		Assignee:    spec.Assignee,
		Owner:       spec.Owner,
		ExternalRef: spec.ExternalRef,
		CreatedAt:   store.NewT(now),
		CreatedBy:   spec.Actor,
		UpdatedAt:   store.NewT(now),
		Labels:      store.NormalizeLabels(spec.Labels),
	}
	if spec.Priority != nil {
		iss.Priority = *spec.Priority
	}
	if spec.Type != "" {
		iss.IssueType = spec.Type
	}
	if spec.Estimate != nil && *spec.Estimate > 0 {
		n := *spec.Estimate
		iss.EstimatedMinutes = &n
	}
	for _, sp := range forward {
		iss.AddDependency(store.Dependency{
			DependsOnID: sp.id, Type: sp.typ,
			CreatedAt: store.NewT(now), CreatedBy: spec.Actor,
		})
	}
	// wroteNew tracks the EXPLICIT-id case: reserved is false there, but a
	// successful Save(iss) still put the file on disk, so rollback must
	// remove it too — a mid-loop reverse failure leaves no residue.
	wroteNew := false
	rollback := func() {
		if reserved || wroteNew {
			_ = os.Remove(s.Path(id))
		}
	}
	// DELIBERATE DEVIATION from cmdCreate's failure path (the success path
	// is byte-identical): the CLI loads reverse targets one at a time AFTER
	// saving the new issue, so a later target failing Load/Save leaves
	// earlier targets with dangling edges to a removed id. Here every
	// reverse target is validated BEFORE any write, and a mid-loop Save
	// failure unwinds the reverse edges already saved and removes the new
	// issue file (reserved OR explicitly written).
	reverseIssues := make([]*Issue, 0, len(reverse))
	for _, sp := range reverse {
		other, err := s.Load(sp.id)
		if err != nil {
			rollback()
			return nil, err
		}
		reverseIssues = append(reverseIssues, other)
	}
	if err := s.Save(iss); err != nil {
		rollback()
		return nil, err
	}
	wroteNew = true
	var saved []*Issue
	for _, other := range reverseIssues {
		if other.AddDependency(store.Dependency{
			DependsOnID: id, Type: store.DepBlocks,
			CreatedAt: store.NewT(now), CreatedBy: spec.Actor,
		}) {
			if err := s.Save(other); err != nil {
				for _, prev := range saved {
					if prev.RemoveDependency(id, "") {
						_ = s.Save(prev) // best-effort unwind
					}
				}
				rollback()
				return nil, err
			}
			saved = append(saved, other)
		}
	}
	return iss, nil
}

// depSpec is one parsed deps entry, matching the CLI's parseDepSpec.
type depSpec struct {
	id       string
	typ      string
	explicit bool
	reverse  bool
}

func parseDepSpec(raw string) depSpec {
	spec := depSpec{id: strings.TrimSpace(raw), typ: store.DepBlocks}
	if spec.id == "" {
		return spec
	}
	if k, v, ok := strings.Cut(spec.id, ":"); ok {
		spec.explicit = true
		spec.typ = strings.ToLower(strings.TrimSpace(k))
		spec.id = strings.TrimSpace(v)
	}
	if !spec.explicit {
		spec.typ = store.DepBlocks
		return spec
	}
	switch spec.typ {
	case "blocks":
		spec.reverse = true
	case "", "blocked-by", "blocked_by", "depends-on", "depends_on", "depends":
		spec.typ = store.DepBlocks
	}
	spec.typ = store.NormalizeDepType(spec.typ)
	return spec
}
