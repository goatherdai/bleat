# bleat API v1 (bleat 0.1.0)

Bleat is a distinct product. This is its OWN contract — it does not imitate
bd, and no bd envelope quirks survive here. Command names that coincide with
bd's (create, show, list, close, ...) are generic tracker vocabulary, not
compatibility. Interoperability and integration with beads are explicitly
NON-GOALS. The bd JSONL format appears ONLY as one-time migration input
(`bleat import`), never as an output shape or an ongoing interchange format.

## Principles

1. ONE issue schema, emitted identically by every verb that returns issues.
2. Deterministic JSON: CLI envelopes use alphabetical key order; stored
   files use a fixed field order (id first) for readable diffs. No HTML
   escaping, trailing newline. Same data → identical bytes.
3. One timestamp format everywhere: RFC3339 UTC with exactly 9 fractional
   digits (`2006-01-02T15:04:05.000000000Z`).
4. Real types: booleans are booleans, numbers are numbers. No string-"true".
5. Derived fields are ALWAYS present on issue objects (they are computed
   facts, not optional decoration): `is_blocked`, `blocked_by`,
   `dependency_count`, `dependent_count`, `comment_count`, `revision`.
6. Errors go to stderr as `Error: <message>`; exit codes: 0 success,
   1 general error, 2 usage/flag error, 3 not initialized (`bleat mcp`
   excepted — see below). `--json` affects
   success output only.

## Issue object

Stored fields (omitted when empty): `id`, `title`, `description`, `design`,
`acceptance_criteria`, `notes`, `status` (open|in_progress|closed),
`priority` (0–4, default 2), `issue_type` (default task), `assignee`, `owner`,
`labels` ([]), `created_at`, `created_by`, `updated_at`, `started_at`,
`closed_at`, `close_reason`, `external_ref`, `estimated_minutes`,
`dependencies` ([]), `comments` ([]), `metadata` (object). Migration-preserved
unknown fields are stored and re-exported by `export` ONLY — they are NEVER
emitted in CLI envelopes (the API surface is the known schema plus derived
fields, nothing else).

Always-present derived fields: `is_blocked` (bool), `blocked_by` ([ids]),
`dependency_count`, `dependent_count`, `comment_count` (ints), `revision`
(string: signed FNV-64 of the stored file bytes — a content digest for CAS).

Sync status is NOT per-issue envelope data: one store, one source of truth
(docs/ISSUES-REPO.md D6). `bleat sync --dry-run` is the sync-status surface.

`dependencies` has ONE representation everywhere: the stored edge
`{depends_on_id, type, created_at, created_by}`. Types are a CLOSED vocabulary:
blocks, parent, related, discovered-from, duplicates (input normalization:
relates-to→related, parent-child→parent, blocked-by/depends-on→blocks). User
input with any other type is rejected (exit 2 on the CLI, tool error on MCP);
`doctor` warns on unknown edge types already in a store. Only `blocks` edges
gate readiness. No nested/enriched dep objects, no raw-vs-enriched split.

View rule (the ONLY permitted omission): list-shaped verbs (`list`, `ready`,
`blocked`, `search`) omit the `comments` array (counts still present); `show`
and the object verbs (`create`, `update`, `note`, `close`, `reopen`) include
it. `show` ALWAYS returns an array of issue objects, even for a single ID (as
do `close`/`reopen`); object verbs return one object. Documented here, pinned
by tests.

`--summary` (with `--json`, list-shaped verbs only) emits lean summary objects
instead of the full issue object: `id`, `title`, `status`, `priority`,
`issue_type`, `assignee`, `labels`, `created_at`, `updated_at`, `is_blocked`,
`dependency_count`, `dependent_count`, `comment_count` (alphabetical; empty
optional fields omitted). It drops prose, dependencies, comments, metadata and
revision to keep agent search/list results small.

## Verbs and output shapes

Global flags: `--json`, `--actor=<name>` (default $USER), `--dir=<path>`
(init ONLY — rejected elsewhere, exit 2), `BLEAT_DIR` env (names the .issues
dir). Standard `--flag=value` and `--flag value` forms; `--` ends flag parsing.
`help <verb> [<subcommand>]` and `<verb> --help` print that verb's synopsis and
accepted flags (including aliases) on stdout, exit 0; an unknown help topic is
exit 2. Global `bleat help` / `bleat --help` print the verb summary.
`--limit` everywhere: non-numeric or negative → exit 2; `0` = unlimited;
defaults: ready 100 (stderr hint when truncated), search 50 (silent), list
none. NO bd no-op globals.

