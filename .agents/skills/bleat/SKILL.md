---
name: bleat
description: Use for issue tracking in repositories managed by bleat (a .issues/ directory or a committed .issues.json pointer exists). Bleat is a distinct git-native tracker — NOT beads/bd; the two coexist. Covers ready/claim/close workflow, nested-issues-repo sync, the JSON contract, and exit codes.
---

# bleat — git-native issue tracker

Bleat stores issues as git-tracked files (`.issues/<id>.json`), one per issue.
No server, no database. Derived state (blocked/ready/counts) is computed on
read. The full contract is `docs/API.md` in the bleat repo.

Two layouts: **nested** — `.issues/` is a checkout of its OWN git repository,
named by the committed code-repo pointer `.issues.json` = `{"remote": "<url>"}`;
the issues repo's git dir lives under `~/.bleat/stores/` so it survives hard
cleans — and **file-only** (a plain directory store, no git involvement).
The legacy in-repo layout (`.issues/` tracked by the code repo) is REMOVED:
doctor fails it, sync refuses it — migrate to nested. `bleat where --json`
reports the mode (`nested` | `legacy` | `file-only`).

**Bleat is not bd.** Do not run `bd` commands against a bleat store or vice
versa. They coexist: beads uses `.beads/`, bleat uses `.issues/`. Check which
tracker a repo uses before tracking work (`ls .issues .beads`).

The bleat repo itself dogfoods bleat: its live tracking is in `.issues/`;
its `.beads/` is read-only history (migrated losslessly via `docs/MIGRATION.md`).

## Quick reference

```bash
bleat ready --json          # available work (open, unblocked; default 100, --limit 0 = all)
bleat show <id> --json      # full issue incl. comments (ALWAYS an array, even for one ID)
bleat list --json           # all non-closed (no default cap); --status/--label/--title filters
bleat list --json --summary # lean envelopes (ids, state, labels, timestamps, counts)
bleat help <verb>           # per-verb synopsis + flags (or `<verb> --help`)
bleat create "Title" -d "description" --json
bleat update <id> --claim --json   # atomic claim: assignee + in_progress + started_at
bleat close <id> --reason "..." --json
bleat comment <id> "text" --json
bleat dep add <id> <target> --type blocks --json   # action reports achieved: added|removed|unchanged
bleat search "query" --json # title+id substring, all statuses, default 50 silent
bleat stats --json
bleat doctor --json         # store integrity; exit 1 only on fail
bleat github push --dry-run --repo o/n --json   # preview GitHub mirror (same plan apply runs)
bleat github pull --dry-run --repo o/n --json   # preview GitHub reconciliation (same plan; conflicts abort atomically)
bleat init --remote <url>   # nested mode: write pointer + materialize .issues/
bleat init                  # re-materialize a pointer-only checkout (fresh clone, clean -fdx)
bleat sync --push           # publish the issues repo (nested mode; git push publishes code)
bleat where --json          # store path + mode (nested | legacy | file-only)
bleat prime                 # workflow context block
```

## Workflow

1. `bleat ready --json` → pick work.
2. `bleat update <id> --claim --json` before starting (one atomic write).
3. Do the work; `bleat comment <id> "..."` for a durable trail.
4. `bleat close <id> --reason "..."` when done; file new issues for
   follow-ups instead of leaving silent TODOs.
5. Nested mode: `bleat sync --push` publishes issues; `git push` publishes
   code — independent, each under its own authority. A fresh clone
   bootstraps with `bleat init` (or any `bleat sync`, which also
   materializes).

## JSON contract (one schema everywhere)

- Alphabetical keys; RFC3339 UTC with exactly 9 fractional digits; real
  booleans/numbers.
- Derived fields ALWAYS present: `is_blocked`, `blocked_by`,
  `dependency_count`, `dependent_count`, `comment_count`, `revision`.
- `dependencies` = edges `{depends_on_id, type, created_at, created_by}`.
  Types are CLOSED: `blocks`, `related`, `parent`, `discovered-from`,
  `duplicates` (unknown `--type` is a usage error, exit 2). Only `blocks`
  edges gate readiness; the other four do not block. `dep add/remove` report
  the ACTUAL affected edge type(s), not a defaulted filter.
- View rule: `show` includes `comments`; list-shaped verbs omit the array
  (counts still present). `show` is ALWAYS an array, even for a single ID.
- `--json --summary` on `list`/`ready`/`blocked`/`search` emits lean objects
  (identity, state, labels, timestamps, derived counts) without prose,
  dependencies, comments or `metadata.sync`.
- Migration-preserved unknown fields live in storage/export only — never in
  CLI envelopes.

## Exit codes

- 0 success · 1 general error · 2 usage/flag error · 3 not initialized
  (`Error: no bleat store found` → `bleat init --prefix <p>`).
- `--json` affects success output only; errors go to stderr.

## Rules

- Flags: `--flag=value` or `--flag value`; `--` ends flag parsing;
  `--actor=<name>` sets the actor (default $USER); `BLEAT_DIR` names the
  store; `--dir` is init-only.
- `--limit`: negative/non-numeric → exit 2; `0` = unlimited.
- Memories (`bleat remember/recall/memories/forget`) are gitignored by
  default (`.issues/.gitignore`); `track_memories` config opts in.
- Nested: every mutation already commits INSIDE `.issues/`
  (commit-per-mutation, scoped); the code repo stays clean — publish with
  `bleat sync --push`, never by committing `.issues/` in the code repo.
  Conflicting pulls abort losslessly (resolve deliberately, then retry).
- File-only (no git): plain files; nothing commits and `bleat sync` errors.
- A store the code repo still TRACKS is legacy (removed): `bleat doctor`
  fails it and `sync` refuses — follow docs/ISSUES-REPO.md, Migration.
- Migration from beads is ONE-TIME and input-only: `bleat import <bd-export.jsonl>`
  (use a full `bd export --all`, never the lossy passive file). See
  `docs/MIGRATION.md`.
