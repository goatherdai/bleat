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
	s.mu.Lock()
	defer s.mu.Unlock()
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
	cfg, err := s.config()
	if err != nil {
		return nil, err
	}
	providedID := strings.TrimSpace(spec.ID)
	var forward, reverse []DepSpec
	for _, raw := range spec.Deps {
		for _, part := range strings.Split(raw, ",") {
			sp := ParseDepSpec(part)
			if sp.ID == "" || sp.ID == providedID {
				continue
			}
			if _, err := ValidateDepType(sp.Type); err != nil {
				return nil, err
			}
			if !s.exists(sp.ID) {
				return nil, fmt.Errorf("unknown dependency target: %s", sp.ID)
			}
			if sp.Reverse {
				reverse = append(reverse, sp)
			} else {
				forward = append(forward, sp)
			}
		}
	}
	id := providedID
	reserved := false
	if id == "" {
		id, err = s.newID(cfg.Prefix)
		if err != nil {
			return nil, err
		}
		reserved = true
	} else if s.exists(id) {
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
			DependsOnID: sp.ID, Type: sp.Type,
			CreatedAt: store.NewT(now), CreatedBy: spec.Actor,
		})
	}
	// wroteNew tracks the EXPLICIT-id case: reserved is false there, but a
	// successful Save(iss) still put the file on disk, so rollback must
	// remove it too — a mid-loop reverse failure leaves no residue.
	wroteNew := false
	rollback := func() {
		if reserved || wroteNew {
			_ = os.Remove(s.path(id))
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
		other, err := s.load(sp.ID)
		if err != nil {
			rollback()
			return nil, err
		}
		reverseIssues = append(reverseIssues, other)
	}
	if err := s.save(iss); err != nil {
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
			if err := s.save(other); err != nil {
				for _, prev := range saved {
					if prev.RemoveDependency(id, "") {
						_ = s.save(prev) // best-effort unwind
					}
				}
				rollback()
				return nil, err
			}
			saved = append(saved, other)
		}
	}
	if err := s.commitWrite("bleat: create " + iss.ID); err != nil {
		return nil, err
	}
	return iss, nil
}

// DepSpec is one parsed deps entry in the CLI's `id` / `type:id` spec
// syntax. ParseDepSpec is the ONE parse step shared by Create and
// internal/cli's cmdCreate, so the spec PARSING cannot drift between
// surfaces; create's comma-split, self-skip, partition and reverse-write
// policy still lives in both.
//
// Construct via ParseDepSpec, never by hand: Reverse is DERIVED (true iff
// a `blocks:` prefix was parsed), so a hand-built DepSpec{ID: ..., Type: ...}
// silently gets Reverse=false and stores the edge on the wrong issue —
// the same trap as a hand-built Index (see types.go). Reverse marks a
// `blocks:` spec, whose edge is stored on the target instead.
type DepSpec struct {
	ID      string
	Type    string
	Reverse bool
}

// ParseDepSpec parses one deps entry: a bare id defaults to blocks; a
// `type:id` prefix selects the (normalized) dependency type, and `blocks:`
// reverses the edge onto the target.
func ParseDepSpec(raw string) DepSpec {
	spec := DepSpec{ID: strings.TrimSpace(raw), Type: store.DepBlocks}
	if spec.ID == "" {
		return spec
	}
	explicit := false
	if k, v, ok := strings.Cut(spec.ID, ":"); ok {
		explicit = true
		spec.Type = strings.ToLower(strings.TrimSpace(k))
		spec.ID = strings.TrimSpace(v)
	}
	if !explicit {
		spec.Type = store.DepBlocks
		return spec
	}
	switch spec.Type {
	case "blocks":
		spec.Reverse = true
	case "", "blocked-by", "blocked_by", "depends-on", "depends_on", "depends":
		spec.Type = store.DepBlocks
	}
	spec.Type = store.NormalizeDepType(spec.Type)
	return spec
}
