package cli

import (
	"fmt"
	"sort"
	"strings"
)

// helpEntry is one discoverable help topic. flags lists canonical flag names
// accepted by the verb (NOT the global flags, which are appended by the
// renderer); subcommands lists child topics for compound verbs.
type helpEntry struct {
	synopsis    string
	summary     string
	flags       []string
	subcommands []string
}

// globalHelpFlags appear on every verb.
var globalHelpFlags = []string{"json", "actor", "help", "version"}

// helpEntries is the per-verb help registry. Every verb in commands and every
// compound subcommand has an entry; help_test.go pins the registry against
// commands and knownFlags so neither can drift.
var helpEntries = map[string]helpEntry{
	"init": {
		synopsis: "init [prefix] [--prefix=<p>] [--dir=<path>] [--remote=<url>] [--track-memories]",
		summary:  "Create .issues/ (plain store, or nested issues repo with --remote / an existing pointer).",
		flags:    []string{"prefix", "dir", "remote", "track-memories"},
	},
	"where": {
		synopsis: "where",
		summary:  "Report the resolved store path, prefix, issue count and mode (nested|legacy|file-only).",
	},
	"create": {
		synopsis: "create <title> [-d <text>] [--design <text>] [--acceptance <text>] [flags]",
		summary:  "Create a new issue (status open, priority 2, type task by default).",
		flags:    []string{"title", "description", "design", "acceptance", "priority", "type", "labels", "assignee", "owner", "id", "deps", "external-ref", "estimate"},
	},
	"show": {
		synopsis: "show <id>...",
		summary:  "Read one or more issues (comma-separated or repeated ids), including comments.",
	},
	"list": {
		synopsis: "list [filters]",
		summary:  "List non-closed issues by default (--status to include others); no default cap.",
		flags:    []string{"status", "priority", "type", "assignee", "no-assignee", "unassigned", "labels", "label-any", "title", "parent", "sort", "limit", "summary"},
	},
	"ready": {
		synopsis: "ready [filters]",
		summary:  "List open, unblocked issues; default limit 100 (--limit 0 for all).",
		flags:    []string{"status", "priority", "type", "assignee", "no-assignee", "unassigned", "labels", "label-any", "title", "parent", "sort", "limit", "summary"},
	},
	"blocked": {
		synopsis: "blocked",
		summary:  "List open issues with open blocking dependencies.",
		flags:    []string{"summary"},
	},
	"update": {
		synopsis: "update <id> [--claim | --status <s> | --priority <0-4> | ...]",
		summary:  "Modify an issue; --claim is one atomic assignee + in_progress + started_at write.",
		flags:    []string{"claim", "status", "priority", "title", "description", "design", "acceptance", "notes", "assignee", "external-ref"},
	},
	"close": {
		synopsis: "close <id>... [--reason <text>]",
		summary:  "Close one or more issues.",
		flags:    []string{"reason"},
	},
	"reopen": {
		synopsis: "reopen <id>...",
		summary:  "Reopen one or more closed issues.",
	},
	"dep": {
		synopsis: "dep add|remove|list <id> [<other-id>] [--type <type>]",
		summary:  "Manage dependency edges; edge types: blocks, related, parent, discovered-from, duplicates.",
		subcommands: []string{
			"dep add", "dep remove", "dep list",
		},
	},
	"dep add": {
		synopsis: "dep add <id> <depends-on-id> [--type <type>]",
		summary:  "Add an edge from <id> to <depends-on-id> (default type blocks).",
		flags:    []string{"type"},
	},
	"dep remove": {
		synopsis: "dep remove <id> <depends-on-id> [--type <type>]",
		summary:  "Remove edges to <depends-on-id>; without --type, removes edges of any type.",
		flags:    []string{"type"},
	},
	"dep list": {
		synopsis: "dep list <id>",
		summary:  "List every edge touching <id>, in both directions.",
	},
	"comment": {
		synopsis: "comment <id> <text>",
		summary:  "Append a comment to an issue.",
	},
	"comments": {
		synopsis: "comments <id>",
		summary:  "Read the comments on an issue.",
	},
	"note": {
		synopsis: "note <id> <text>",
		summary:  "Append a note line to an issue.",
	},
	"stats": {
		synopsis: "stats",
		summary:  "Print issue counts by state.",
	},
	"import": {
		synopsis: "import <file.jsonl> [--file <path>] [--dry-run]",
		summary:  "Import bleat or bd JSONL issues (one-time migration bridge).",
		flags:    []string{"file", "dry-run"},
	},
	"export": {
		synopsis: "export [file] [--output <path>]",
		summary:  "Export issues as JSONL to a path, --output, or stdout.",
		flags:    []string{"output"},
	},
	"search": {
		synopsis: "search <query> [--status --label --limit]",
		summary:  "Case-insensitive title/id substring search across all statuses; default limit 50.",
		flags:    []string{"status", "labels", "sort", "limit", "summary"},
	},
	"remember": {
		synopsis: "remember <text> [--key <key>]",
		summary:  "Store a memory (key derived from text unless --key).",
		flags:    []string{"key"},
	},
	"recall": {
		synopsis: "recall <key>",
		summary:  "Read a memory; a missing key exits 0.",
	},
	"memories": {
		synopsis: "memories [keyword]",
		summary:  "List memories, optionally filtered by keyword.",
	},
	"forget": {
		synopsis: "forget <key>",
		summary:  "Delete a memory; a missing key exits 0.",
	},
	"prime": {
		synopsis: "prime",
		summary:  "Print the git-native workflow block.",
	},
	"doctor": {
		synopsis: "doctor",
		summary:  "Check store integrity, edge vocabulary and nested checkout health (exit 1 on fail).",
	},
	"github": {
		synopsis: "github push|pull [--dry-run] [--repo <owner/name>]",
		summary:  "Mirror issues to GitHub, or reconcile GitHub edits back into bleat.",
		subcommands: []string{
			"github push", "github pull",
		},
	},
	"github push": {
		synopsis: "github push [--dry-run] [--repo <owner/name>]",
		summary:  "One-way mirror of every issue to GitHub.",
		flags:    []string{"dry-run", "repo"},
	},
	"github pull": {
		synopsis: "github pull [--dry-run] [--repo <owner/name>]",
		summary:  "Two-way reconciliation using the additive metadata.sync.base snapshot.",
		flags:    []string{"dry-run", "repo"},
	},
	"sync": {
		synopsis: "sync --push|--pull|--all [--remote <name>] [--dry-run]",
		summary:  "Push or pull the nested issues repo (exactly one direction required).",
		flags:    []string{"push", "pull", "all", "remote", "dry-run"},
	},
	"mcp": {
		synopsis: "mcp",
		summary:  "Serve the MCP protocol over stdio (accepts --actor only).",
	},
	"version": {
		synopsis: "version",
		summary:  "Print the bleat version.",
	},
	"help": {
		synopsis: "help [verb [subcommand]]",
		summary:  "Show global usage, or per-command usage and flags for a topic.",
	},
}

