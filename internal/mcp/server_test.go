package mcp_test

// Server behavior: tools/list completeness, the error contract (tool errors,
// never crashes), claim semantics, and serialized concurrent writes.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/goatherdai/bleat"
	bleatmcp "github.com/goatherdai/bleat/internal/mcp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect attaches a test client to srv over the in-memory transport pair.
func connect(t *testing.T, srv *bleatmcp.Server) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "behavior", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { cs.Close(); ss.Close() })
	return cs
}

func callTool(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			text = tc.Text
			break
		}
	}
	return text, res.IsError
}

func TestToolsListCompleteness(t *testing.T) {
	p := newPair(t)
	want := []string{
		"create", "show", "list", "ready", "blocked", "update", "claim",
		"close", "reopen", "dep", "comment", "comments", "note", "stats",
		"search", "remember", "recall", "memories", "forget", "doctor", "where",
	}
	var got []string
	cursor := ""
	for {
		res, err := p.cs.ListTools(context.Background(), &sdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		for _, tl := range res.Tools {
			got = append(got, tl.Name)
			if tl.InputSchema == nil {
				t.Fatalf("tool %s has no input schema", tl.Name)
			}
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("tools/list = %v, want %v", got, want)
	}
}

func TestNotInitializedToolError(t *testing.T) {
	// BLEAT_DIR short-circuits the upward walk, so a nonexistent target
	// guarantees no ancestor's live store can be found (the dispatch
	// worktree itself carries an .issues/ above TMPDIR).
	dir := t.TempDir()
	t.Setenv("BLEAT_DIR", filepath.Join(dir, "absent", ".issues"))
	srv := bleatmcp.NewServer("test", bleatmcp.Options{Cwd: dir, Actor: "tester"})
	cs := connect(t, srv)
	cases := []struct {
		tool string
		in   map[string]any
	}{
		{"show", map[string]any{"ids": []string{"bt-x"}}},
		{"stats", map[string]any{}},
		{"where", map[string]any{}},
		{"create", map[string]any{"title": "t"}},
	}
	for _, c := range cases {
		text, isErr := callTool(t, cs, c.tool, c.in)
		if !isErr || !strings.Contains(text, "no bleat store found") || !strings.Contains(text, bleat.NotInitializedHint) {
			t.Fatalf("%s without store: isErr=%v text=%q, want the init hint", c.tool, isErr, text)
		}
	}
	// The session survives: a later call still works (no crash).
	if _, isErr := callTool(t, cs, "stats", map[string]any{}); !isErr {
		t.Fatalf("expected the store error again")
	}
}

func TestErrorPaths(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	cases := []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"show", map[string]any{"ids": []string{"bt-nope"}}, "issue not found: bt-nope"},
		{"show", map[string]any{}, "show needs an issue id"},
		{"comment", map[string]any{"id": "bt-one", "text": "   "}, "comment needs text"},
		{"comment", map[string]any{"id": "bt-one"}, "comment needs text"},
		{"note", map[string]any{"id": "bt-one", "text": ""}, "note needs text"},
		{"create", map[string]any{}, "title required"},
		{"create", map[string]any{"title": "t", "priority": 9}, "priority must be 0-4"},
		{"create", map[string]any{"title": "t", "id": "bt-one"}, "issue bt-one already exists"},
		{"create", map[string]any{"title": "t", "deps": []string{"bt-ghost"}}, "unknown dependency target: bt-ghost"},
		{"update", map[string]any{"id": "bt-one"}, "nothing to update"},
		{"update", map[string]any{"id": "bt-one", "status": "bogus"}, `invalid status value "bogus": use open, in_progress or closed`},
		{"update", map[string]any{"id": "bt-one", "status": ""}, "nothing to update"},
		{"claim", map[string]any{}, "claim needs an issue id"},
		{"create", map[string]any{"title": "t", "estimated_minutes": -1}, `invalid estimate value "-1"`},
		{"ready", map[string]any{"limit": -1}, `invalid limit value "-1"`},
		{"search", map[string]any{"query": "x", "limit": -2}, `invalid limit value "-2"`},
		{"search", map[string]any{}, "search needs a query"},
		{"dep", map[string]any{"action": "add", "id": "bt-one", "depends_on_id": "bt-ghost"}, "unknown dependency target: bt-ghost"},
		{"dep", map[string]any{"action": "bogus", "id": "bt-one"}, `unknown dep action "bogus"`},
		{"recall", map[string]any{}, "recall needs a memory key"},
		{"forget", map[string]any{}, "forget needs a memory key"},
		{"remember", map[string]any{}, "remember needs text"},
	}
	for _, c := range cases {
		text, isErr := p.call(t, c.tool, c.in)
		if !isErr || !strings.Contains(text, c.want) {
			t.Fatalf("%s %v: isErr=%v text=%q, want %q", c.tool, c.in, isErr, text, c.want)
		}
	}
}

