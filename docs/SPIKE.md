# billy spike — findings (bead billy-by6)

A throwaway-but-honest spike proving three bets before M1: file-per-issue storage,
bd 1.3.1 JSON/CLI compatibility, and single-write mutations. Stdlib only, no cache.

## What exists

- `cmd/billy` — verb dispatch (`init create show list ready blocked update close
  reopen dep comment comments note stats import export where version`).
- `internal/store` — issue model, deterministic JSON, atomic writes, IDs, derived
  state (reverse dep index, counts, blocked/ready), JSONL import/export.
- `internal/cli` — bd-shaped flag parsing + the per-verb JSON envelopes.
- Tests: golden-envelope lifecycle (`internal/cli/testdata`), store invariants,
  import/export round-trip, and a 664-issue latency probe.

## Compat facts learned (captured from bd 1.3.1)

- **argv shape.** beads-mcp runs `[billy, verb, flags…, --actor=<n>,
  --no-auto-flush, --no-auto-import, --json, --, operands…]`. The bare `--`
  terminator before operands and the two no-op globals are load-bearing: every
  verb accepts them, and `--flag=value` is the only form MCP emits (bare
  `--flag value` also works).
- **Envelope asymmetry.** `create` and `comment` return a **single object** with
  **alphabetical** keys, **nanosecond** timestamps and `schema_version:1`.
  `show/list/ready/update/close/reopen/blocked/dep list/comments` return
  **arrays** with a fixed **non-alphabetical** key order and **second**
  timestamps. Tests assert key ORDER (a stream-order JSON walk), not just the
  key set.
