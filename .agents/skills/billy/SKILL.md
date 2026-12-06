---
name: billy
description: Use for issue tracking in repositories managed by billy (a .issues/ directory exists). Billy is a distinct git-native tracker — NOT beads/bd; the two coexist. Covers ready/claim/close workflow, the JSON contract, and exit codes.
---

# billy — git-native issue tracker

Billy stores issues as git-tracked files (`.issues/<id>.json`), one per issue.
No server, no database. Derived state (blocked/ready/counts) is computed on
read. The full contract is `docs/API.md` in the billy repo.

**Billy is not bd.** Do not run `bd` commands against a billy store or vice
versa. They coexist: beads uses `.beads/`, billy uses `.issues/`. Check which
tracker a repo uses before tracking work (`ls .issues .beads`).

## Quick reference

```bash
billy ready --json          # available work (open, unblocked; default 100, --limit 0 = all)
billy show <id> --json      # full issue incl. comments
billy list --json           # all non-closed (no default cap); --status/--label/--title filters
billy create "Title" -d "description" --json
billy update <id> --claim --json   # atomic claim: assignee + in_progress + started_at
billy close <id> --reason "..." --json
billy comment <id> "text" --json
billy dep add <id> <target> --type blocks --json   # action reports achieved: added|removed|unchanged
billy search "query" --json # title+id substring, all statuses, default 50 silent
billy stats --json
billy doctor --json         # store integrity; exit 1 only on fail
billy prime                 # workflow context block
```

## Workflow

1. `billy ready --json` → pick work.
2. `billy update <id> --claim --json` before starting (one atomic write).
3. Do the work; `billy comment <id> "..."` for a durable trail.
4. `billy close <id> --reason "..."` when done; file new beads/issues for
   follow-ups instead of leaving silent TODOs.

## JSON contract (one schema everywhere)

- Alphabetical keys; RFC3339 UTC with exactly 9 fractional digits; real
  booleans/numbers.
- Derived fields ALWAYS present: `is_blocked`, `blocked_by`,
  `dependency_count`, `dependent_count`, `comment_count`, `revision`.
- `dependencies` = edges `{depends_on_id, type, created_at, created_by}`.
  Only `blocks` edges gate readiness; `parent`/`related`/`discovered-from`/
  `duplicates` do not block.
- View rule: `show` includes `comments`; list-shaped verbs omit the array
  (counts still present).
- Migration-preserved unknown fields live in storage/export only — never in
  CLI envelopes.

## Exit codes

- 0 success · 1 general error · 2 usage/flag error · 3 not initialized
  (`Error: no billy store found` → `billy init --prefix <p>`).
- `--json` affects success output only; errors go to stderr.

## Rules

- Flags: `--flag=value` or `--flag value`; `--` ends flag parsing;
  `--actor=<name>` sets the actor (default $USER); `BILLY_DIR` names the
  store; `--dir` is init-only.
- `--limit`: negative/non-numeric → exit 2; `0` = unlimited.
- Memories (`billy remember/recall/memories/forget`) are gitignored by
  default (`.issues/.gitignore`); `track_memories` config opts in.
- Issues ride git: commit `.issues/` changes with your work; cross-machine
  races resolve via normal git pull/rebase — file-per-issue keeps merges small.
- Migration from beads is ONE-TIME and input-only: `billy import <bd-export.jsonl>`
  (use a full `bd export --all`, never the lossy passive file). See
  `docs/MIGRATION.md`.