// flagHelp is the ONE line of documentation per canonical flag. aliasFlags
// renders all spellings, including short aliases from canonical.
var flagHelp = map[string]string{
	"json":           "emit the JSON envelope",
	"actor":          "actor name for created_by / claims (default $USER)",
	"help":           "show help for a verb (e.g. bleat help create, bleat create --help)",
	"version":        "print the bleat version",
	"prefix":         "issue id prefix (init)",
	"dir":            "store directory (init only)",
	"remote":         "remote name for sync, or issues-repo URL for init",
	"track-memories": "commit memories instead of gitignoring them (init)",
	"title":          "issue title / list title substring filter",
	"description":    "issue description",
	"design":         "design notes",
	"acceptance":     "acceptance criteria",
	"priority":       "priority 0-4 (default 2)",
	"type":           "issue type (default task), or dep edge type: blocks, related, parent, discovered-from, duplicates",
	"labels":         "comma-separated labels (repeatable)",
	"assignee":       "assignee id",
	"owner":          "owner id",
	"id":             "explicit issue id (create)",
	"deps":           "comma-separated deps: <id>, <type>:<id>, or blocks:<id> (reverse)",
	"external-ref":   "external reference URL",
	"estimate":       "estimated minutes (non-negative integer)",
	"status":         "comma-separated statuses: open, in_progress, closed",
	"label-any":      "comma-separated labels, match ANY",
	"unassigned":     "only issues with no assignee",
	"no-assignee":    "alias for --unassigned",
	"limit":          "max results; 0 = unlimited",
	"sort":           "result sort order",
	"parent":         "filter by parent issue id",
	"notes":          "append a note line (update)",
	"claim":          "atomically assign to actor, set in_progress and started_at",
	"reason":         "close reason",
	"key":            "memory key (remember)",
	"output":         "output file (export)",
	"file":           "input file path (import)",
	"dry-run":        "compute the plan without writing anything",
	"repo":           "GitHub owner/name (github verbs)",
	"push":           "push the issues repo (sync)",
	"pull":           "pull the issues repo (sync)",
	"all":            "pull then push the issues repo (sync)",
	"summary":        "lean JSON envelopes for list-shaped verbs (--json only)",
}