- **Derived counts are phase-dependent.** `show/list/ready/update` carry
  `dependency_count`, `dependent_count`, `comment_count`; `close` carries NONE
  (verified against the live golden); `blocked` uses a minimal shape ending in
  `blocked_by_count` + `blocked_by` (ids only). We emit counts on `reopen`
  (bd's reopen reuses the update presenter) — unverified, flagged for M2.
- **show ≠ list.** `show` enriches each dependency into a full nested issue
  object ending in `dependency_type`, appends `revision` (here: FNV-64 of the
  stored file bytes, rendered as a signed int64 string) and
  `comments_omitted:true` when comments exist. `list`/`ready` emit RAW edge
  records `{issue_id,depends_on_id,type,created_at,created_by,metadata:"{}"}`.
  MCP's `_sanitize_issue_deps` strips them, so the raw form is safe.
- **ready excludes in_progress.** Verified end-to-end: after claiming the
  blocked issue and closing its blocker, `ready` returns `[]` — not the claimed
  issue. `blocked` = OPEN issues with ≥1 non-closed blocker. A closed blocker
  does not block.
- **Claim lease shims.** `update --claim` output carries `lease_expires_at`
  (= started_at + 5 min) and `heartbeat_at` (= started_at) purely for envelope
  compat. billy v1 has **no** lease/heartbeat semantics; the fields are
  emitted, never read, never stored.
- **Uninitialized contract.** exit **1**, empty stdout, stderr
  `Error: no beads database found` + hint. Exit 3 is the `bd hooks run` contract
  only; the design doc's earlier "exit 3 = not initialized" was wrong.
- **Version gate.** MCP parses the first semver out of `billy version` and
  requires ≥ 0.9.0; we print `bd version 1.3.1-billy.0 (spike)`, which declares
  the compat level rather than pretending to be billy 0.1.
- **`dep add` prints nothing** on stdout (MCP reads only the exit code).
  `note` prints exactly `✓ Note added to <id> — <title>`.
- **stats** summary keys are alphabetical and fixed; `average_lead_time_hours`
  and the deferred/pinned/epic counters are 0 in the spike.

## Decisions taken

- **Storage.** `.issues/<id>.json`, pretty 2-space JSON, fixed key order, empty
  fields omitted, newline terminated — so a file diff in git shows one changed
  line per changed field. Dependencies are stored ONCE on the dependent as
  `{depends_on_id, type, created_at, created_by}`; `issue_id`/`metadata` exist
  only in the envelope. The reverse index is derived at read time.
- **No cache.** Full scan on every read (see numbers below).
- **Discovery.** `BILLY_DIR` → `BEADS_DIR` (both name the `.issues` directory
  directly) → walk up from cwd. Files are truth.
- **IDs.** `<prefix>-<4 base36 chars>`, collision-checked against existing files
  with retry (`Store.SuffixGen` is the test seam). `--id` overrides so import
  and migration keep ids verbatim.
- **Writes.** temp file + fsync + rename in the same directory. Claim = assignee
  + status + started_at in ONE write (`Store.Claim`, pinned by a write counter).
- **Vocabularies.** Import folds `relates-to→related` and
  `parent-child→parent`, maps `blocked-by/depends-on/""` to `blocks`, and drops
  `priority::*`/`type::*` labels that duplicate fields. Legacy label text is
  otherwise preserved.
- **Dangling dependency never blocks.** An edge to a missing issue is recorded
  but not counted as a blocker: "cannot say" must not deadlock work.
- **Import drops precomputed state** because the decoder ignores unknown keys:
  `is_blocked`, `dependency_count`, `dependent_count`, `comment_count`,
  `blocked_by*`, and the lease shims.

## Latency (the cache decision)

664 synthetic issues, 2569 KiB total (3.87 KiB average — the real export is
2.7 KiB average, so this is a conservative store), cold full scan per call:

```
cold full-scan list:  median 19.87ms (min 19.08ms, max 25.48ms)
cold full-scan ready: median 20.94ms (min 19.69ms, max 22.24ms)
BenchmarkFullScanList-16   20   25,981,902 ns/op
BenchmarkFullScanReady-16  20   19,934,737 ns/op
```

**Recommendation: no SQLite cache in M1.** ~20 ms per read at full scale, on a
cold page cache, for the two hottest verbs, and `ready` is no more expensive
than `list`. A cache would need invalidation, a `doctor` consistency check and a
second source of truth to save ~20 ms on a command a human or agent runs a few
times a minute. Revisit only if the store grows past ~5k issues or if search/FTS
lands (FTS is a feature, not a cache).

## M1 must add

- `prime`, `doctor`, `search` (FTS5 is the only justified dependency), memories
  (`remember`/`recall`, gitignored by default), and `github push`.
- MCP end-to-end gate (M2): run the real `beads-mcp` server against the binary
  and exercise the 15 non-admin tools; verify the unverified `reopen` counts.
- Richer filter/sort surface (`--sort=hybrid` weighting, `--limit` applied after
  sort) and label normalization beyond state-label stripping.
- Concurrency: two worktrees editing different issues (must merge cleanly) and
  the same issue (must be a real 3-way conflict) — the file-per-issue bet is
  argued here, not yet demonstrated.

## Fix round (reviewer defects)

A second review pass fixed store and CLI defects. Summary:

**Store (`internal/store`)**
- **Blockers only for `blocks` edges (S1).** `Index.Blockers` previously treated
  *every* non-closed dependency as a blocker. Now only `blocks` edges gate
  readiness; `related`/`parent`/`discovered-from`/`duplicates` do not, and
  self-edges are ignored. On the real 666-issue yaah export this reconciles
  billy with live bd: bd reports blocked=13 / ready=353, whereas the old
  all-edges logic reported blocked=297 / ready=67 (450 parent-child edges were
  falsely blocking).
- **Durable atomic writes (S2).** `Save` and `writeConfig` now share one
  `writeFileAtomic` helper: unique `os.CreateTemp` temp (no fixed `.tmp` name,
  so two racing inits cannot clobber), `fsync` the file **and the directory**
  after `rename`.
- **ID allocation (S3).** `NewID` reserves the id atomically with
  `O_CREATE|O_EXCL` (retrying on `EEXIST`), closing the check-then-write TOCTOU.
- **Metadata precision (S4).** `Meta` decodes with `json.Decoder.UseNumber()`
  so large numbers re-emit verbatim (`json.Number`) instead of as lossy float64.
- **Cheap cleanups (S5).** Removed unused `jsonI64`; `randomBase36` reject-samples
  bytes ≥ 252 to remove modulo bias; `Normalize` collapses duplicate
  (target+type) edges so counts do not inflate; `LoadAll` skips a file that
  vanishes between `ReadDir` and `Load` (transient `ErrNotFound`).

**CLI (`internal/cli`, plus `store/envelope.go`)**
- **C1** `ready` now routes through the same List path as `list` (honours
  `--sort`/`--limit`), restricted to the ready set.
- **C2** a flags-only argv (e.g. `billy --json`) no longer panics: it prints
  usage to stderr and exits 1 (`--help`/`--version` still succeed).
- **C3** `create --deps` validates every target before any write (dangling edges
  error) and rolls back the new file if a reverse-edge write fails — create is
  all-or-nothing.
- **C4** `compat_test` `normValue` now distinguishes `TS_NANO` from `TS_SEC`, and
  `CommentJSON` emits **second** precision (bd's `comment --json` golden is
  second precision; the emitter was nanosecond). Precision pins added for
  comment/close/claim/show/update.
- **C5** `list` with no `--status` now excludes closed issues (bd default);
  `--status=closed` still selects them.
- **C6** an invalid `--priority` on `list`/`ready` now errors (exit 1) instead of
  returning unfiltered results.
- **C7** `update --claim` uses `store.Claim` as the single path; it refuses a
  closed issue (exit 1) and derives the lease/heartbeat shims from NOW (the
  claim refreshes `started_at`).
- **C8** an unknown verb is rejected *before* discovery, so a typo in an
  uninitialised tree reports the typo, not "no beads database found".
- **C9** removed dead `TrimID`; `Index.LeadTime` deleted rather than leaving a
  dead knob behind a hardcoded `average_lead_time_hours:0`; dropped unused
  `format`/`message` value-flag entries; fixed the mislabelled `list[0]` shape
  assertion; pinned `comments_omitted`'s position via the stream-order `shape()`
  walk; `list`/`ready`/`show` now reuse `render.go`'s `printIssueLine`.

**Newly verified bd facts**
- `bd ready` **defaults to a limit of 100** and, when truncated, prints to
  **stderr** exactly:
  `Showing 100 of 353 ready issues. Use --limit 0 for all, or --limit N to raise the cap.`
  (numbers dynamic; `--limit 0` = unlimited). billy now matches.
- `bd list` with no `--status` **excludes closed** issues.

**Deferred (filed as billy-1gk for M1)**
- Lossless-import capture of unmodeled bd fields (`Extra`).
- `update` field-clearing (setting a field explicitly empty).
- `textArg` multi-operand spacing.
- An `external_ref` golden fixture pinned between `close_reason` and `labels`
  (position per the current array emitter) — unverified against bd.
