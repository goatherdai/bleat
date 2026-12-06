---
name: git-native-issue-tracker
description: Design for a standalone git-tracked issue tracker (bd-compatible CLI, beads-mcp reuse, one-way GitHub push sync) replacing Dolt-backed beads; parallel bd no-db trial.
status: draft
---

# billy — git-native issue tracker (design plan)

Owner decisions (2026-12-06): **standalone tool only** (separate repo, bd-compatible CLI;
yaah consumes it via the existing `beads-mcp` Python wrapper pointed at the new binary);
**trial bd's `no-db` mode in parallel** with the build; **GitHub sync = one-way push first**.
Working name `billy` (goat theme, short); name is bikesheddable, repo `goatherdai/billy`.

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
no Dolt, no DoltHub; bd-compatible CLI + `--json`; one-way GitHub push sync; lossless
migration preserving existing IDs.
Non-goals (v1): bidirectional GitHub merge, daemons/HTTP serve, multi-repo hydration,
leases/heartbeats, wisps/ephemeral issues, Jira/Linear/etc., editing history rewriting.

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

## CLI surface (bd-compatible)

Verbs v1: `init`, `create`, `show`, `list`, `ready`, `blocked`, `update` (incl.
`--claim`), `close`, `reopen`, `dep add|remove|list`, `comment`, `note`, `stats`,
`search`, `remember`, `recall`, `where`, `prime`, `doctor`, `export`, `import`,
`github push|status`. Every read verb supports `--json`. Exit codes match bd for
read verbs: an uninitialised tree exits **1** with empty stdout (exit 3 belongs
only to `bd hooks run`, never to a read verb). Global flags compatible with what
`beads-mcp` passes (`--actor`, working-dir handling, `BEADS_*` env equivalents).
`prime` emits the workflow context block (git-native wording). No interactive
`edit` verb (skills forbid it anyway).

Verified bd query behaviour (live, bd 1.3.1) that billy mirrors exactly:

- `ready` defaults to **100** rows and prints a stderr hint when truncated.
- `list` has **no** default cap — bd help's "default 50" is a dead knob.
- `search` defaults to **50** rows with **silent** truncation (no stderr hint),
  matches TITLE and ID only, and includes closed issues.

MCP compatibility gate (M2): run the real `beads-mcp` server against `billy` and
exercise all 15 non-admin tools from a yaah session; admin tools (`validate`,
`repair_deps`, …) map to `doctor` equivalents or return honest not-supported.

## GitHub sync — phase 1 (one-way push)

- Repo is source of truth; GitHub is a mirror. `billy github push [--dry-run]`.
- Per-issue sync state: `external_ref` (canonical URL) + last-pushed content hash
  (stored in the issue's `metadata.sync` block so it rides git).
- Mapping: title/description(+design+acceptance composed body), state, labels
  (minus normalized-away state labels), assignee; parent-child → GitHub sub-issues;
  blocks → "Blocked by #N" body lines; comments pushed with an embedded
  `<!-- billy:<comment-id> -->` marker for idempotence/dedup.
- `--dry-run` must compute its report with the SAME predicate the push applies
  (repo honesty standard: preview-vs-apply parity).
- Rate-limit aware batching; no webhooks in v1. Phase 2 (pull + 3-way merge against
  last-synced snapshot, explicit conflict policy) is a separate future design.

## Migration

1. Full `bd export --all` at cutover (the passive on-disk export is LOSSY: memories,
   metadata, due/defer, spec_id, gates absent — do not migrate from the stale file).
2. Transform to file-per-issue; normalize dep-type and label vocabularies; drop
   precomputed counts; keep IDs verbatim (PRs/branches/commits reference them).
3. `billy doctor` + round-trip diff against the export; dry-run in a scratch clone.
4. Keep `.beads/` read-only in-tree until trust established; cutover = config flip
   (`BEADS_PATH` → billy) + skills/AGENTS.md wording update, one PR.

## Parallel trial: bd no-db mode (cheap validation, NOT on the live repo)

- In a scratch clone: set `no-db: true` in `.beads/config.yaml`, un-ignore
  `issues.jsonl`, import the full export, track the file, live with it.
- Measure: merge-conflict frequency with two worktrees editing issues, write latency,
  whether `bd github`/hooks/`beads-mcp` still work in no-db mode.
- Expected finding: single-file merge hotspot — this validates the file-per-issue
  design. Do NOT flip the live repo's config without explicit owner approval.

## Milestones

- M0: this plan; create `goatherdai/billy` repo skeleton (Go, MIT OR Apache-2.0,
  stdlib-only deps + modernc.org/sqlite).
- M1: store + core verbs + tests (create/show/list/ready/update/close/dep/comment).
- M2: beads-mcp compatibility verified end-to-end from a yaah session; memories
  decision finalized.
- M3: migration tool + dry-run on the real 664-issue export.
- M4: `github push` + `--dry-run` parity.
- M5: cutover PR (config, skills, AGENTS.md), `.beads/` retirement plan.

## Risks

- beads-mcp compatibility details (exact arg shapes, JSON envelopes, exit codes) —
  mitigated by M2 being a real-session gate, not a unit test.
- bd export lossiness — mitigated by exporting from the DB at cutover, not the file.
- Claim races across machines — accepted; git push race is the arbiter, documented.
- Sensitive memories in git — gitignored by default.
- Scope creep toward bidirectional sync — explicitly phase 2.
