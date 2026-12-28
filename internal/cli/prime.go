package cli

import (
	"fmt"
	"strings"

	"github.com/goatherdai/bleat"
	"github.com/goatherdai/bleat/internal/store"
)

// cmdPrime implements B6: a git-native workflow block. bd's prime talks about
// Dolt and sync; bleat must not — files under .issues/ are the truth and git
// push is the sync.
func (e *Env) cmdPrime() int {
	ix, ok := e.index()
	if !ok {
		return 1
	}
	mems, err := e.Store.ListMemories()
	if err != nil {
		return e.fail(err)
	}
	cfg, err := e.Store.Config()
	if err != nil {
		return e.fail(err)
	}
	mode, _ := bleat.DetectMode(e.Store.Dir)
	e.printf("%s", primeText(cfg.Prefix, len(ix.Issues), mems, mode))
	return 0
}

// primeText builds the workflow context block (2-4KB). In nested mode the
// close protocol names the two independent publishes (bleat sync --push for
// issues, git push for code).
func primeText(prefix string, issueCount int, mems []*store.Memory, mode bleat.StoreMode) string {
	nested := mode == bleat.ModeNested
	var b strings.Builder
	b.WriteString("[bleat prime] If your host truncates this output, re-run `bleat prime` to read it in full.\n\n")
	b.WriteString("# Bleat Workflow Context\n\n")
	b.WriteString("You are working in a repository tracked by bleat, a git-native issue tracker\n")
	fmt.Fprintf(&b, "(database: .issues/, prefix: %s, %d issue(s)", prefix, issueCount)
	if nested {
		b.WriteString(", mode: nested — .issues/ is its own git repository")
	}
	b.WriteString("). Files under .issues/ are the\n")
	b.WriteString("source of truth; every derived value (blocked, ready, counts) is computed on\nread. One JSON file per issue, so merges stay small and diffs stay readable.\n\n")

	fmt.Fprintf(&b, "## Persistent Memories (%d)\n\n", len(mems))
	if len(mems) == 0 {
		b.WriteString("None stored yet. Store one with `bleat remember \"<text>\"` — it is keyed by a\nslug of the text, or pass `--key=<key>` to choose the key.\n")
	}
	for _, m := range mems {
		fmt.Fprintf(&b, "- **%s**: %s\n", m.Key, singleLine(m.Value))
	}
	b.WriteString("\nMemory commands: `bleat remember <text> [--key=<k>]` stores, `bleat memories [keyword]`\n")
	b.WriteString("lists, `bleat recall <key>` reads one, `bleat forget <key>` deletes it. Memories\n")
	b.WriteString("live in .issues/memories/ and are gitignored by default; config track_memories opts\n")
	b.WriteString("them into git, but you must also delete the `memories/` line from\n")
	b.WriteString(".issues/.gitignore — the setting alone does not un-ignore them.\n\n")

	b.WriteString("## Session Close Protocol\n\n")
	b.WriteString("1. Close completed issues: `bleat close <id> --reason \"<what landed>\"`.\n")
	b.WriteString("2. Run the quality gates (build, vet, tests) before claiming work is done.\n")
	if nested {
		b.WriteString("3. Publish the issues repo: `bleat sync --push`. Publish the code: `git push`.\n")
		b.WriteString("   The two are INDEPENDENT — each needs its own explicit authority.\n")
		b.WriteString("4. Report a handoff: what changed, what was validated, what remains.\n")
	} else if mode == bleat.ModeLegacy {
		b.WriteString("3. THIS STORE IS LEGACY (the code repo still tracks .issues/) — the mode is\n")
		b.WriteString("   REMOVED. Issue writes no longer commit and sync is refused: migrate to\n")
		b.WriteString("   the nested issues repo (docs/ISSUES-REPO.md, Migration) first.\n")
		b.WriteString("4. Report a handoff: what changed, what was validated, what remains.\n")
	} else {
		b.WriteString("3. `git status` — review what changed and commit in logical chunks.\n")
		b.WriteString("4. Report a handoff: what changed, what was validated, what remains. `git push`\n")
		b.WriteString("   IS the sync step; do not push without explicit authority.\n")
	}
	b.WriteString("\n")

	b.WriteString("## Core Rules\n\n")
	b.WriteString("- `.issues/<id>.json` files are truth; nothing else is authoritative.\n")
	b.WriteString("- Derived state (blocked, ready, counts) is computed at read time, never stored.\n")
	b.WriteString("- One file per issue; a dependency edge is stored once, on the dependent issue.\n")
	b.WriteString("- Claim before work: `bleat update <id> --claim` (sets assignee, in_progress).\n")
	b.WriteString("- Run `bleat doctor` when the store looks wrong; it validates every file.\n")
	if nested {
		b.WriteString("- Nested mode: issue writes commit inside .issues/ (the issues repo); the\n")
		b.WriteString("  code repo's git status stays clean. Sync it with `bleat sync`.\n")
	}
	b.WriteString("\n")

	b.WriteString("## Commands\n\n")
	b.WriteString("  bleat ready                      open, unblocked issues\n")
	b.WriteString("  bleat list --status=<s> --label=<l>   query issues\n")
	b.WriteString("  bleat search <query>             title/id substring (closed included)\n")
	b.WriteString("  bleat show <id>                  one issue with edges and comments\n")
	b.WriteString("  bleat create --title=<t>         new issue\n")
	b.WriteString("  bleat update <id> --claim        claim an issue\n")
	b.WriteString("  bleat close <id> --reason=<r>    close an issue\n")
	b.WriteString("  bleat dep add <id> <other>       dependency edge\n")
	b.WriteString("  bleat comment <id> <text>        append prose\n")
	b.WriteString("  bleat stats                      summary counts\n")
	b.WriteString("  bleat doctor                     integrity checks\n")
	if nested {
		b.WriteString("  bleat sync --push|--pull         publish/update the issues repo\n")
	}
	b.WriteString("  bleat github push [--dry-run]    mirror issues to GitHub (push is one-way)\n")
	return b.String()
}

// singleLine folds a multi-line memory value onto one line for the block.
func singleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}
