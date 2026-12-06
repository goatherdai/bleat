# billy API v1 (billy 0.1.0)

Billy is a distinct product. This is its OWN contract — it does not imitate
bd, and no bd envelope quirks survive here. Command names that coincide with
bd's (create, show, list, close, ...) are generic tracker vocabulary, not
compatibility. Interoperability and integration with beads are explicitly
NON-GOALS. The bd JSONL format appears ONLY as one-time migration input
(`billy import`), never as an output shape or an ongoing interchange format.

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
   1 general error, 2 usage/flag error, 3 not initialized. `--json` affects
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

`dependencies` has ONE representation everywhere: the stored edge
`{depends_on_id, type, created_at, created_by}`. Types: blocks, parent,
related, discovered-from, duplicates (input normalization: relates-to→related,
parent-child→parent, blocked-by/depends-on→blocks). Only `blocks` edges gate
readiness. No nested/enriched dep objects, no raw-vs-enriched split.

View rule (the ONLY permitted omission): list-shaped verbs (`list`, `ready`,
`blocked`, `search`) omit the `comments` array (counts still present); `show`
and the object verbs (`create`, `update`, `note`, `close`, `reopen`) include
it. Documented here, pinned by tests.

## Verbs and output shapes

Global flags: `--json`, `--actor=<name>` (default $USER), `--dir=<path>`
(init ONLY — rejected elsewhere, exit 2), `BILLY_DIR` env (names the .issues
dir). Standard `--flag=value` and `--flag value` forms; `--` ends flag parsing.
`--limit` everywhere: non-numeric or negative → exit 2; `0` = unlimited;
defaults: ready 100 (stderr hint when truncated), search 50 (silent), list
none. NO bd no-op globals.

| verb | success output (--json) |
|---|---|
| `init --prefix <p> [--track-memories]` | `{"path","prefix","track_memories"}` |
| `create <title> [-d --description --design --acceptance -p -t -l --labels --assignee --id --deps --external-ref --estimate]` | issue object |
| `show <id>...` | array of issue objects (with comments) |
| `list [--status --priority --type --assignee --label --label-any --title --unassigned --no-assignee --limit --sort --parent]` | array (no default limit) |
| `ready [same filters]` | array; open only, no open blocks; default limit 100, stderr hint when truncated |
| `blocked` | array; open issues with open blockers |
| `update <id> [--status --priority --assignee --title --description --design --acceptance --notes(append) --external-ref]` | issue object; present-empty clears; status must be open\|in_progress\|closed and priority 0–4 (invalid → exit 2; same validation on create) |
| `update <id> --claim` | issue object; ONE atomic write (assignee+status+started_at); refuses closed; NO lease/heartbeat fields |
| `close <id>... [--reason]` | array of issue objects |
| `reopen <id>... [--reason]` | array of issue objects |
| `dep add <id> <target> [--type]` / `dep remove <id> <target> [--type]` | `{"issue_id","depends_on_id","type","action"}` — action reports the ACHIEVED outcome: added\|removed\|unchanged (duplicate add / absent remove = unchanged, exit 0). dep add refuses a nonexistent target (exit 1) |
| `dep list <id>` | array of edges `{depends_on_id,type,created_at,created_by,direction}` (direction: depends-on\|dependent) |
| `comment <id> <text>` | comment object `{id,issue_id,author,text,created_at}` |
| `comments <id>` | array of comment objects |
| `note <id> <text>` | issue object |
| `stats` | `{"summary":{...counts...}}` |
| `search <query> [--status --label --limit]` | array; title+id case-insensitive substring; all statuses; default limit 50 silent |
| `remember <text> [--key]` | `{"action":"created"\|"updated","key","value"}` |
| `recall <key>` | `{"found":bool,"key","value"}` (exit 0 when not found) |
| `memories [keyword]` | array of `{"key","value","created_at","updated_at"}` (array, NOT a flat map — no reserved-key collisions possible) |
| `forget <key>` | `{"deleted":bool,"key"}` (real boolean) |
| `prime` | text: git-native workflow block (billy wording only) |
| `doctor` | `{"healthy":bool,"checks":[{"name","status":"ok"\|"warn"\|"fail","details"}]}`; exit 1 only on fail |
| `where` | `{"path","prefix","issue_count"}` |
| `import <file.jsonl> [--dry-run]` | `{"imported":N,"skipped":N}` — path REQUIRED (no silent stdin); accepts bd export (migration) and billy export. `--dry-run` parses/validates/normalizes in memory and writes NOTHING, returning `{"dry_run":true,"existing_ids":N,"normalization":{"blocked_by":N,"parent_child":N,"relates_to":N},"skipped":N,"unknown_fields":{"<key>":count},"would_import":N}` (alphabetical). `existing_ids` = input ids already present; those issues are OVERWRITTEN by a real import (same id = replace, no merge). `unknown_fields` counts preserved-Extra key occurrences across input issues. Works on an initialized store; uninitialized tree exits 3 |
| `export [file]` | billy JSONL to the positional path (or `--output`, else stdout): stored fields + preserved unknowns only, no derived |
| `version` | text: `billy version 0.1.0` |

Not initialized: exit 3, stderr `Error: no billy store found` + hint
(`billy init`, `BILLY_DIR`). Unknown verb/flags: exit 2.

## Storage (unchanged from DESIGN.md)

`.issues/<id>.json` file-per-issue, deterministic; `.issues/config.json`
{prefix, track_memories}; `.issues/memories/<key>.json` gitignored by default
via generated `.issues/.gitignore`; atomic temp+fsync+rename writes; random
base36 IDs with O_EXCL reservation; no cache (full scan 20–30ms at 669 issues).

## Migration

`billy import` reads bd's JSONL export losslessly as a ONE-TIME MIGRATION
bridge (not interoperability): known fields mapped, derived/precomputed
fields AND bd's `_type` export-framing marker dropped, unknown fields
preserved verbatim (`due_at`, `defer_until`, `spec_id`, `pinned`, gates, …),
IDs kept. After migration, billy's own export format is the only interchange
format. This is the ONLY place bd's format appears, and it is input-only.
