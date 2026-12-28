---
name: git-native-issue-tracker
description: Design for a standalone git-tracked issue tracker with its own bleat-native CLI/API (docs/API.md), two-way GitHub sync (mirror push + reconciliation pull), and a one-time bd import bridge. Coexists with beads; no interop goal.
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

- **Product rationale (owner, 2026-12-06):** make issue tracking an AI-native
  experience and eliminate the need for an additional tracking service. Issues
  are integral to the repo they refer to — there is no compelling reason to
  track them separately. Everything below follows from that: git-tracked files,
  read-time derivation, no server.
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
(`docs/API.md`); two-way GitHub sync (push + pull, M7); lossless one-time migration preserving IDs.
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
error, 3 not initialized (`Error: no bleat store found` + hint). Exception:
`bleat mcp` serves WITHOUT a store (needsStore=false); not-initialized
surfaces as a TOOL ERROR (isError), never exit 3, and the verb exits 0 on
clean stdin EOF. Verbs: `init`, `create`,
`show`, `list`, `ready`, `blocked`, `update` (incl. `--claim`), `close`, `reopen`,
`dep add|remove|list`, `comment`, `comments`, `note`, `stats`, `search`, `remember`,
`recall`, `memories`, `forget`, `prime`, `doctor`, `where`, `import`, `export`,
`github push`, `version`, `mcp`.
`prime` emits the git-native workflow block. No interactive `edit` verb.

bleat's own query defaults (not bd mirroring): `ready` defaults to **100** rows with a
stderr hint when truncated (`--limit 0` lifts it); `list` has **no** default cap;
`search` defaults to **50** rows with silent truncation, matching TITLE and ID only and
including closed issues.

## Public facade and embedding architecture

`internal/` is private by design; the module-root package `bleat`
(`github.com/goatherdai/bleat`) is the ONE curated public facade, so external Go
consumers can embed the core as a library. The layering, innermost first:

```
cmd/bleat ──▶ internal/cli ──▶ internal/store
                 │   │             ▲
                 │   └──────────▶ bleat (facade) ──▶ internal/store
                 ▼                             └──▶ internal/remotesync ──▶ internal/store
            internal/mcp ───────────┘              (GitHub adapter: stdlib net/http)
                                    ▲
                                    └── future external consumer (e.g. the yaah harness)
```

internal/cli imports internal/mcp (the `mcp` verb) AND the facade directly
(cmdReady/cmdSearch share its limit policy); internal/mcp imports ONLY the
facade in non-test code. The one back-edge — internal/mcp's TESTS importing
internal/cli for the parity comparison — is test-only.

- `internal/store` is the self-contained core: file-per-issue storage, derived
  ready/blocked, memories, search, doctor, the `metadata.sync` bookmark, and
  deterministic envelope rendering. It imports NO other bleat package.
- `internal/remotesync` (M7/1, `bleat-c6zm`) is the backend-neutral sync
  engine: the `Remote` port, the push plan/apply policies (hoisted from
  `internal/cli` so CLI, MCP and embedders share ONE implementation), the
  GitHub REST adapter and a fake for tests. It imports only `internal/store`
  and stdlib.
- `internal/cli` is the presentation layer (verbs, flags, exit codes), built ON
  the store.
- The root `bleat` package is a **curated wrapper, not wholesale promotion**:
  `type Store struct` holds a private `*store.Store`; constructors mirror the
  store lifecycle (`Discover`, `Init`, `InitWith`, `DefaultDir`) and selected
  operations are forwarded as methods.
- Consumers depend on the facade only: an external program (yaah today) and
  the `bleat mcp` server (`internal/mcp`) both import
  `github.com/goatherdai/bleat`, never `internal/...`.

Why a curated wrapper plus type **aliases** rather than copies:

- One-schema contract: `type Issue = store.Issue`, and `Dependency`, `Comment`,
  `Meta`, `T`, `Index`, `Filter`, `Stats`, `DoctorReport`, `Memory`, … are
  ALIASES, so an `Issue` read through the facade is the exact type the CLI reads
  and writes. There is one definition to keep honest and values pass freely
  across the boundary.
- Curated functions, promoted types: only hand-picked FUNCTIONS are
  re-exported, so unforwarded internals can change freely. The type ALIASES
  are a different promise: an alias promotes the aliased type's ENTIRE
  exported field and method set, so from this commit that set is a permanent,
  additive-only public contract. Reshaping an aliased type — removing or
  retyping a field, changing a method signature — is a breaking change even
  though the definition lives in `internal/`. Errors are the SAME values
  (`bleat.ErrNotInitialized == store.ErrNotInitialized`), so `errors.Is` works
  across the boundary.
