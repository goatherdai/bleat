package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/goatherdai/bleat"
)

type depIn struct {
	Action      string `json:"action,omitempty" jsonschema:"add, remove or list (required)"`
	ID          string `json:"id,omitempty" jsonschema:"the dependent issue id (required)"`
	DependsOnID string `json:"depends_on_id,omitempty" jsonschema:"the target issue id (required for add/remove)"`
	Type        string `json:"type,omitempty" jsonschema:"blocks (default), related, parent, discovered-from or duplicates; legacy spellings normalized; unknown types rejected"`
	Actor       string `json:"actor,omitempty" jsonschema:"actor for created_by on add (default: server actor)"`
}

type commentIn struct {
	ID    string `json:"id,omitempty" jsonschema:"issue id (required)"`
	Text  string `json:"text,omitempty" jsonschema:"comment text (required; whitespace-only refused)"`
	Actor string `json:"actor,omitempty" jsonschema:"comment author (default: server actor)"`
}

type noteIn struct {
	ID   string `json:"id,omitempty" jsonschema:"issue id (required)"`
	Text string `json:"text,omitempty" jsonschema:"note text (required; appended; whitespace-only refused)"`
}

func registerDepTools(s *Server) {
	add(s, "dep", "Add, remove or list dependency edges. add/remove return {issue_id,depends_on_id,type,action} with the ACHIEVED action (added|removed|unchanged); list returns every edge touching the issue in both directions.",
		func(st *bleat.Store, in depIn) (string, error) {
			// CLI dep operands are UNTRIMMED (cmdDep reads them raw); match
			// that. comment/comments/note below use the CLI's trimmed idArg.
			id := in.ID
			if id == "" {
				return "", fmt.Errorf("dep needs an issue id")
			}
			switch in.Action {
			case "add":
				if in.DependsOnID == "" {
					return "", fmt.Errorf("dep add needs a depends_on_id")
				}
				res, err := st.AddDep(id, in.DependsOnID, in.Type, s.actorOr(in.Actor), time.Now())
				if err != nil {
					return "", err
				}
				return bleat.DepActionResultJSON(id, in.DependsOnID, res), nil
			case "remove":
				if in.DependsOnID == "" {
					return "", fmt.Errorf("dep remove needs a depends_on_id")
				}
				res, err := st.RemoveDep(id, in.DependsOnID, in.Type, time.Now())
				if err != nil {
					return "", err
				}
				return bleat.DepActionResultJSON(id, in.DependsOnID, res), nil
			case "list":
				ix, err := st.Index()
				if err != nil {
					return "", err
				}
				iss, found := ix.Get(id)
				if !found {
					return "", fmt.Errorf("issue not found: %s", id)
				}
				return bleat.DepListJSON(iss, ix.Issues), nil
			default:
				return "", fmt.Errorf("unknown dep action %q", in.Action)
			}
		})

	add(s, "comment", "Append a comment to an issue. Returns the comment object {id,issue_id,author,text,created_at}.",
		func(st *bleat.Store, in commentIn) (string, error) {
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return "", fmt.Errorf("comment needs an issue id")
			}
			if strings.TrimSpace(in.Text) == "" {
				return "", fmt.Errorf("comment needs text")
			}
			iss, err := st.Load(id)
			if err != nil {
				return "", err
			}
			c, err := st.AddComment(iss, s.actorOr(in.Actor), in.Text, time.Now())
			if err != nil {
				return "", err
			}
			return bleat.CommentJSON(iss.ID, c), nil
		})

	add(s, "comments", "Read an issue's comments. Returns the array of comment objects.",
		func(st *bleat.Store, in commentIn) (string, error) {
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return "", fmt.Errorf("comments needs an issue id")
			}
			iss, err := st.Load(id)
			if err != nil {
				return "", err
			}
			return bleat.CommentsJSON(iss.ID, iss.Comments), nil
		})

	add(s, "note", "Append a note line to an issue. Returns the issue object envelope.",
		func(st *bleat.Store, in noteIn) (string, error) {
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return "", fmt.Errorf("note needs an issue id")
			}
			if strings.TrimSpace(in.Text) == "" {
				return "", fmt.Errorf("note needs text")
			}
			iss, err := st.Load(id)
			if err != nil {
				return "", err
			}
			if err := st.AddNote(iss, in.Text, time.Now()); err != nil {
				return "", err
			}
			ix, err := st.Index()
			if err != nil {
				return "", err
			}
			return bleat.IssueJSON(iss, ix), nil
		})
}
