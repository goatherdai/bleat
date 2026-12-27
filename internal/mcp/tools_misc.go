package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/goatherdai/bleat"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type emptyIn struct{}

type searchIn struct {
	Query  string   `json:"query,omitempty" jsonschema:"title/id substring, case-insensitive (required)"`
	Status []string `json:"status,omitempty" jsonschema:"status filter; default all statuses"`
	Labels []string `json:"labels,omitempty" jsonschema:"all-of label filter"`
	Sort   string   `json:"sort,omitempty" jsonschema:"hybrid (default), priority, oldest, newest or id"`
	Limit  *int     `json:"limit,omitempty" jsonschema:"max rows; 0 = all; default 50 (silent)"`
}

type rememberIn struct {
	Text string `json:"text,omitempty" jsonschema:"memory text (required)"`
	Key  string `json:"key,omitempty" jsonschema:"memory key; derived from the text when absent"`
}

type keyIn struct {
	Key string `json:"key,omitempty" jsonschema:"memory key (required)"`
}

type memoriesIn struct {
	Keyword string `json:"keyword,omitempty" jsonschema:"key/value substring filter; empty lists everything"`
}

func registerMiscTools(s *Server) {
	add(s, "stats", "Summary counts for the whole store. Returns {\"summary\":{...}}.",
		func(st *bleat.Store, _ emptyIn) (string, error) {
			sts, err := st.Stats()
			if err != nil {
				return "", err
			}
			return bleat.StatsJSON(sts), nil
		})

	add(s, "search", "Search issue titles and ids (never descriptions), all statuses by default, default limit 50. Returns the list array (comments omitted).",
		func(st *bleat.Store, in searchIn) (string, error) {
			query := strings.TrimSpace(in.Query)
			if query == "" {
				return "", fmt.Errorf("search needs a query")
			}
			limit := bleat.SearchDefaultLimit
			if in.Limit != nil {
				if err := bleat.ValidateLimit(*in.Limit); err != nil {
					return "", err
				}
				limit = *in.Limit
			}
			flt := bleat.Filter{Statuses: in.Status, Labels: in.Labels, Sort: in.Sort}
			issues, err := st.Search(query, flt, limit)
			if err != nil {
				return "", err
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			return bleat.IssuesJSON(issues, ix), nil
		})

	add(s, "remember", "Store a memory (key derived from the text unless given). Returns {action:created|updated,key,value}.",
		func(st *bleat.Store, in rememberIn) (string, error) {
			text := strings.TrimSpace(in.Text)
			if text == "" {
				return "", fmt.Errorf("remember needs text")
			}
			m, existed, err := st.Remember(text, in.Key, time.Now())
			if err != nil {
				return "", err
			}
			return bleat.RememberActionJSON(existed, m.Key, m.Value), nil
		})

	add(s, "recall", "Read a memory. Returns {found:bool,key,value}; found=false is not an error.",
		func(st *bleat.Store, in keyIn) (string, error) {
			key := strings.TrimSpace(in.Key)
			if key == "" {
				return "", fmt.Errorf("recall needs a memory key")
			}
			m, found, err := st.LoadMemory(key)
			if err != nil {
				return "", err
			}
			value := ""
			if found && m != nil {
				value = m.Value
			}
			return bleat.RecallResultJSON(found, key, value), nil
		})

	add(s, "memories", "List memories as an array of {key,value,created_at,updated_at} objects.",
		func(st *bleat.Store, in memoriesIn) (string, error) {
			mems, err := st.SearchMemories(strings.TrimSpace(in.Keyword))
			if err != nil {
				return "", err
			}
			return bleat.MemoriesArrayJSON(mems), nil
		})

	add(s, "forget", "Delete a memory. Returns {deleted:bool,key}; a missing key is not an error.",
		func(st *bleat.Store, in keyIn) (string, error) {
			key := strings.TrimSpace(in.Key)
			if key == "" {
				return "", fmt.Errorf("forget needs a memory key")
			}
			deleted, err := st.Forget(key)
			if err != nil {
				return "", err
			}
			return bleat.ForgetResultJSON(deleted, key), nil
		})

	add(s, "where", "Locate the store. Returns {path,prefix,issue_count,mode}.",
		func(st *bleat.Store, _ emptyIn) (string, error) {
			w, err := st.Where()
			if err != nil {
				return "", err
			}
			return bleat.WhereJSON(w.Path, w.Prefix, w.IssueCount, string(w.Mode)), nil
		})

	// doctor mirrors the CLI's exit semantics: an unhealthy report is a
	// failure (isError, like exit 1) but still carries the full envelope,
	// which the CLI prints to stdout even on exit 1.
	sdk.AddTool(s.sdk, &sdk.Tool{
		Name:        "doctor",
		Description: "Validate the store. Returns {healthy:bool,checks:[{name,status,details}]}; an unhealthy report sets isError (the CLI's exit 1).",
	}, func(_ context.Context, _ *sdk.CallToolRequest, _ emptyIn) (*sdk.CallToolResult, any, error) {
		var rep *bleat.DoctorReport
		if err := s.withStore(func(st *bleat.Store) error {
			var err error
			rep, err = st.Doctor()
			return err
		}); err != nil {
			return nil, nil, err
		}
		res := textResult(bleat.DoctorJSON(rep))
		res.IsError = !rep.Healthy
		return res, nil, nil
	})
}