- The deterministic envelope emitters (`ShowJSON`, `IssuesJSON`, `IssueJSON`,
  `StatsJSON`, …) are forwarded verbatim, so an embedding consumer emits the
  EXACT bytes the CLI prints — the pinned JSON in `docs/API.md` cannot drift
  between the CLI and a library caller.
- **stdlib-only guarantee**: the facade's only non-stdlib imports are
  `internal/store` and `internal/remotesync` (both bleat-internal and
  stdlib-only themselves), so an embedding consumer inherits zero third-party
  dependencies. The module's `go.mod` now carries the MCP SDK (owner-accepted
  for M6), but it is confined to `internal/mcp`: no facade, store or sync
  code imports it, so the guarantee holds at the package level.

Verb-level composition now lives in the facade (M6): `Create`/`Update`
(the CLI's defaults, presence semantics and validation messages),
`AddDep`/`RemoveDep` achieved-semantics, `DefaultListFilter`/
`DefaultReadyFilter`, the ready/search default-limit policy
(`ReadyDefaultLimit`/`SearchDefaultLimit`/`CapReady`/`ValidateLimit`),
`Where` assembly, the shared `--deps` parse step (`DepSpec`/`ParseDepSpec`)
and the close/reopen gather (`StateChangeIssues`), alongside the earlier
faithful conveniences (`AddComment`, `AddNote`, `Index`, `Ready`, `Blocked`,
`List`, `Search`, `Stats`). The CLI keeps its own flag-shaped
implementations but delegates three policy steps to the facade (bleat-772t):
`cmdCreate` parses `--deps` through `ParseDepSpec`, `filterFrom` fills the
empty-status default through `DefaultReadyFilter`/`DefaultListFilter`, and
`renderStateChange` gathers through `StateChangeIssues` over its own index.
The update verb's error WORDING stays DELIBERATELY split — CLI flag
spellings vs flag-free facade messages (docs/MCP.md, Errors) — guarded by
`internal/cli/update_drift_test.go`, which pins both policies to the same
accept/reject and exit-class outcomes without unifying the wording; do not
"finish" that dedup. Otherwise the facade copies the POLICY (CLI-adapted
messages, defaults, achieved outcomes) and the parity tests in
`internal/mcp` pin the two surfaces to the same envelope bytes. Version
reporting stays in `internal/cli` (ldflags/build-info resolution); the CLI
passes the effective version INTO the MCP server, which never imports cli
(that would be a cycle).

The next layering step is the **git-native core** (`bleat-10jl`): a swappable
git seam (`Git` port + `os/exec` adapter) above the git-free store, so bleat
drives clone/commit/sync itself while the facade stays stdlib-only. The
interface contract and semantics decisions are recorded in
[docs/GIT-SEAM.md](GIT-SEAM.md), informed by the `bleat-22n5` spike
(no-dirty canonical writes, non-fast-forward retry, lossless conflict abort).
The git-aware write path is now wired: facade issue mutations commit `.issues/`
once per mutation via `CommitPaths`; `bleat sync` pushes/pulls explicitly with
a pinned envelope (docs/API.md). `internal/store` remains the git-free file
primitive; the facade runs all git-aware operations under its concurrency lock.

**Concurrency contract (`bleat-cq5k`).** The facade `Store` is SAFE FOR
CONCURRENT USE: one `sync.RWMutex` serializes WHOLE operations, so multi-step
compositions (`Create`/`Update`/`AddDep`: load → mutate → save, plus reverse
edges) are atomic and `Index`/`Ready`/`List`/`Stats` derive from a consistent
`.issues/` snapshot. `internal/store` stays the UNSYNCHRONIZED primitive —
atomic per-file writes (`os.Rename`) only — and is used directly only by the
single-threaded CLI; embedders must go through the facade. Future git-aware
operations must run under the same facade lock (or be externally serialized)
so a commit cannot race an issue write. `concurrency_test.go` proves
concurrent create/update/close, no lost comments on one issue, and snapshot
consistency under `go test -race`.

## Native MCP server (M6)

`bleat mcp` serves the tracker over stdio from the SAME binary, replacing
the retired beads-mcp path (Python FastMCP shelling out to `bd … --json`).
Design decisions (owner-fixed):

- **Official Go SDK, pinned v1.3.0**
  (`github.com/modelcontextprotocol/go-sdk`). Its go 1.23 floor fits bleat's
  go 1.24 directive; v1.4+ needs a newer Go. Upgrade path: raise the Go
  directive, bump the pin, re-run the `internal/mcp` parity tests (they pin
  envelope bytes, so SDK framing drift fails loudly). The SDK dependency is
  accepted by the owner and confined to `internal/mcp`; the facade stays
  stdlib-only.
- **Single binary, in-process**: `internal/mcp` consumes ONLY the root
  facade — no `internal/store` imports in non-test code, no `internal/cli`
  import (cycle). The CLI wires the verb and passes `effectiveVersion()` in.
- **Byte parity is the acceptance bar**: every tool returns the facade's
  forwarded deterministic envelope — the exact bytes the CLI prints.
  `internal/mcp`'s tests prove it over the SDK's in-memory transport pair:
  read verbs byte-compared against the CLI on one shared store; close/reopen
  against the CLI's show presenter over the post-state; timestamp-free
  envelopes (dep action, memory verbs) by achieved-outcome replay; create/
  update/note/comment on parallel fresh stores with only volatile fields
  (timestamps, revision, comment UUIDs) masked, plus unmasked comparisons
  against the facade renderer over the post-mutation state.
- **Serialization**: one mutex around every tool call (file store,
  read-modify-write safety). Store discovery is per call (`BLEAT_DIR`
  honored), so the server starts without a store and tools report the
  not-initialized error until one exists.
- **Error mapping**: `ErrNotInitialized` → tool error with the init hint;
  validation/not-found → tool error with the CLI-adapted message; a bad call never
  crashes the session. `doctor` mirrors the CLI's exit 1 as `isError` while
  still carrying the full envelope.
- **Limits**: the CLI's default-limit policy applies unchanged (ready 100
  with a stderr hint, search 50 silent, list uncapped; `limit: 0` lifts).
  Stdout belongs to the protocol; diagnostics go to stderr.

