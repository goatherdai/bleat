package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"

	bleatmcp "github.com/goatherdai/bleat/internal/mcp"
)

// cmdMCP runs the native MCP server over stdio. Stdout is the protocol
// channel: nothing else may print to it in this mode (the SDK owns it);
// diagnostics go to stderr. The server discovers the store per tool call,
// so it starts fine without one — tools report the not-initialized error
// until `bleat init` has run. The effective version is passed IN: the MCP
// layer must not import cli (cycle), and cli owns ldflags/build-info
// version resolution.
func (e *Env) cmdMCP(f *flags) int {
	// mcp takes no flags beyond the global --actor (already consumed by
	// Run); anything else is a usage error, like every other verb.
	for k := range f.set {
		if k != "actor" {
			return e.usagef("mcp takes no flags")
		}
	}
	for k := range f.bools {
		if k != "actor" {
			return e.usagef("mcp takes no flags")
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	srv := bleatmcp.NewServer(effectiveVersion(), bleatmcp.Options{
		Cwd: e.Cwd, Actor: e.Actor,
		Stdin: e.Stdin, Stdout: e.Stdout, Stderr: e.Stderr,
	})
	err := srv.Run(ctx)
	// A clean shutdown is exit 0: ctx cancel (signal) or the client closing
	// stdin (the SDK surfaces EOF, possibly wrapped as "server is closing").
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		return e.fail(err)
	}
	return 0
}
