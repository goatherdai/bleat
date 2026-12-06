package cli

import (
	"fmt"

	"github.com/goatherdai/billy/internal/store"
)

// printf writes to the command's stdout.
func (e *Env) printf(format string, a ...any) { fmt.Fprintf(e.Stdout, format, a...) }

// printIssueLine is the human-readable one-line issue form.
func printIssueLine(e *Env, i *store.Issue) {
	e.printf("%s  %s  [%s] P%d %s\n", i.ID, i.Title, i.Status, i.Priority, i.IssueType)
}