Tool reference and client configuration: `docs/MCP.md`.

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
  last-synced snapshot, explicit conflict policy) is M7 below.

## GitHub sync — M7 two-way pull (design settled)

Reverses the v1 non-goal. Pull brings the human GitHub view back into bleat and
reconciles two-way edits. Designed FIRST (no pull code until this record is
approved); backend-neutral and facade-first. Separate from the canonical store
(git-native cross-location) — GitHub is the human↔machine interface only.

### Decision record (all OWNER DECISIONS, 2026-12-07)

| # | Decision | Settled |
| --- | --- | --- |
| D1 conflict | Field-level 3-way merge backed by an ADDITIVE synced-base snapshot in `metadata.sync` (last-pushed field values, not just the hash). Only-one-side-changed → take that side; both same → keep; both different → per-field conflict. `hash` stays the change-detection digest; the snapshot is the merge base. | 2026-12-07 |
| D2 comments | Create-missing reverse: pull creates GitHub comments not yet mirrored, deduped by `<!-- bleat:<comment-id> -->`; bleat-originated comments skipped; author from GitHub login; `created_at` preserved. No comment-edit re-sync either direction. | 2026-12-07 |
| D3 fields | Round-trip state (open↔closed), title, body↔description/design/acceptance, labels, single assignee (multi→first, lossy). Ignore milestone and bleat-only priority/type; `in_progress`→open (lossy). Deleted/locked/transferred issues skipped with warning. Lossiness pinned in docs. | 2026-12-07 |
| D4 backend | Generic `Remote` port (list/create/update/add-comment, plan/apply) with a GitHub adapter + fake for tests. Hoist plan/apply into a facade-first sync package so CLI, MCP and embedded yaah share it. No other real backend now; conflict model is backend-neutral. | 2026-12-07 |
| D5 bookkeeping | After a successful pull apply, advance `metadata.sync` hash + base to the MERGED bleat issue; keep `number`/`pushed_at` as the last successful push facts. Prevents repeated conflict loops. | 2026-12-07 |
| D6 conflicts on apply | Atomic abort: any field conflict → write NOTHING, emit a conflicts envelope (`id`,`field`,`local`,`remote`,`base`) and exit 1. `--dry-run` uses the SAME predicate. Pull twice = no-op. | 2026-12-07 |

### Identity mapping

`metadata.sync.number` (mirror-owned bookmark) + `external_ref` are the only
trustworthy GitHub↔bleat identity sources. GitHub-only issues (no counterpart)
mint new bleat ids via the configured prefix with O_EXCL collision avoidance.
Never trust a foreign-repo `external_ref` (push already guards this).

### Implementation notes (M7/1–M7/2)

The engine lives in `internal/remotesync` (facade re-export in the root
package). Beyond the D1–D6 record, the pull planner settles:

