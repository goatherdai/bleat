package mcp_test

// Byte-parity proof: for the same store state, an MCP tool's text content
// must equal the CLI's --json envelope bytes (the CLI's trailing println
// newline aside). Read verbs are compared on ONE shared store; close/reopen
// are compared against the CLI's show presenter over the post-mutation
// state (the same ShowJSON bytes renderStateChange emits); timestamp-free
// envelopes (dep action, remember/recall/forget) are compared by replaying
// the achieved outcome on both surfaces. Volatile-field masking is used only
// in mutation_parity_test.go, where two fresh stores run the same mutation.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/cli"
	bleatmcp "github.com/goatherdai/bleat/internal/mcp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type pair struct {
	dir  string
	env  *cli.Env
	out  *bytes.Buffer
	errb *bytes.Buffer
	diag *bytes.Buffer
	cs   *sdk.ClientSession
}

func newPair(t *testing.T) *pair {
	t.Helper()
	// Clear BLEAT_DIR so discovery walks up from each surface's own cwd.
	t.Setenv("BLEAT_DIR", "")
	dir := t.TempDir()
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	env := &cli.Env{Stdout: out, Stderr: errb, Cwd: dir, Actor: "tester"}
	if code := cli.Run([]string{"init", "--prefix", "bt"}, env); code != 0 {
		t.Fatalf("init: exit %d, stderr=%s", code, errb.String())
	}
	diag := &bytes.Buffer{}
	srv := bleatmcp.NewServer("test", bleatmcp.Options{Cwd: dir, Actor: "tester", Stderr: diag})
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "parity", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { cs.Close(); ss.Close() })
	return &pair{dir: dir, env: env, out: out, errb: errb, diag: diag, cs: cs}
}

func (p *pair) cli(t *testing.T, args ...string) (string, int) {
	t.Helper()
	p.out.Reset()
	p.errb.Reset()
	code := cli.Run(args, p.env)
	return strings.TrimSpace(p.out.String()), code
}

func (p *pair) mustCLI(t *testing.T, args ...string) string {
	t.Helper()
	s, code := p.cli(t, args...)
	if code != 0 {
		t.Fatalf("cli %v: exit %d, stderr=%s", args, code, p.errb.String())
	}
	return s
}

