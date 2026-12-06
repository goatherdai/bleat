package mcp_test

// Mutation parity: the same mutation runs through the CLI on one fresh store
// and through MCP on another, with identical explicit ids and inputs. Only
// volatile values (9-digit timestamps, the revision digest, comment UUIDs)
// may differ, so masking those must leave BYTE-IDENTICAL envelopes. Each
// test additionally pins the MCP envelope to the facade renderer over the
// post-mutation state — the exact function the CLI calls — unmasked.

import (
	"regexp"
	"testing"

	"github.com/goatherdai/bleat"
)

var (
	tsRE   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z`)
	revRE  = regexp.MustCompile(`"revision":"[^"]*"`)
	uuidRE = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

func maskVolatile(s string) string {
	s = tsRE.ReplaceAllString(s, "TS")
	s = revRE.ReplaceAllString(s, `"revision":"REV"`)
	return uuidRE.ReplaceAllString(s, "UUID")
}

// issueEnvelope renders the post-state issue object through the facade —
// the same renderer (and bytes) the CLI's object verbs emit.
func issueEnvelope(t *testing.T, dir, id string) string {
	t.Helper()
	st, err := bleat.Discover(dir)
	if err != nil {
		t.Fatalf("Discover %s: %v", dir, err)
	}
	ix, err := st.Index()
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	i, found := ix.Get(id)
	if !found {
		t.Fatalf("issue %s missing post-mutation", id)
	}
	return bleat.IssueJSON(i, ix)
}

func TestCreateMutationParity(t *testing.T) {
	pA, pB := newPair(t), newPair(t)
	pA.mustCLI(t, "create", "dep target", "--id", "bt-dep", "--json")
	pB.mustCLI(t, "create", "dep target", "--id", "bt-dep", "--json")
	cliOut := pA.mustCLI(t, "create", "new issue", "--id", "bt-new", "--priority", "1",
		"--labels", "a,b", "--deps", "bt-dep", "--description", "d", "--design", "des",
		"--acceptance", "acc", "--owner", "own", "--external-ref", "https://example/x",
		"--estimate", "30", "--type", "bug", "--json")
	mcpOut := pB.mustCall(t, "create", map[string]any{
		"title": "new issue", "id": "bt-new", "priority": 1,
		"labels": []string{"a", "b"}, "deps": []string{"bt-dep"}, "description": "d",
		"design": "des", "acceptance_criteria": "acc", "owner": "own",
		"external_ref": "https://example/x", "estimated_minutes": 30, "issue_type": "bug",
	})
	if maskVolatile(cliOut) != maskVolatile(mcpOut) {
		t.Fatalf("create parity:\n cli=%s\n mcp=%s", cliOut, mcpOut)
	}
	if want := issueEnvelope(t, pB.dir, "bt-new"); mcpOut != want {
		t.Fatalf("create envelope != facade post-state renderer:\n mcp=%s\n want=%s", mcpOut, want)
	}
}

func TestUpdateMutationParity(t *testing.T) {
	pA, pB := newPair(t), newPair(t)
	for _, p := range []*pair{pA, pB} {
		p.mustCLI(t, "create", "x", "--id", "bt-x", "--assignee", "alice", "--json")
	}
	cliOut := pA.mustCLI(t, "update", "bt-x", "--status", "in_progress", "--title", "t2",
		"--description", "d2", "--design", "des2", "--acceptance", "acc2",
		"--external-ref", "ref2", "--assignee=", "--priority", "3", "--notes", "n", "--json")
	mcpOut := pB.mustCall(t, "update", map[string]any{
		"id": "bt-x", "status": "in_progress", "title": "t2", "description": "d2",
		"design": "des2", "acceptance_criteria": "acc2", "external_ref": "ref2",
		"assignee": "", "priority": 3, "notes": "n",
	})
	if maskVolatile(cliOut) != maskVolatile(mcpOut) {
		t.Fatalf("update parity:\n cli=%s\n mcp=%s", cliOut, mcpOut)
	}
	if want := issueEnvelope(t, pB.dir, "bt-x"); mcpOut != want {
		t.Fatalf("update envelope != facade post-state renderer:\n mcp=%s\n want=%s", mcpOut, want)
	}
}

func TestNoteMutationParity(t *testing.T) {
	pA, pB := newPair(t), newPair(t)
	for _, p := range []*pair{pA, pB} {
		p.mustCLI(t, "create", "x", "--id", "bt-x", "--json")
	}
	cliOut := pA.mustCLI(t, "note", "bt-x", "hello note", "--json")
	mcpOut := pB.mustCall(t, "note", map[string]any{"id": "bt-x", "text": "hello note"})
	if maskVolatile(cliOut) != maskVolatile(mcpOut) {
		t.Fatalf("note parity:\n cli=%s\n mcp=%s", cliOut, mcpOut)
	}
	if want := issueEnvelope(t, pB.dir, "bt-x"); mcpOut != want {
		t.Fatalf("note envelope != facade post-state renderer:\n mcp=%s\n want=%s", mcpOut, want)
	}
}

func TestCommentMutationParity(t *testing.T) {
	pA, pB := newPair(t), newPair(t)
	for _, p := range []*pair{pA, pB} {
		p.mustCLI(t, "create", "x", "--id", "bt-x", "--json")
	}
	cliOut := pA.mustCLI(t, "comment", "bt-x", "hi there", "--json")
	mcpOut := pB.mustCall(t, "comment", map[string]any{"id": "bt-x", "text": "hi there"})
	if maskVolatile(cliOut) != maskVolatile(mcpOut) {
		t.Fatalf("comment parity:\n cli=%s\n mcp=%s", cliOut, mcpOut)
	}
	// The returned comment object must equal the facade renderer over the
	// persisted comment (same UUID, same timestamp — no masking needed).
	st, err := bleat.Discover(pB.dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	iss, err := st.Load("bt-x")
	if err != nil || len(iss.Comments) != 1 {
		t.Fatalf("post-state comments: err=%v n=%d", err, len(iss.Comments))
	}
	if want := bleat.CommentJSON("bt-x", iss.Comments[0]); mcpOut != want {
		t.Fatalf("comment envelope != facade post-state renderer:\n mcp=%s\n want=%s", mcpOut, want)
	}
}