- **Reverse comment dedup**: a remote comment adopted into bleat carries no
  marker, so the bookmark keeps an additive `pulled` map (remote comment id →
  local comment id). Pull adopts a remote comment once; push never re-posts
  a pulled comment (the remote already holds it). Marked comments are
  bleat-originated and never re-adopted (a locally deleted comment stays
  deleted; its remote copy is left untouched).
- **Bookmark advance rule**: after a pull apply, `hash`+`base` advance to the
  merged issue ONLY when no field has a pending local-only change — the
  remote then already holds the merged content, and the next push is a no-op.
  A pending local edit leaves the last-push facts alone so the next push
  still mirrors it. This prevents both conflict loops and silent mirror
  drift.
- **Adoption**: a remote-only issue becomes a new bleat issue (prefix-shaped
  id minted without disk reservation — planning is write-free), with remote
  title/body-parsed fields/labels (vocabulary stripped)/first
  assignee/timestamps/author and every comment adopted. Its `hash` stays
  empty (never pushed); `base` is the adopted state — the first push
  canonicalizes the remote body and completes the bookmark.
- **No-base bookmarks** (pre-M7, or degraded pushes): a differing field
  merges cleanly only when `hash` proves the local side unchanged since the
  last push; otherwise it conflicts with an unknown base rather than
  guessing.
- **Body decomposition** mirrors `composeBody`'s stable order: the marker
  footer and trailing `Blocked by …` paragraphs are stripped, the recognized
  `## Design` / `## Acceptance Criteria` / `## Close Reason` sections split
  at paragraph starts, and unrecognized text stays in the section it sits in
  (leading text = description). Free-form human bodies degrade gracefully.
- **Status compares in pushed space** (`in_progress ≡ open`, D3 lossy):
  the local refinement never reads as a change and is never clobbered;
  close reasons parse from the body or default to `closed on GitHub`.

### Status

Phases 1–4 are IMPLEMENTED (`bleat-c6zm`, `bleat-jpxd`, `bleat-zgvl`,
`bleat-qabl`): the engine in `internal/remotesync`, the facade surface, and
the `github pull [--dry-run]` verb with the envelopes above. Phase 5 (this
section + the API.md pull contract) is kept current with the implementation.

### Implementation phases (children of `bleat-lo6d`)

1. `Remote` port + GitHub adapter + fake, facade-first sync package.
2. Pull plan: identity mapping, field-level 3-way merge, conflict detection,
   base-snapshot schema addition (additive).
3. Pull apply: create/update + create-missing comments, bookkeeping advance,
   atomic abort on conflicts.
4. `github pull --dry-run` parity + idempotence tests; conflict envelope tests.
5. Docs: this M7 section, `docs/API.md` pull contract, conflict-policy record.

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

## Canonical store — cross-location writes (bf4z / bleat-4xuo)

> **SUPERSEDED (2026-12-16):** the canonical store is now a nested issues
> repository — see [ISSUES-REPO.md](ISSUES-REPO.md) (epic `bleat-me5n`,
> N0–N4). The section below is kept for history.

**Problem.** A session in a git worktree writes issues into that worktree's own
`.issues/` checkout, dirtying its `git status`; a bleat in another location has
no clean target. **Fix.** ONE canonical store per repo, decoupled from code
worktrees; issue writes go there and never touch the session checkout.

**Principle.** Cross-location sync rides **git itself** (commit/push/pull), NOT
GitHub. GitHub sync (M7 `lo6d`/`zb8g`) is the human↔machine interface; the
canonical store is git's job. Both are already built on the git-aware seam
(`bleat-10jl`/`bleat-npuk`).

### Decision record (all OWNER DECISIONS, 2026-12-06/07)

| # | Decision | Settled |
| --- | --- | --- |
| D1 topology | Central registry `~/.bleat/config.json` mapping `repo-id → {path, remote}` + a dedicated canonical clone at `~/.bleat/stores/<repo-id>/` checked out to `main` (the "portable A" refinement: a raw path pointer breaks when a repo moves; repo-id travels with the repo) | 2026-12-06 |
| D2 discovery | `repo-id` = UUID committed in `.issues/config.json` (works without a remote; chosen over origin-URL). `store.Discover` reads it and looks up the registry; `BLEAT_DIR` stays the explicit override. Facade-first: CLI, MCP, and embedded yaah all inherit it | 2026-12-06 |
| D3 propagation | Git-aware core via the seam: os/exec now (abstract `Git` port), explicit `bleat sync`, non-ff → fetch/rebase/retry. **Implemented** (`bleat-npuk`) | 2026-12-06 |
| D4 concurrency | cq5k in-process mutex + git index-lock serialization + cross-machine non-ff retry. **Implemented** (`bleat-cq5k`) | 2026-12-07 |
| D5 guarantee | Code worktree `git status` stays clean: writes go to canonical, never the session checkout | 2026-12-06 |
| D6 embedding | Facade-first discovery redirect (no CLI-only env hacks); embedded `facade.Discover` inherits it; links epic `gmiv` | 2026-12-06 |
| D-read | `list`/`show`/`ready`/`search`/`stats` MERGE local (dev checkout) + canonical, each issue tagged `local-only` / `canonical-only` (needs sync) / `both` (in sync, or `divergent`). Canonical is write-authoritative so it wins on field conflicts; local is a read-only last-synced snapshot | 2026-12-07 |
| D-write | Writes go ONLY to canonical (single authoritative source), preserving no-dirty. Local visibility comes from D-read, not a second write target. Optional later: refresh local after write (create + auto-pull) as a view refresh, still clean | 2026-12-07 |

