// Package mcp implements bleat's native MCP server: the `bleat mcp`
// subcommand serves the tracker over stdio using the official Go SDK
// (github.com/modelcontextprotocol/go-sdk, pinned v1.3.0 — see docs/MCP.md
// for the pin rationale). It is the ONLY bleat package that imports the SDK.
//
// The layering rule: handlers consume ONLY the public facade
// (github.com/goatherdai/bleat), never internal/store, and never internal/cli
// (that would be an import cycle — cli wires this package, and passes the
// effective version IN). Every tool returns the SAME deterministic envelope
// JSON the CLI prints, via the facade's forwarded renderers, so the pinned
// contract in docs/API.md cannot drift between surfaces.
//
// All tool calls are serialized with one mutex: the store is a file-per-issue
// database with read-modify-write operations, and concurrent calls must not
// interleave. The store is discovered per call (BLEAT_DIR honored), so the
// server starts fine without a store and tools report the not-initialized
// error until one exists.
package mcp

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/goatherdai/bleat"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Options carries the process environment the server runs against. Stdin,
// Stdout and Stderr default to the real process streams when nil; the CLI
// threads cli.Env's streams in so the mcp verb can be driven over pipes in
// tests. Stderr is the DIAGNOSTICS channel (e.g. the ready truncation hint) —
// never the protocol channel.
type Options struct {
	Cwd    string
	Actor  string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Server is the bleat MCP server: an SDK server plus the serialized
// store-access policy shared by every tool handler.
type Server struct {
	mu    sync.Mutex
	cwd   string
	actor string
	in    io.Reader
	out   io.Writer
	diag  io.Writer
	sdk   *sdk.Server
}

// NewServer builds the server and registers every tool. version is passed in
// by the caller (the CLI owns effectiveVersion); opts carries the discovery
// root, the default actor and the process streams, mirroring cli.Env.
func NewServer(version string, opts Options) *Server {
	s := &Server{cwd: opts.Cwd, actor: opts.Actor, in: opts.Stdin, out: opts.Stdout, diag: opts.Stderr}
	s.sdk = sdk.NewServer(&sdk.Implementation{Name: "bleat", Version: version}, nil)
	registerIssueTools(s)
	registerDepTools(s)
	registerMiscTools(s)
	return s
}

// Run serves MCP over the configured streams (default os.Stdin/os.Stdout)
// until the client disconnects or ctx is cancelled. Stdout is the protocol
// channel: nothing else may print to it while Run is active. IOTransport
// over the Env streams keeps live behavior identical to StdioTransport
// while letting tests drive the verb over a closed pipe.
func (s *Server) Run(ctx context.Context) error {
	in := s.in
	if in == nil {
		in = os.Stdin
	}
	out := s.out
	if out == nil {
		out = os.Stdout
	}
	rc, ok := in.(io.ReadCloser)
	if !ok {
		rc = io.NopCloser(in)
	}
	err := s.sdk.Run(ctx, &sdk.IOTransport{Reader: rc, Writer: nopWriteCloser{out}})
	if classifyShutdown(err) {
		return nil
	}
	return err
}

// classifyShutdown reports whether err is a clean client disconnect (stdin
// EOF or cancellation) rather than a server failure.
//
// WHY the string check exists: at the pinned SDK v1.3.0, Server.Run returns
// the raw session error, and on the read-side-EOF path with buffered-but-
// unprocessed requests internal/jsonrpc2's shuttingDown wraps its INTERNAL
// ErrServerClosing (*WireError, code -32004, unimportable) as
// fmt.Errorf("%w: %v", ErrServerClosing, s.readErr) — the EOF detail is
// flattened with %v, so errors.Is(err, io.EOF) is FALSE, and no exported
// sentinel covers the server Run path (mcp.ErrConnectionClosed is only
// wrapped on the client call path). The "server is closing" substring is
// that WireError's fixed message text. The SDK pin (docs/MCP.md) plus
// TestRunDataThenEOFCleanShutdown / cli's TestMCPDataThenEOFExitZero are
// the drift guard: an SDK bump that changes this seam fails those tests.
func classifyShutdown(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, io.EOF) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, sdk.ErrConnectionClosed) || // future-proof: exported sentinel
		strings.Contains(err.Error(), "server is closing")
}

// nopWriteCloser adapts the Env's io.Writer to the transport's WriteCloser.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// Connect attaches the server to an arbitrary transport. Production uses
// Run's stream transport; tests use the SDK's in-memory transport pair.
func (s *Server) Connect(ctx context.Context, t sdk.Transport) (*sdk.ServerSession, error) {
	return s.sdk.Connect(ctx, t, nil)
}

// withStore serializes one store-scoped operation and discovers the store
// for it. A missing store maps to the CLI's not-initialized contract
// (message + init hint) as a tool error, never a crash.
func (s *Server) withStore(fn func(*bleat.Store) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := bleat.Discover(s.cwd)
	if err != nil {
		if errors.Is(err, bleat.ErrNotInitialized) {
			return errors.New(bleat.ErrNotInitialized.Error() + "; " + bleat.NotInitializedHint)
		}
		return err
	}
	return fn(st)
}

// call is the envelope convenience over withStore: the handler renders the
// deterministic CLI envelope string for the discovered store.
func (s *Server) call(h func(*bleat.Store) (string, error)) (string, error) {
	var out string
	err := s.withStore(func(st *bleat.Store) error {
		var err error
		out, err = h(st)
		return err
	})
	return out, err
}

// diagWriter is the diagnostics channel (default os.Stderr).
func (s *Server) diagWriter() io.Writer {
	if s.diag == nil {
		return os.Stderr
	}
	return s.diag
}

// actorOr resolves a tool's optional actor override against the server
// default, mirroring the CLI's --actor handling (non-empty wins, untrimmed).
func (s *Server) actorOr(a string) string {
	if a != "" {
		return a
	}
	return s.actor
}

// add registers one envelope-returning tool. The handler's string result is
// the exact CLI envelope; an error becomes an MCP tool error (isError with
// the message as text), which the SDK packs without killing the session.
// Input structs are deliberately all-optional at the schema level: policy
// validation lives in the handlers/facade so a bad call yields the
// CLI-adapted message (docs/MCP.md, Errors) as a tool error.
//
// EXCEPTION PATTERN (isError WITH an envelope): a tool whose failure must
// still carry its full envelope — doctor, where unhealthy mirrors the CLI's
// exit 1 — cannot use add: returning an error would replace the envelope
// with the error text. Hand-roll sdk.AddTool over withStore instead (see
// doctor in registerMiscTools): build textResult(envelope), set res.IsError,
// and return it with a NIL error so the SDK passes the result through
// untouched.
func add[In any](s *Server, name, desc string, h func(*bleat.Store, In) (string, error)) {
	sdk.AddTool(s.sdk, &sdk.Tool{Name: name, Description: desc},
		func(_ context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
			out, err := s.call(func(st *bleat.Store) (string, error) { return h(st, in) })
			if err != nil {
				return nil, nil, err
			}
			return textResult(out), nil, nil
		})
}

// textResult wraps an envelope as the tool result's single text content.
func textResult(envelope string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: envelope}}}
}

// operandIDs splits id inputs on commas into a flat list, mirroring the
// CLI's operand handling.
func operandIDs(raw []string) []string {
	var out []string
	for _, r := range raw {
		for _, id := range strings.Split(r, ",") {
			id = strings.TrimSpace(id)
			if id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}