func TestClaimSemantics(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	decode := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatalf("decode %q: %v", s, err)
		}
		return m
	}
	out := p.mustCall(t, "claim", map[string]any{"id": "bt-one"})
	m := decode(out)
	if m["status"] != "in_progress" || m["assignee"] != "tester" || m["started_at"] == "" || m["started_at"] == nil {
		t.Fatalf("claim envelope = %s", out)
	}
	// Re-claim keeps the prior assignee (store policy), refreshes started_at.
	out = p.mustCall(t, "claim", map[string]any{"id": "bt-one", "actor": "bob"})
	if m = decode(out); m["assignee"] != "tester" {
		t.Fatalf("re-claim assignee = %v, want prior tester", m["assignee"])
	}
	// update with claim:true is the same composition.
	out = p.mustCall(t, "update", map[string]any{"id": "bt-two", "claim": true, "actor": "carol"})
	if m = decode(out); m["status"] != "in_progress" || m["assignee"] != "carol" {
		t.Fatalf("update --claim envelope = %s", out)
	}
	// Closed issues refuse the claim.
	p.mustCall(t, "close", map[string]any{"ids": []string{"bt-three"}})
	text, isErr := p.call(t, "claim", map[string]any{"id": "bt-three"})
	if !isErr || text != "cannot claim closed issue bt-three" {
		t.Fatalf("claim closed: isErr=%v text=%q", isErr, text)
	}
}

func TestConcurrentCreatesSerialize(t *testing.T) {
	p := newPair(t)
	const n = 10
	var wg sync.WaitGroup
	outs := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := p.cs.CallTool(context.Background(), &sdk.CallToolParams{
				Name:      "create",
				Arguments: map[string]any{"title": fmt.Sprintf("concurrent %d", i)},
			})
			if err != nil {
				errs[i] = err
				return
			}
			if res.IsError {
				errs[i] = fmt.Errorf("tool error: %v", res.Content)
				return
			}
			if tc, ok := res.Content[0].(*sdk.TextContent); ok {
				outs[i] = tc.Text
			}
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, out := range outs {
		if errs[i] != nil {
			t.Fatalf("create %d: %v", i, errs[i])
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("create %d decode: %v", i, err)
		}
		id, _ := m["id"].(string)
		if id == "" || seen[id] {
			t.Fatalf("create %d: duplicate or empty id %q", i, id)
		}
		seen[id] = true
	}
	stats := decodeStats(t, p.mustCall(t, "stats", map[string]any{}))
	if stats["total"] != float64(n) {
		t.Fatalf("stats total = %v, want %d", stats["total"], n)
	}
}

func decodeStats(t *testing.T, s string) map[string]any {
	t.Helper()
	var env struct {
		Summary map[string]any `json:"summary"`
	}
	if err := json.Unmarshal([]byte(s), &env); err != nil {
		t.Fatalf("stats decode: %v", err)
	}
	return env.Summary
}

// Pins the documented SDK contract against an SDK bump: unknown input
// fields are rejected as JSON-RPC invalid-params BEFORE the handler, and
// the session survives (a follow-up call succeeds).
func TestUnknownInputFieldRejectedSessionSurvives(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	_, err := p.cs.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "show",
		Arguments: map[string]any{"ids": []string{"bt-one"}, "bogus_field": 1},
	})
	if err == nil {
		t.Fatalf("expected an invalid-params error for the unknown field")
	}
	if !strings.Contains(err.Error(), "invalid params") || !strings.Contains(err.Error(), "bogus_field") {
		t.Fatalf("error = %v, want invalid params naming bogus_field", err)
	}
	if out := p.mustCall(t, "show", map[string]any{"ids": []string{"bt-one"}}); !strings.Contains(out, "bt-one") {
		t.Fatalf("follow-up call after rejection failed: %s", out)
	}
}

// Run over a data-then-EOF stdin is a CLEAN shutdown (nil), the same
// contract as an empty reader. This is the seam where the SDK's flattened
// "server is closing: EOF" error surfaces: internal/jsonrpc2's
// shuttingDown wraps its INTERNAL ErrServerClosing WireError with
// %w: %v, so the EOF detail is not errors.Is-reachable. Run must
// normalize it (classifyShutdown); pre-fix this test fails with
// "server is closing: EOF".
func TestRunDataThenEOFCleanShutdown(t *testing.T) {
	lines := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"probe","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	var out bytes.Buffer
	srv := bleatmcp.NewServer("test", bleatmcp.Options{
		Cwd: t.TempDir(), Actor: "tester",
		Stdin: io.NopCloser(strings.NewReader(lines)), Stdout: &out,
	})
	if err := srv.Run(context.Background()); err != nil {
		t.Fatalf("Run on data-then-EOF stdin: %v, want nil (clean shutdown)", err)
	}
}