### Runtime model

1. **init** (in a git repo, any location): write `.issues/config.json` with
   `prefix` + `repo_id` (UUID); set up the canonical clone at
   `~/.bleat/stores/<repo-id>` (clone origin, checkout `main`); register
   `repo-id → {path, remote}` in `~/.bleat/config.json`; commit + push config.
   Existing stores without `repo_id` stay file-only (no behavior change).
2. **create/update/…**: resolve repo-id → registry → canonical path; write the
   issue file to the canonical clone and commit there (commit-on-write). The
   dev checkout is never written.
3. **read**: merge local + canonical (D-read); provenance shows what needs sync.
4. **sync**: `bleat sync` pushes/pulls from the canonical clone (already built);
   non-ff retries via the seam.

### Envelope note

D-read adds ONE additive, documented field to list/show envelopes (e.g.
`"location":"local"|"canonical"|"both"` + a `"needs_sync"` bool), pinned in
`docs/API.md`. No existing field is removed or re-typed.

### Phased implementation (actionable)

- **P0 — identity plumbing.** Add `repo_id` to `Config` + the central registry
  type/read/write (`~/.bleat/config.json`). No redirect yet; stores without
  `repo_id` keep current behavior. Acceptance: unit tests round-trip the
  registry; `doctor` ignores the new field; no envelope change.
- **P1 — discovery redirect (facade-first).** `store.Discover`/a `Resolve`
  returns the canonical write path when a store is canonical-managed; reads
  merge (D-read) behind the facade so CLI + MCP + embedders inherit it.
  Acceptance: `BLEAT_DIR` still wins; unregistered repo-id falls back to local
  (no crash); MCP and facade use the same resolution.
- **P2 — canonical init.** `bleat init` in a git repo generates `repo_id`,
  clones + registers the canonical store, commits the config locally (no
  push — publishing to origin is `bleat sync --push`).
  Acceptance: fresh repo → canonical clone exists + registry entry; re-init is
  idempotent; non-git dir still file-only.
- **P3 — write redirect + no-dirty tests.** Mutations target canonical; commit
  in the canonical clone. Test: create from location B → location A worktree
  `git status --porcelain` empty; canonical clone has the issue + a commit;
  a second clone pulls and sees it.
- **P4 — workflow guide + opt-in cutover.** `bleat init --canonical` opts a repo
  into canonical mode (the default `bleat init` stays file-only); finalize
  `docs/CANONICAL-STORE.md`. bleat dogfoods canonical mode only after owner
  sign-off, same as the M5 coexistence rule.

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
- M6: native MCP server — `bleat mcp` subcommand, official Go SDK pinned v1.3.0,
  stdio, in-process via the facade; facade extended with the verb-level
  composition (Create/Update/dep achieved-semantics/filter defaults/limits/Where).
- M7: GitHub two-way sync (pull + conflict model) — design-first, `bleat-lo6d`/`bleat-zb8g`.
- M8: canonical store — cross-location writes with no session dirtying
  (repo-id + central registry + canonical clone + write redirect + merged read);
  implemented in P0–P4 above, tracked by `bleat-xjb4` — superseded by the
  nested issues repo (`docs/ISSUES-REPO.md`, `bleat-me5n`).

## Risks

- beads-mcp compatibility details (exact arg shapes, JSON envelopes, exit codes) —
  mitigated by M2 being a real-session gate, not a unit test.
- bd export lossiness — mitigated by exporting from the DB at cutover, not the file.
- Claim races across machines — accepted; git push race is the arbiter, documented.
- Sensitive memories in git — gitignored by default.
- Scope creep toward bidirectional sync — explicitly phase 2.