| verb | success output (--json) |
|---|---|
| `init --prefix <p> [--track-memories] [--remote <url>]` | `{"path","prefix","track_memories"}`. `--remote` switches to the nested issues repo ([ISSUES-REPO.md](ISSUES-REPO.md)): writes the committed pointer `.issues.json` at the code-repo root, gitignores `.issues/`, materializes `.issues/` as a clone of the issues repo with its git dir at `~/.bleat/stores/<hash>/git`, and commits pointer + ignore line in the code repo. An unreachable (network) remote falls back to a local `git init` + `origin` — the first `sync --push` publishes; any other clone failure exits 1. With a pointer already committed, plain `init` (re)materializes the checkout — the recovery path after `git clean -fdx`. An existing non-empty `.issues/` is refused (that conversion is the N3 migration). Without `--remote` and without a pointer: a plain store at `.issues/` — file-only; inside a git repo it stays UNTRACKED (issue writes do not commit — use `--remote` for the git-native layout; init prints the tip). |
| `create <title> [-d --description --design --acceptance -p -t -l --labels --assignee --id --deps --external-ref --estimate]` | issue object |
| `show <id>...` | array of issue objects (with comments) |
| `list [--status --priority --type --assignee --label --label-any --title --unassigned --no-assignee --limit --sort --parent] [--summary]` | array (no default limit); `--summary` emits lean objects |
| `ready [same filters]` | array; open only, no open blocks; default limit 100, stderr hint when truncated; `--summary` emits lean objects |
| `blocked [--summary]` | array; open issues with open blockers; `--summary` emits lean objects |
| `update <id> [--status --priority --assignee --title --description --design --acceptance --notes(append) --external-ref]` | issue object; present-empty clears; status must be open\|in_progress\|closed and priority 0–4 (invalid → exit 2; same validation on create) |
| `update <id> --claim` | issue object; ONE atomic write (assignee+status+started_at); refuses closed; NO lease/heartbeat fields |
| `close <id>... [--reason]` | array of issue objects |
| `reopen <id>... [--reason]` | array of issue objects |
| `dep add <id> <target> [--type]` / `dep remove <id> <target> [--type]` | `{"issue_id","depends_on_id","type","action"}` (plus `types` when >1 edge type was removed) — `--type` is validated against the closed vocabulary (unknown → exit 2). Action reports the ACHIEVED outcome: added\|removed\|unchanged (duplicate add / absent remove = unchanged, exit 0); dep add refuses a nonexistent target (exit 1). `type` is the ACTUAL canonical edge type when one type is involved (the existing edge's type on a duplicate add; the removed edge's type on an untyped remove), or the normalized filter on an unchanged typed remove; an absent any-type remove omits `type`. `types` is the sorted array of every canonical type removed when more than one is affected |
| `dep list <id>` | array of edges `{depends_on_id,type,created_at,created_by,direction}` (direction: depends-on\|dependent) |
| `comment <id> <text>` | comment object `{id,issue_id,author,text,created_at}` |
| `comments <id>` | array of comment objects |
| `note <id> <text>` | issue object |
| `stats` | `{"summary":{...counts...}}` |
| `search <query> [--status --label --limit --sort] [--summary]` | array; title+id case-insensitive substring; all statuses; default limit 50 silent; `--summary` emits lean objects |
| `remember <text> [--key]` | `{"action":"created"\|"updated","key","value"}` |
| `recall <key>` | `{"found":bool,"key","value"}` (exit 0 when not found) |
| `memories [keyword]` | array of `{"key","value","created_at","updated_at"}` (array, NOT a flat map — no reserved-key collisions possible) |
| `forget <key>` | `{"deleted":bool,"key"}` (real boolean) |
| `prime` | text: git-native workflow block (bleat wording only) |
| `doctor` | `{"healthy":bool,"checks":[{"name","status":"ok"\|"warn"\|"fail","details"}]}`; exit 1 only on fail. Checks include `dep_types` (warn on unknown edge types); nested mode appends the `nested_*` checks (pointer, gitignore line, checkout, origin, branch, ahead/behind); a legacy in-repo store FAILS with the `legacy_store` check (migrate) |
| `where` | `{"issue_count","mode","path","prefix"}`; `mode` is `nested` (a committed pointer names the issues repo), `legacy` (diagnostic: the code repo still tracks `.issues/` in-repo — mode REMOVED in N4, doctor fails with the migration pointer) or `file-only`. From a linked worktree, nested stores resolve to the MAIN worktree's `.issues/` |
| `import <file.jsonl> [--dry-run]` | `{"imported":N,"skipped":N}` — path REQUIRED (no silent stdin); accepts bd export (migration) and bleat export. `--dry-run` parses/validates/normalizes in memory and writes NOTHING, returning `{"dry_run":true,"existing_ids":N,"normalization":{"blocked_by":N,"parent_child":N,"relates_to":N},"skipped":N,"unknown_fields":{"<key>":count},"would_import":N}` (alphabetical). `existing_ids` = input ids already present; those issues are OVERWRITTEN by a real import (same id = replace, no merge). `unknown_fields` counts preserved-Extra key occurrences across input issues. Works on an initialized store; uninitialized tree exits 3 |
| `export [file]` | bleat JSONL to the positional path (or `--output`, else stdout): stored fields + preserved unknowns only, no derived |
| `github push [--dry-run] [--repo owner/name]` | one-way mirror of every issue to GitHub. `--repo` overrides the default parsed from `git remote get-url origin`; auth is `GITHUB_TOKEN`/`GH_TOKEN` (absent → exit 1). `--dry-run` computes the SAME plan the push applies and writes NOTHING (no GitHub writes, no local store writes): `{"dry_run":true,"repo","repo_source","would_create","would_update","would_skip","would_comment","actions":[{"id","action":"create"\|"update"\|"skip","reason","remote_number"?,"remote_url"?,"comments"?}],"warnings":[]}` (alphabetical). Apply: `{"repo","repo_source","created","updated","skipped","comments_created","results":[{"id","action":"created"\|"updated"\|"skipped","remote_number"?,"remote_url"?,"comments_created"?}],"warnings":[]}` (alphabetical). The per-issue bookmark is `external_ref` (canonical URL) + `metadata.sync` = `{provider, repo, number, hash, pushed_at, base, pulled}` — backend/repo identity, mirror number, last-pushed digest, timestamp, the additive field snapshot used as the 3-way merge base by pull, and the additive map of remote comment ids pull adopted locally (`pulled`, remote id → local comment id). Saved as progress so an aborted push is resume-safe |
| `version` | text: `bleat version <ver>[ (<commit> <date>)]`. The unstamped working-tree default is `bleat version 0.1.0`; released binaries stamp the v-less tag and append the commit/date, e.g. `bleat version 0.2.0 (abc1234 2026-01-02T03:04:05Z)` |
| `sync --push\|--pull\|--all [--remote=<name>] [--dry-run]` | git push/pull of the store's own git repo — nested mode: the ISSUES repo (`.issues/`; the code repo is never touched). File-only stores (not their own repo) error; a legacy tracked-in-code-repo store is REFUSED with a migration error (the in-repo mode was removed in N4): `{"after","before","branch","direction","dry_run","pulled","pushed","remote"}` (alphabetical, booleans real). Direction is EXPLICIT — none or more than one → exit 2. Nested mode: a pointer-only checkout (fresh code clone) is MATERIALIZED first — sync is the second materializing verb after init — then synced; a conflicting pull (or a push whose rebase conflicts) ABORTS the rebase, leaving the store exactly as it was (exit 1, `conflict`). `--dry-run` computes the plan from last-known tracking refs and writes nothing (no push, fetch or rebase); pull first to refresh behind counts. `--remote` defaults to `origin`. CLI-only (not an MCP tool) |
| `github pull [--dry-run] [--repo owner/name]` | two-way reconciliation (M7). `--repo` and auth as for push. Field-level 3-way merge using the additive `metadata.sync.base` snapshot. `--dry-run` computes the SAME plan apply executes and writes NOTHING: `{"dry_run":true,"repo","repo_source","would_create","would_update","would_skip","would_comment","conflicts":[{"id","field","local","remote","base"}],"actions":[...],"warnings":[]}` (alphabetical). Apply is ATOMIC: any conflict → write nothing, emit the SAME envelope with zero counts and the conflicts array populated (`conflicts`:`[{"id","field","local","remote","base"}]`, `base` null when no snapshot exists), exit 1; otherwise `{"repo","repo_source","created","updated","skipped","comments_created","conflicts":[],"results":[...],"warnings":[]}` (alphabetical). Pull twice = no-op. Comments: create-missing reverse (dedup marker); no comment-edit re-sync. A comment pulled FROM the remote is recorded in `metadata.sync.pulled` so it is adopted once (never twice) and never re-pushed; push skips pulled comments the remote already holds. Remote-only issues are adopted as new bleat issues (prefix-shaped id, remote timestamps/author preserved, close reason parsed from the body or `closed on GitHub`); their `hash` stays empty until the first push. Locked or vanished (deleted/transferred) remotes are skipped with warnings. A bookmark without a base snapshot (pre-M7) merges cleanly only when the hash proves the local side unchanged; otherwise differing fields conflict with an unknown base |
| `mcp` | no envelope: runs the native MCP server over stdio (stdout is the protocol channel). Takes no flags beyond `--actor`; tools return the SAME envelopes as the `--json` verbs, with the same default limits (ready 100, search 50). See `docs/MCP.md` |

