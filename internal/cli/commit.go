package cli

import "github.com/goatherdai/bleat"

// commitWrite commits the issue files after a successful CLI mutation. The CLI
// composes verbs over internal/store directly, so it must call this just like
// the facade does. File-only stores (outside a git repo) are a no-op.
func (e *Env) commitWrite(message string) int {
	if err := bleat.Commit(e.Store.Dir, message); err != nil {
		return e.fail(err)
	}
	return 0
}
