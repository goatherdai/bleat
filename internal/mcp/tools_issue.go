package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/goatherdai/bleat"
)

// filterIn is the shared list/ready query vocabulary (the CLI's filter
// flags, snake_cased). Limit is a pointer so absent (default policy) is
// distinct from an explicit 0 (uncapped).
type filterIn struct {
	Status     []string `json:"status,omitempty" jsonschema:"status filter; default open+in_progress for list, open for ready"`
	Priority   *int     `json:"priority,omitempty" jsonschema:"exact priority match (0-4)"`
	Type       string   `json:"type,omitempty" jsonschema:"issue type filter"`
	Assignee   string   `json:"assignee,omitempty" jsonschema:"assignee filter"`
	NoAssignee bool     `json:"no_assignee,omitempty" jsonschema:"only unassigned issues"`
	Labels     []string `json:"labels,omitempty" jsonschema:"all-of label filter"`
	LabelAny   []string `json:"label_any,omitempty" jsonschema:"any-of label filter"`
	Title      string   `json:"title,omitempty" jsonschema:"title substring filter"`
	Parent     string   `json:"parent,omitempty" jsonschema:"only children of this parent id"`
	Sort       string   `json:"sort,omitempty" jsonschema:"hybrid (default), priority, oldest, newest or id"`
	Limit      *int     `json:"limit,omitempty" jsonschema:"max rows; 0 = all; defaults: list uncapped, ready 100"`
}

func (f filterIn) filter() (bleat.Filter, error) {
	flt := bleat.Filter{
		Statuses: f.Status, Priority: f.Priority, Type: f.Type,
		Assignee: f.Assignee, NoAssignee: f.NoAssignee, Labels: f.Labels,
		LabelAny: f.LabelAny, TitleContains: f.Title, Parent: f.Parent, Sort: f.Sort,
	}
	// Validate the limit here; APPLYING it is the caller's choice: list
	// sets Filter.Limit, ready caps through bleat.CapReady — one spelling
	// of the cap, no dead assignment.
	if f.Limit != nil {
		if err := bleat.ValidateLimit(*f.Limit); err != nil {
			return flt, err
		}
	}
	return flt, nil
}

type createIn struct {
	Title       string   `json:"title,omitempty" jsonschema:"issue title (required)"`
	Description string   `json:"description,omitempty" jsonschema:"issue description"`
	Design      string   `json:"design,omitempty" jsonschema:"design notes"`
	Acceptance  string   `json:"acceptance_criteria,omitempty" jsonschema:"acceptance criteria"`
	ID          string   `json:"id,omitempty" jsonschema:"explicit id; generated from the store prefix when absent"`
	Type        string   `json:"issue_type,omitempty" jsonschema:"issue type (default task)"`
	Priority    *int     `json:"priority,omitempty" jsonschema:"priority 0-4 (default 2)"`
	Assignee    string   `json:"assignee,omitempty" jsonschema:"assignee"`
	Owner       string   `json:"owner,omitempty" jsonschema:"owner"`
	ExternalRef string   `json:"external_ref,omitempty" jsonschema:"external reference URL"`
	Labels      []string `json:"labels,omitempty" jsonschema:"labels (state-duplicating labels are dropped)"`
	Deps        []string `json:"deps,omitempty" jsonschema:"dependency specs: id or type:id; a blocks: prefix stores the edge on the target"`
	Estimate    *int     `json:"estimated_minutes,omitempty" jsonschema:"estimated minutes (>= 0; 0 omitted)"`
	Actor       string   `json:"actor,omitempty" jsonschema:"actor for created_by (default: server actor)"`
}

type idsIn struct {
	IDs []string `json:"ids,omitempty" jsonschema:"issue ids (comma-split like CLI operands)"`
}

type closeIn struct {
	IDs    []string `json:"ids,omitempty" jsonschema:"issue ids (comma-split like CLI operands)"`
	Reason string   `json:"reason,omitempty" jsonschema:"close reason (default Closed)"`
}

