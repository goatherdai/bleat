---
name: git-native-issue-tracker
description: Design for a standalone git-tracked issue tracker with its own bleat-native CLI/API (docs/API.md), one-way GitHub push sync, and a one-time bd import bridge. Coexists with beads; no interop goal.
status: draft
---

# bleat — git-native issue tracker (design plan)

Owner decisions (2026-12-06): **standalone tool only** — a distinct product with its
OWN bleat-native command/API surface (the contract is `docs/API.md`); interoperability
and integration with beads are explicit NON-GOALS. bleat **coexists** with beads; a
one-time `bleat import` of bd's JSONL is a migration bridge (input-only), never an
ongoing interchange format. **GitHub sync = one-way push first.** Working name `bleat`
(goat theme, short); repo `goatherdai/bleat`.

## Motivation (evidence from the 2026-12-06 audit)

- Dolt fragility is documented project pain: hang-diagnostic protocols, non-fast-forward
  `bd dolt push`, orphan test DBs, ~1s/write, and bead IDs purged from the DB leaving
  ghost references in epic descriptions.
- The project's real bd surface is ~10 verbs: `prime`, `ready`, `show`, `list`, `create`,
  `update --claim`, `close`, `comment`, `remember`, `where` (+ `dep`, `note`, `stats`,
  `blocked` used by MCP tools).
- `bd` does not serve MCP; the `beads_*` tools come from `beads-mcp` (Python FastMCP)
  which shells out to `bd … --json` (`bd_client.py`: `[bd, *args, *globals, "--json", *operands]`).
  A CLI-compatible binary keeps all 21 MCP tools working via `BEADS_PATH`.
- Data: 664 issues / 1.79 MB JSONL; stable key order; 6-key dep edges; inline comments;
  `external_ref` already holds 196 canonical GitHub issue URLs.

## Goals / non-goals

Goals: issues are git-tracked files that ride with checkouts/PRs/worktrees; no server,
no Dolt, no DoltHub; a bleat-native CLI with one deterministic `--json` schema everywhere
(`docs/API.md`); one-way GitHub push sync; lossless one-time migration preserving IDs.
Non-goals (v1): bd/beads interoperability or envelope compatibility (the bd surface was
deliberately removed); bidirectional GitHub merge; daemons/HTTP serve; multi-repo
hydration; leases/heartbeats; wisps/ephemeral issues; Jira/Linear/etc.; editing history.

## Storage spec

- `.issues/<id>.json` — one file per issue, tracked. File-per-issue is the load-bearing
  choice (Maildir vs mbox): concurrent agents/worktrees editing different issues never
  conflict; same-issue edits are genuine 3-way merges. Issues ride yaah's proposal
  settlement naturally.
- Deterministic JSON: stable key order, no derived fields persisted (`is_blocked`,
  `dependency_count`, `dependent_count`, `comment_count` are computed at read time).