func (p *pair) call(t *testing.T, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := p.cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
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

func (p *pair) mustCall(t *testing.T, name string, args map[string]any) string {
	t.Helper()
	text, isErr := p.call(t, name, args)
	if isErr {
		t.Fatalf("tool %s errored: %s", name, text)
	}
	return text
}

// seed builds a small deterministic store through the CLI.
func (p *pair) seed(t *testing.T) {
	t.Helper()
	p.mustCLI(t, "create", "alpha", "--id", "bt-one", "--priority", "1", "--json")
	p.mustCLI(t, "create", "beta", "--id", "bt-two", "--json")
	p.mustCLI(t, "create", "gamma", "--id", "bt-three", "--json")
	p.mustCLI(t, "dep", "add", "bt-two", "bt-one", "--json")
	p.mustCLI(t, "comment", "bt-one", "hello", "--json")
	p.mustCLI(t, "remember", "sky is blue", "--key", "sky", "--json")
}

func TestReadParity(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	cases := []struct {
		name string
		args []string
		tool string
		in   map[string]any
	}{
		{"show", []string{"show", "bt-one,bt-two", "--json"}, "show", map[string]any{"ids": []string{"bt-one", "bt-two"}}},
		{"list", []string{"list", "--json"}, "list", map[string]any{}},
		{"list-filtered", []string{"list", "--status", "closed", "--limit", "1", "--json"}, "list", map[string]any{"status": []string{"closed"}, "limit": 1}},
		{"ready", []string{"ready", "--json"}, "ready", map[string]any{}},
		{"blocked", []string{"blocked", "--json"}, "blocked", map[string]any{}},
		{"stats", []string{"stats", "--json"}, "stats", map[string]any{}},
		{"search", []string{"search", "one", "--json"}, "search", map[string]any{"query": "one"}},
		{"memories", []string{"memories", "--json"}, "memories", map[string]any{}},
		{"comments", []string{"comments", "bt-one", "--json"}, "comments", map[string]any{"id": "bt-one"}},
		{"dep-list", []string{"dep", "list", "bt-two", "--json"}, "dep", map[string]any{"action": "list", "id": "bt-two"}},
		{"where", []string{"where", "--json"}, "where", map[string]any{}},
	}
	for _, c := range cases {
		want := p.mustCLI(t, c.args...)
		got := p.mustCall(t, c.tool, c.in)
		if got != want {
			t.Fatalf("%s parity:\n cli=%s\n mcp=%s", c.name, want, got)
		}
	}
	// doctor: the envelope matches even when the CLI exits 1 (unhealthy);
	// the MCP isError flag mirrors that exit code.
	want, code := p.cli(t, "doctor", "--json")
	got, isErr := p.call(t, "doctor", map[string]any{})
	if got != want || isErr != (code == 1) {
		t.Fatalf("doctor parity: code=%d isErr=%v\n cli=%s\n mcp=%s", code, isErr, want, got)
	}
}

func TestCloseReopenParity(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	// close renders the show presenter over the post-state: the CLI's show
	// of the same ids must be byte-identical to the MCP close envelope.
	got := p.mustCall(t, "close", map[string]any{"ids": []string{"bt-three"}, "reason": "done"})
	if want := p.mustCLI(t, "show", "bt-three", "--json"); got != want {
		t.Fatalf("close parity:\n show=%s\n close=%s", want, got)
	}
	got = p.mustCall(t, "reopen", map[string]any{"ids": []string{"bt-three"}})
	if want := p.mustCLI(t, "show", "bt-three", "--json"); got != want {
		t.Fatalf("reopen parity:\n show=%s\n reopen=%s", want, got)
	}
	// Multi-id close, comma-split like CLI operands.
	got = p.mustCall(t, "close", map[string]any{"ids": []string{"bt-one,bt-two"}})
	if want := p.mustCLI(t, "show", "bt-one,bt-two", "--json"); got != want {
		t.Fatalf("multi close parity:\n show=%s\n close=%s", want, got)
	}
}

func TestDepActionParity(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	// bt-two already depends on bt-one: both surfaces report unchanged.
	want := p.mustCLI(t, "dep", "add", "bt-two", "bt-one", "--json")
	if got := p.mustCall(t, "dep", map[string]any{"action": "add", "id": "bt-two", "depends_on_id": "bt-one"}); got != want {
		t.Fatalf("dep unchanged parity:\n cli=%s\n mcp=%s", want, got)
	}
	// A fresh add reports added; replaying it on the CLI yields the same
	// unchanged envelope the MCP repeat produces (no timestamps in it).
	added := p.mustCall(t, "dep", map[string]any{"action": "add", "id": "bt-three", "depends_on_id": "bt-one"})
	if !strings.Contains(added, `"action":"added"`) {
		t.Fatalf("first add = %s, want added", added)
	}
	want = p.mustCLI(t, "dep", "add", "bt-three", "bt-one", "--json")
	got := p.mustCall(t, "dep", map[string]any{"action": "add", "id": "bt-three", "depends_on_id": "bt-one"})
	if got != want || !strings.Contains(got, `"action":"unchanged"`) {
		t.Fatalf("dep replay parity:\n cli=%s\n mcp=%s", want, got)
	}
	// remove: MCP removes, both surfaces then agree on unchanged.
	removed := p.mustCall(t, "dep", map[string]any{"action": "remove", "id": "bt-three", "depends_on_id": "bt-one"})
	if !strings.Contains(removed, `"action":"removed"`) {
		t.Fatalf("remove = %s, want removed", removed)
	}
	want = p.mustCLI(t, "dep", "remove", "bt-three", "bt-one", "--json")
	if got := p.mustCall(t, "dep", map[string]any{"action": "remove", "id": "bt-three", "depends_on_id": "bt-one"}); got != want {
		t.Fatalf("dep remove replay parity:\n cli=%s\n mcp=%s", want, got)
	}
	// Type normalization rides the same envelope vocabulary: the CLI's
	// first add reports added+related; both surfaces then agree on the
	// unchanged replay.
	added = p.mustCLI(t, "dep", "add", "bt-three", "bt-two", "--type", "relates-to", "--json")
	if !strings.Contains(added, `"action":"added"`) || !strings.Contains(added, `"type":"related"`) {
		t.Fatalf("typed add = %s, want added+related", added)
	}
	want = p.mustCLI(t, "dep", "add", "bt-three", "bt-two", "--type", "relates-to", "--json")
	if got := p.mustCall(t, "dep", map[string]any{"action": "add", "id": "bt-three", "depends_on_id": "bt-two", "type": "relates-to"}); got != want {
		t.Fatalf("dep type parity:\n cli=%s\n mcp=%s", want, got)
	}
}

func TestMemoryParity(t *testing.T) {
	p := newPair(t)
	p.seed(t)
	// recall is timestamp-free: exact parity both found and missing.
	for _, key := range []string{"sky", "absent"} {
		want := p.mustCLI(t, "recall", key, "--json")
		if got := p.mustCall(t, "recall", map[string]any{"key": key}); got != want {
			t.Fatalf("recall %s parity:\n cli=%s\n mcp=%s", key, want, got)
		}
	}
	// remember update is timestamp-free: both surfaces report updated.
	want := p.mustCLI(t, "remember", "sky is grey", "--key", "sky", "--json")
	if got := p.mustCall(t, "remember", map[string]any{"text": "sky is grey", "key": "sky"}); got != want {
		t.Fatalf("remember parity:\n cli=%s\n mcp=%s", want, got)
	}
	// forget: MCP deletes (true), then both surfaces agree on false.
	deleted := p.mustCall(t, "forget", map[string]any{"key": "sky"})
	if !strings.Contains(deleted, `"deleted":true`) {
		t.Fatalf("forget = %s, want deleted:true", deleted)
	}
	want = p.mustCLI(t, "forget", "sky", "--json")
	if got := p.mustCall(t, "forget", map[string]any{"key": "sky"}); got != want {
		t.Fatalf("forget replay parity:\n cli=%s\n mcp=%s", want, got)
	}
}

// The ready cap is ONE shared predicate (bleat.CapReady): with more than
// ReadyDefaultLimit ready issues both surfaces emit the same capped envelope,
// the MCP diagnostics channel carries the CLI's verbatim hint, and limit 0
// lifts the cap on both surfaces with no hint. The hint's FULL total is the
// ListReady-bypass discriminator (bleat-772t): a surface that baked the cap
// into Filter.Limit would truncate inside ListReady and could never report
// the full ready total — so the hint proves the filter was uncapped and
// CapReady did the cut. Numbers derive from bleat.ReadyDefaultLimit so
// raising the policy constant cannot break this test with a stale "want 100".
func TestReadyCapParity(t *testing.T) {
	p := newPair(t)
	total := bleat.ReadyDefaultLimit + 5
	for i := 0; i < total; i++ {
		p.mustCLI(t, "create", fmt.Sprintf("issue %03d", i), "--id", fmt.Sprintf("bt-r%03d", i), "--json")
	}
	hint := fmt.Sprintf("Showing %d of %d ready issues. Use --limit 0 for all.", bleat.ReadyDefaultLimit, total)
	count := func(t *testing.T, raw string) int {
		t.Helper()
		var rows []json.RawMessage
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatalf("ready envelope not an array: %v\n%s", err, raw)
		}
		return len(rows)
	}
	want := p.mustCLI(t, "ready", "--json")
	if n := count(t, want); n != bleat.ReadyDefaultLimit {
		t.Fatalf("cli default ready rows=%d, want %d", n, bleat.ReadyDefaultLimit)
	}
	if !strings.Contains(p.errb.String(), hint) {
		t.Fatalf("cli hint = %q, want %q", p.errb.String(), hint)
	}
	got := p.mustCall(t, "ready", map[string]any{})
	if got != want {
		t.Fatalf("ready cap parity differs (cli %d bytes, mcp %d bytes)", len(want), len(got))
	}
	if !strings.Contains(p.diag.String(), hint) {
		t.Fatalf("diag hint = %q, want the CLI's verbatim wording", p.diag.String())
	}
	p.diag.Reset()
	want = p.mustCLI(t, "ready", "--limit", "0", "--json")
	if n := count(t, want); n != total {
		t.Fatalf("cli --limit 0 rows=%d, want %d", n, total)
	}
	if strings.Contains(p.errb.String(), "Showing") {
		t.Fatalf("cli --limit 0 emitted a cap hint: %q", p.errb.String())
	}
	got = p.mustCall(t, "ready", map[string]any{"limit": 0})
	if got != want {
		t.Fatalf("ready limit-0 parity differs (cli %d bytes, mcp %d bytes)", len(want), len(got))
	}
	if p.diag.Len() != 0 {
		t.Fatalf("no hint expected at limit 0, got %q", p.diag.String())
	}
}
