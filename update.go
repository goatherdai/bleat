package bleat

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// UpdateSpec is the input to Update, mirroring the `bleat update` flag
// vocabulary. A non-nil pointer means the field was PRESENT. For the
// clearable string fields (Assignee, Description, Design, Acceptance,
// ExternalRef) a present empty string CLEARS the field; a present-empty
// Title is refused; a present-empty Status is a NO-OP, exactly like the
// CLI's `--status=` guard (v != ""). Priority is typed: nil means absent.
// Notes is appended when non-empty. Claim performs the atomic claim write
// (assignee + in_progress + started_at) instead of Save.
type UpdateSpec struct {
	Status      *string
	Priority    *int
	Title       *string
	Description *string
	Design      *string
	Acceptance  *string
	Assignee    *string
	ExternalRef *string
	Notes       string
	Claim       bool
	Actor       string
}

// Update composes the `bleat update` policy over Load/Save/Claim: closed
// issues refuse a claim, status and priority are validated, a present-empty
// title is refused, present fields overwrite (empty clears), notes append,
// and a call that changes nothing is refused. Validation messages follow
// the CLI with flag spellings adapted for flag-free callers (docs/MCP.md,
// Errors). The returned issue is the saved (normalized) one; render it
// with IssueJSON over a fresh Index for the CLI-identical envelope.
func (s *Store) Update(id string, spec UpdateSpec, now time.Time) (*Issue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("update needs an issue id")
	}
	iss, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if spec.Claim && iss.IsClosed() {
		return nil, fmt.Errorf("cannot claim closed issue %s", id)
	}
	changed := false
	// Present-empty status is a no-op, exactly like the CLI's `--status=`
	// guard (v != ""): it neither validates nor marks the issue changed.
	if spec.Status != nil && *spec.Status != "" {
		v := *spec.Status
		if v != StatusOpen && v != StatusInProgress && v != StatusClosed {
			return nil, fmt.Errorf("invalid status value %q: use open, in_progress or closed", v)
		}
		iss.Status = v
		changed = true
	}
	if spec.Priority != nil {
		if *spec.Priority < 0 || *spec.Priority > 4 {
			return nil, errors.New("priority must be 0-4")
		}
		iss.Priority = *spec.Priority
		changed = true
	}
	if spec.Title != nil && strings.TrimSpace(*spec.Title) == "" {
		return nil, errors.New("title cannot be empty")
	}
	for _, f := range []struct{ src, dst *string }{
		{spec.Assignee, &iss.Assignee},
		{spec.Title, &iss.Title},
		{spec.Description, &iss.Description},
		{spec.Design, &iss.Design},
		{spec.Acceptance, &iss.Acceptance},
		{spec.ExternalRef, &iss.ExternalRef},
	} {
		if f.src != nil {
			*f.dst = *f.src
			changed = true
		}
	}
	if spec.Notes != "" {
		if iss.Notes == "" {
			iss.Notes = spec.Notes
		} else {
			iss.Notes += "\n" + spec.Notes
		}
		changed = true
	}
	if spec.Claim {
		changed = true
	}
	if !changed {
		return nil, errors.New("nothing to update")
	}
	iss.UpdatedAt = NewT(now)
	if spec.Claim {
		if err := s.claim(iss, spec.Actor, now); err != nil {
			return nil, err
		}
	} else if err := s.save(iss); err != nil {
		return nil, err
	}
	if err := s.commitWrite("bleat: update " + iss.ID); err != nil {
		return nil, err
	}
	return iss, nil
}