- Schema (from the audit's field census): id, title, description, design,
  acceptance_criteria, notes, status (open|in_progress|closed|blocked-derived),
  priority 0–4, issue_type, assignee, owner, labels[], created_at/by, updated_at,
  started_at, closed_at, close_reason, external_ref, dependencies[], comments[],
  estimated_minutes, metadata (real JSON object, not a string).
- Dependency edge: `{depends_on_id, type, created_at, created_by}` stored ONCE on the
  dependent; reverse index derived. Normalize `related`/`relates-to` → `related`;
  `parent-child` → `parent`. Parentage lives ONLY in the edge (dotted IDs kept as
  opaque legacy strings at migration, never generated).
- Comments: inline append-only array `{id, author, text, created_at}` (id = random,
  dedupable). Notes: append-only string as today.
- IDs: `<prefix>-<4+ char random base36>` — no counter file (merge hotspot). Collision
  check against the index at create; retry on collision.
- Memories (`bd remember`): `.issues/memories/*.json`, **gitignored by default**
  via a generated `.issues/.gitignore` containing `memories/` (sensitive agent
  context). Decision FINALIZED (wave B): config `"track_memories": true` opts
  in; `init --track-memories` omits the ignore line. Setting the config AFTER
  init does NOT remove an already-written `memories/` line — that line must be
  deleted by hand (doctor WARNs if it is left, so the config never silently
  lies about memories being committed). remember/recall/memories/forget work
  regardless of tracking.
- Cache: **DROPPED for v1.** The spike measured 20-30ms cold full-scan
  `list`/`ready` on the real 669-issue export, so files are truth and a cache is
  not needed. No SQLite in v1. FTS remains a possible future FEATURE (a search
  verb upgrade), never a cache.
- Claim: assignee+status+started_at in ONE atomic write (atomicfile pattern) with
  optional `--if-digest` CAS. Cross-machine races = git non-fast-forward → pull/rebase/
  retry; file-per-issue makes this trivial.

## CLI / API surface (bleat-native)

The authoritative contract is **`docs/API.md`** (bleat API v1). In summary: ONE issue
schema emitted identically by every verb that returns issues (alphabetical keys,
9-digit RFC3339 UTC timestamps, real booleans/numbers, always-present derived fields
`is_blocked`/`blocked_by`/`dependency_count`/`dependent_count`/`comment_count`/`revision`);
`dependencies` is ONE stored-edge form everywhere; the only view omission is that
list-shaped verbs omit the `comments` array. Global flags: `--json`, `--actor`,
`--dir` (init), `BLEAT_DIR` env. Exit codes: 0 success, 1 general error, 2 usage/flag
error, 3 not initialized (`Error: no bleat store found` + hint). Verbs: `init`, `create`,
`show`, `list`, `ready`, `blocked`, `update` (incl. `--claim`), `close`, `reopen`,
`dep add|remove|list`, `comment`, `comments`, `note`, `stats`, `search`, `remember`,
`recall`, `memories`, `forget`, `prime`, `doctor`, `where`, `import`, `export`,
`github push`, `version`.
`prime` emits the git-native workflow block. No interactive `edit` verb.

bleat's own query defaults (not bd mirroring): `ready` defaults to **100** rows with a
stderr hint when truncated (`--limit 0` lifts it); `list` has **no** default cap;
`search` defaults to **50** rows with silent truncation, matching TITLE and ID only and
including closed issues.

## GitHub sync — phase 1 (one-way push)

- Repo is source of truth; GitHub is a mirror. `bleat github push [--dry-run]`.
- Per-issue sync state: `external_ref` (canonical URL) + last-pushed content hash
  (stored in the issue's `metadata.sync` block so it rides git).
- Mapping: title/description(+design+acceptance composed body), state, labels
  (minus normalized-away state labels), assignee; parent-child → GitHub sub-issues;
  blocks → "Blocked by #N" body lines; comments pushed with an embedded
  `<!-- bleat:<comment-id> -->` marker for idempotence/dedup.
- `--dry-run` must compute its report with the SAME predicate the push applies
  (repo honesty standard: preview-vs-apply parity).
- Rate-limit aware batching; no webhooks in v1. Phase 2 (pull + 3-way merge against
  last-synced snapshot, explicit conflict policy) is a separate future design.

## Migration

1. Full `bd export --all` at cutover (the passive on-disk export is LOSSY: memories,
   metadata, due/defer, spec_id, gates absent — do not migrate from the stale file).
2. Transform to file-per-issue; normalize dep-type and label vocabularies; drop
   precomputed counts; keep IDs verbatim (PRs/branches/commits reference them).
3. `bleat doctor` + round-trip diff against the export; dry-run in a scratch clone.
4. Keep `.beads/` read-only in-tree until trust established; cutover = config flip
   (`BEADS_PATH` → bleat) + skills/AGENTS.md wording update, one PR.

## Parallel trial: bd no-db mode (cheap validation, NOT on the live repo)

- In a scratch clone: set `no-db: true` in `.beads/config.yaml`, un-ignore
  `issues.jsonl`, import the full export, track the file, live with it.
- Measure: merge-conflict frequency with two worktrees editing issues, write latency,
  whether `bd github`/hooks/`beads-mcp` still work in no-db mode.
- Expected finding: single-file merge hotspot — this validates the file-per-issue
  design. Do NOT flip the live repo's config without explicit owner approval.

## Milestones

- M0: this plan; create `goatherdai/bleat` repo skeleton (Go, MIT OR Apache-2.0,
  stdlib-only deps + modernc.org/sqlite).
- M1: store + core verbs + tests (create/show/list/ready/update/close/dep/comment).
- M2: CLI contract complete — every `docs/API.md` row pinned by `internal/cli`
  contract tests, plus the agent skill gate (a yaah session drives bleat via its own
  commands). Memories decision finalized.
- M3: migration tool + dry-run on the real 664-issue export.
- M4: `github push` + `--dry-run` parity.
- M5: OPTIONAL coexistence — bleat ships alongside beads; adopting it is a per-repo
  choice, not a forced replacement (config/flip in a cutover PR only if a repo opts in).

## Risks

- beads-mcp compatibility details (exact arg shapes, JSON envelopes, exit codes) —
  mitigated by M2 being a real-session gate, not a unit test.
- bd export lossiness — mitigated by exporting from the DB at cutover, not the file.
- Claim races across machines — accepted; git push race is the arbiter, documented.
- Sensitive memories in git — gitignored by default.
- Scope creep toward bidirectional sync — explicitly phase 2.