type updateIn struct {
	ID          string  `json:"id,omitempty" jsonschema:"issue id (required)"`
	Status      *string `json:"status,omitempty" jsonschema:"open, in_progress or closed; present-empty is a no-op (CLI parity)"`
	Priority    *int    `json:"priority,omitempty" jsonschema:"priority 0-4"`
	Title       *string `json:"title,omitempty" jsonschema:"new title; empty string refused"`
	Description *string `json:"description,omitempty" jsonschema:"new description; empty string clears"`
	Design      *string `json:"design,omitempty" jsonschema:"new design notes; empty string clears"`
	Acceptance  *string `json:"acceptance_criteria,omitempty" jsonschema:"new acceptance criteria; empty string clears"`
	Assignee    *string `json:"assignee,omitempty" jsonschema:"new assignee; empty string clears"`
	ExternalRef *string `json:"external_ref,omitempty" jsonschema:"new external reference; empty string clears"`
	Notes       string  `json:"notes,omitempty" jsonschema:"text appended to the notes"`
	Claim       bool    `json:"claim,omitempty" jsonschema:"atomic claim: assignee + in_progress + started_at; refuses closed issues"`
	Actor       string  `json:"actor,omitempty" jsonschema:"actor for the claim (default: server actor)"`
}

type claimIn struct {
	ID    string `json:"id,omitempty" jsonschema:"issue id (required)"`
	Actor string `json:"actor,omitempty" jsonschema:"claiming actor (default: server actor)"`
}