// aliasFlags renders every accepted spelling of flag, in deterministic order.
func aliasFlags(name string) string {
	var shorts, longs []string
	for alias, canon := range canonical {
		if canon != name {
			continue
		}
		if len(alias) == 1 {
			shorts = append(shorts, "-"+alias)
		} else {
			longs = append(longs, "--"+alias)
		}
	}
	sort.Strings(shorts)
	sort.Strings(longs)
	var out []string
	out = append(out, shorts...)
	if valueFlags[name] {
		out = append(out, "--"+name+"=<value>")
	} else {
		out = append(out, "--"+name)
	}
	out = append(out, longs...)
	return strings.Join(out, ", ")
}

// printHelp handles `help [verb [subcommand]]` and `<verb> --help`. Explicit
// help succeeds with exit 0 on stdout; an unknown topic is a usage error (2).
func (e *Env) printHelp(operands []string) int {
	if len(operands) > 0 && (operands[0] == "help" || operands[0] == "-h" || operands[0] == "--help") {
		operands = operands[1:]
	}
	topic := strings.Join(operands, " ")
	if topic == "" {
		e.writeUsage(e.Stdout)
		return 0
	}
	entry, ok := helpEntries[topic]
	if !ok {
		fmt.Fprintf(e.Stderr, "Error: unknown help topic %q\n", topic)
		e.writeUsage(e.Stderr)
		return 2
	}
	fmt.Fprintf(e.Stdout, "Usage: bleat %s\n", entry.synopsis)
	if entry.summary != "" {
		fmt.Fprintf(e.Stdout, "\n%s\n", entry.summary)
	}
	if len(entry.subcommands) > 0 {
		fmt.Fprintln(e.Stdout, "\nSubcommands:")
		for _, sub := range entry.subcommands {
			fmt.Fprintf(e.Stdout, "  %-24s %s\n", sub, helpEntries[sub].summary)
		}
		fmt.Fprintln(e.Stdout, "\nUse 'bleat help <verb> <subcommand>' for its flags.")
	}
	seen := map[string]bool{}
	var flags []string
	for _, name := range append(append([]string{}, entry.flags...), globalHelpFlags...) {
		if !seen[name] {
			seen[name] = true
			flags = append(flags, name)
		}
	}
	sort.Strings(flags)
	fmt.Fprintln(e.Stdout, "\nFlags:")
	spellings := make([]string, len(flags))
	width := 0
	for i, name := range flags {
		spellings[i] = aliasFlags(name)
		if len(spellings[i]) > width {
			width = len(spellings[i])
		}
	}
	for i, name := range flags {
		fmt.Fprintf(e.Stdout, "  %-*s  %s\n", width, spellings[i], flagHelp[name])
	}
	return 0
}
