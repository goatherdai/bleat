# Migrating from bd to bleat

Migration is a ONE-TIME bridge: bd's JSONL is input only. Coexistence — the
`.beads/` tree left in place, read-only — is the intended end state; cutover
is optional per repo.

## 1. Export from the live database

Run a FULL export from the live Dolt-backed DB at cutover time:

    bd export --all -o bd-all.jsonl

Do NOT migrate from `.beads/issues.jsonl`: that passive export is LOSSY —
memories, some metadata and due/defer fields are absent from it.

Memories are NOT in a default `bd export` either (they are treated as
sensitive; `--include-memories` opts in). Bleat memories are gitignored by
default (`init --track-memories` opts back in), so memory data remains a
deliberate, separate decision.

## 2. Dry run and review the census

    bleat import bd-all.jsonl --dry-run --json

Review `would_import`, `skipped`, `existing_ids` (those ids already exist and
a real import OVERWRITES them — import is id = replace, no merge), the
`normalization` counts (dep-type renames) and `unknown_fields` (preserved bd
keys that will round-trip through bleat's export).

## 3. Import

    bleat import bd-all.jsonl

## 4. Check health

    bleat doctor

## 5. Round-trip diff

    bleat export bleat-all.jsonl
    diff <(bleat export) bd-all.jsonl

The diff must be read normalization-aware — these differences are expected:

- dep-type renames: `parent-child`→`parent`, `relates-to`→`related`,
  `blocked-by`/`depends-on`→`blocks`;
- stripped derived/precomputed keys: `dependency_count`, `dependent_count`,
  `comment_count`, `is_blocked`, `is_ready`, `blocked_by`, `blocked_by_count`,
  `revision`;
- stripped lease shim: `lease_expires_at`, `heartbeat_at`;
- stripped `_type` export framing (bleat re-emits its own `_type`);
- dropped dep-object fields bleat does not model (`issue_id` on edges);
- timestamps reformatted to exactly 9 fractional digits;
- state-duplicating labels dropped (`priority::*`, `type::*`);
- `metadata` object key order and stringification normalized.

Everything else — including `due_at`, `defer_until`, `spec_id`, `pinned`,
gates and any future bd field — is preserved verbatim in bleat's stored files
and export.

## 6. Keep bd read-only

Leave `.beads/` in the tree, untouched, until trust is established. Bleat
writes only `.issues/`, so both can coexist indefinitely.

## Idempotence

export → import (fresh store) → export is byte-identical, and re-importing an
export into the same store overwrites without drift. The files are the
product; this is pinned by `internal/store/migration_roundtrip_test.go`.