func registerIssueTools(s *Server) {
	add(s, "create", "Create an issue. Returns the issue object envelope (with comments).",
		func(st *bleat.Store, in createIn) (string, error) {
			iss, err := st.Create(bleat.CreateSpec{
				Title: in.Title, Description: in.Description, Design: in.Design,
				Acceptance: in.Acceptance, ID: in.ID, Type: in.Type, Priority: in.Priority,
				Assignee: in.Assignee, Owner: in.Owner, ExternalRef: in.ExternalRef,
				Labels: in.Labels, Deps: in.Deps, Estimate: in.Estimate,
				Actor: s.actorOr(in.Actor),
			}, time.Now())
			if err != nil {
				return "", err
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			if i2, found := ix.Get(iss.ID); found {
				iss = i2
			}
			return bleat.IssueJSON(iss, ix), nil
		})

	add(s, "show", "Read issues by id. Returns the show array (every element carries its comments).",
		func(st *bleat.Store, in idsIn) (string, error) {
			ids := operandIDs(in.IDs)
			if len(ids) == 0 {
				return "", fmt.Errorf("show needs an issue id")
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			var out []*bleat.Issue
			for _, id := range ids {
				i, found := ix.Get(id)
				if !found {
					return "", fmt.Errorf("issue not found: %s", id)
				}
				out = append(out, i)
			}
			return bleat.ShowJSON(out, ix), nil
		})

	add(s, "list", "List issues (default open + in_progress, closed excluded; no default limit). Returns the list array (comments omitted).",
		func(st *bleat.Store, in filterIn) (string, error) {
			flt, err := in.filter()
			if err != nil {
				return "", err
			}
			if in.Limit != nil {
				flt.Limit = *in.Limit
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			return bleat.IssuesJSON(ix.List(bleat.DefaultListFilter(flt)), ix), nil
		})

	add(s, "ready", "List open, unblocked issues (default limit 100; limit 0 for all). Returns the list array (comments omitted).",
		func(st *bleat.Store, in filterIn) (string, error) {
			flt, err := in.filter()
			if err != nil {
				return "", err
			}
			limit := bleat.ReadyDefaultLimit
			if in.Limit != nil {
				limit = *in.Limit
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			// INVARIANT: ready callers must NOT set Filter.Limit — both
			// surfaces pass an uncapped filter to ListReady and cap through
			// bleat.CapReady, so ListReady's own truncation branch stays
			// bypassed (one spelling of the cap).
			flt = bleat.DefaultReadyFilter(flt)
			all := ix.ListReady(flt)
			shown := bleat.CapReady(all, limit)
			if len(shown) < len(all) {
				// The CLI's truncation hint VERBATIM, on the diagnostics
				// channel: stdout belongs to the protocol, and the envelope
				// itself must stay byte-identical to the CLI's.
				fmt.Fprintf(s.diagWriter(), "Showing %d of %d ready issues. Use --limit 0 for all.\n", len(shown), len(all))
			}
			return bleat.IssuesJSON(shown, ix), nil
		})

	add(s, "blocked", "List open issues with at least one open blocker. Returns the list array (comments omitted).",
		func(st *bleat.Store, _ emptyIn) (string, error) {
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			return bleat.IssuesJSON(ix.Blocked(), ix), nil
		})

	add(s, "update", "Update an issue: present fields overwrite (present-empty clears the clearable fields; present-empty status is a no-op), notes append, claim is one atomic write. Returns the issue object envelope.",
		func(st *bleat.Store, in updateIn) (string, error) {
			iss, err := st.Update(in.ID, bleat.UpdateSpec{
				Status: in.Status, Priority: in.Priority, Title: in.Title,
				Description: in.Description, Design: in.Design, Acceptance: in.Acceptance,
				Assignee: in.Assignee, ExternalRef: in.ExternalRef, Notes: in.Notes,
				Claim: in.Claim, Actor: s.actorOr(in.Actor),
			}, time.Now())
			if err != nil {
				return "", err
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			return bleat.IssueJSON(iss, ix), nil
		})

	add(s, "claim", "Claim an issue: assignee + in_progress + started_at in one atomic write; refuses closed issues. Returns the issue object envelope.",
		func(st *bleat.Store, in claimIn) (string, error) {
			if strings.TrimSpace(in.ID) == "" {
				// MCP-only verb: its own message, not update's (a named
				// adaptation in docs/MCP.md, Errors).
				return "", fmt.Errorf("claim needs an issue id")
			}
			iss, err := st.Update(in.ID, bleat.UpdateSpec{Claim: true, Actor: s.actorOr(in.Actor)}, time.Now())
			if err != nil {
				return "", err
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			return bleat.IssueJSON(iss, ix), nil
		})

	add(s, "close", "Close issues (empty reason defaults to Closed). Returns the array of issue objects (with comments).",
		func(st *bleat.Store, in closeIn) (string, error) {
			ids := operandIDs(in.IDs)
			if len(ids) == 0 {
				return "", fmt.Errorf("close needs an issue id")
			}
			for _, id := range ids {
				iss, err := st.Load(id)
				if err != nil {
					return "", err
				}
				if err := st.CloseIssue(iss, in.Reason, time.Now()); err != nil {
					return "", err
				}
			}
			return stateChangeJSON(st, ids)
		})

	add(s, "reopen", "Reopen issues. Returns the array of issue objects (with comments).",
		func(st *bleat.Store, in idsIn) (string, error) {
			ids := operandIDs(in.IDs)
			if len(ids) == 0 {
				return "", fmt.Errorf("reopen needs an issue id")
			}
			for _, id := range ids {
				iss, err := st.Load(id)
				if err != nil {
					return "", err
				}
				if err := st.Reopen(iss, time.Now()); err != nil {
					return "", err
				}
			}
			return stateChangeJSON(st, ids)
		})
}

// stateChangeJSON renders the close/reopen result exactly as the CLI's
// renderStateChange: a fresh index, the found issues, the show presenter.
func stateChangeJSON(st *bleat.Store, ids []string) (string, error) {
	ix, err := st.Index()
	if err != nil {
		return "", err
	}
	out := make([]*bleat.Issue, 0, len(ids))
	for _, id := range ids {
		if i, found := ix.Get(id); found {
			out = append(out, i)
		}
	}
	return bleat.ShowJSON(out, ix), nil
}