`github push` details: `repo_source` names where the repository came from
(`flag --repo`, or `git remote` from the store root / working dir); the default
repo is derived from the store's repository root (parent of `.issues/`) first,
the working dir last. When neither `--repo` nor a `git remote origin` is
available the command exits 1 with
`Error: no --repo given and no git remote origin found (pass --repo owner/name)`.
Dry-run action objects carry `comments` — the pending
comment count for that issue. An issue's missing comments are folded into the
sync decision: a comment added after a push promotes the issue from skip to
update (so dry-run reports `would_update`/`would_comment` for it). The sync
bookmark (`metadata.sync`) is advanced only once the content write, the
close-PATCH (for closed issues) and all comment POSTs are confirmed; a partial
success stores an empty hash so the next run retries the missing writes. A
degraded run (a comment fetch failed) likewise stores an empty hash so the
deferred comments reconcile on the next run. `BLEAT_GITHUB_API_BASE` overrides
the REST base URL (default `https://api.github.com`); it is a **test-only seam**
and is never set in production. In human-readable mode the result summary line
goes to **stdout** and warnings to **stderr**.

Not initialized: exit 3, stderr `Error: no bleat store found` + hint
(`bleat init`, `BLEAT_DIR`). Unknown verb/flags: exit 2. Exception:
`bleat mcp` serves WITHOUT a store (needsStore=false); not-initialized
surfaces as a TOOL ERROR (isError) inside the protocol, never exit 3, and
the verb exits 0 on clean stdin EOF.

`sync` / commit-on-write: issue mutations commit `.issues/` once per user
mutation (topic `bleat: <verb> <id>`); a store outside a git working tree skips
the commit (file-only mode). Author comes from git config at the edge; a git
repo without `user.name`/`user.email` fails the write with a configure-identity
error. GitHub mirror (`github push`, M7) is separate from git `sync`.

## Storage (unchanged from DESIGN.md)

`.issues/<id>.json` file-per-issue, deterministic; `.issues/config.json`
{prefix, track_memories}; `.issues/memories/<key>.json` gitignored by default
via generated `.issues/.gitignore`; atomic temp+fsync+rename writes; random
base36 IDs with O_EXCL reservation; no cache (full scan 20–30ms at 669 issues).

## Migration

`bleat import` reads bd's JSONL export losslessly as a ONE-TIME MIGRATION
bridge (not interoperability): known fields mapped, derived/precomputed
fields AND bd's `_type` export-framing marker dropped, unknown fields
preserved verbatim (`due_at`, `defer_until`, `spec_id`, `pinned`, gates, …),
IDs kept. After migration, bleat's own export format is the only interchange
format. This is the ONLY place bd's format appears, and it is input-only.
