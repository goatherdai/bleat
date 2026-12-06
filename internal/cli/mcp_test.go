package cli_test

// Contract for the mcp verb: registered, documented in usage, and strict
// about flags. The server itself is exercised over the in-memory transport
// in internal/mcp's tests; here we pin only the CLI-side contract so no
// test ever blocks on a live stdio session.

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goatherdai/bleat"
)

func TestMCPVerbContract(t *testing.T) {
	h := newHarness(t)
	// Usage documents the verb.
	if code := h.run(); code != 2 || !strings.Contains(h.err.String(), "mcp") {
		t.Fatalf("usage: exit %d, stderr=%s", code, h.err.String())
	}
	// The verb exists: a rejected flag reports "mcp takes no flags", not
	// "unknown command" (which is what an unregistered verb would get).
	for _, args := range [][]string{
		{"mcp", "--json"},
		{"mcp", "--limit", "5"},
	} {
		if code := h.run(args...); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
		if !strings.Contains(h.err.String(), "mcp takes no flags") {
			t.Fatalf("%v: stderr=%s, want the no-flags rejection", args, h.err.String())
		}
	}
	// Unknown flags are rejected by the global allowlist, like every verb.
	if code := h.run("mcp", "--bogus"); code != 2 || !strings.Contains(h.err.String(), "unknown flag --bogus") {
		t.Fatalf("mcp --bogus: exit %d, stderr=%s", code, h.err.String())
	}
	// --actor is the ONE flag mcp accepts — end-to-end acceptance over a
	// closed stdin (a regression rejecting --actor fails here).
	h.env.Stdin = strings.NewReader("")
	if code := h.run("mcp", "--actor", "alice"); code != 0 {
		t.Fatalf("mcp --actor alice: exit %d, want 0 (stderr=%s)", code, h.err.String())
	}
}

// The init hint has ONE home (bleat.NotInitializedHint): the CLI's Hint:
// line must render the shared facade text, drift-pinned here (the MCP side
// is pinned in internal/mcp's TestNotInitializedToolError).
func TestNotInitializedHintSingleHome(t *testing.T) {
	t.Setenv("BLEAT_DIR", filepath.Join(t.TempDir(), "absent", ".issues"))
	h := newHarness(t)
	if code := h.run("list"); code != 3 {
		t.Fatalf("list without store: exit %d, want 3 (stderr=%s)", code, h.err.String())
	}
	if !strings.Contains(h.err.String(), "Hint: "+bleat.NotInitializedHint) {
		t.Fatalf("stderr = %q, want the shared facade hint", h.err.String())
	}
}

// The mcp verb serves over Env.Stdin via the SDK's IOTransport: a closed
// stdin (immediate EOF) is a CLEAN shutdown, exit 0 — pinning the
// io.EOF/context.Canceled mapping in cmdMCP.
func TestMCPStdinEOFExitZero(t *testing.T) {
	h := newHarness(t)
	h.env.Stdin = strings.NewReader("") // immediate EOF, like a closed stdin
	if code := h.run("mcp"); code != 0 {
		t.Fatalf("mcp on closed stdin: exit %d, want 0 (stderr=%s)", code, h.err.String())
	}
	// A pipe closed before any request is the same contract.
	pr, pw := io.Pipe()
	pw.Close()
	h.env.Stdin = pr
	if code := h.run("mcp"); code != 0 {
		t.Fatalf("mcp on closed pipe: exit %d, want 0 (stderr=%s)", code, h.err.String())
	}
}

// The LIVE data-then-EOF shape (`printf '<initialize>\n<tools/list>\n' |
// bleat mcp`): buffered requests followed by an immediate stdin close.
// On this seam the SDK (pinned v1.3.0) flattens the read-side EOF behind
// an INTERNAL "server is closing" WireError via %w: %v, so
// errors.Is(err, io.EOF) is FALSE — unlike the empty-reader/closed-pipe
// cases above, which surface a bare io.EOF. Pre-fix this exits 1 with
// "Error: server is closing: EOF"; Server.Run must normalize it to a
// clean shutdown (exit 0). This test is the drift guard for the string
// classification in internal/mcp's classifyShutdown.
func TestMCPDataThenEOFExitZero(t *testing.T) {
	h := newHarness(t)
	lines := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"probe","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	h.env.Stdin = io.NopCloser(strings.NewReader(lines)) // data, then immediate EOF
	if code := h.run("mcp"); code != 0 {
		t.Fatalf("mcp on data-then-EOF stdin: exit %d, want 0 (stderr=%s)", code, h.err.String())
	}
}
