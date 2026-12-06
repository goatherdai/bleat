# billy spike — findings (bead billy-by6)

A throwaway-but-honest spike proving three bets before M1: file-per-issue storage,
persistence mechanics, and single-write mutations. Stdlib only, no cache.

> **HISTORICAL (see [Pivot](#pivot-bd-surface-removed)).** The bd 1.3.1 JSON/CLI
> compatibility material in this document — every "bd-shape", envelope-quirk and
> exit-code-mirroring fact — describes the spike's ORIGINAL compatibility thesis.
> That thesis was abandoned: billy is now a distinct product with its own contract
> (`docs/API.md`), and the bd surface is gone. Read the compat facts below as HISTORY
> ONLY, never as a description of current billy behaviour.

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
  `dependency_count`, `dependent_count`, `comment_count`; **both `close` and
  `reopen` carry NONE** (verified live: reopen reuses the close presenter, not
  update). Goldens: `testdata/close1.json`, `testdata/reopen.json`. `blocked`
  uses a minimal shape ending in `blocked_by_count` + `blocked_by` (ids only).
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
- `bd list` has **no default limit** despite `bd list --help` claiming
  "default 50": live `bd list` on a 669-issue repo returned 372 (all
  non-closed) rows with no stderr hint. The help text is bd's own dead knob;
  billy matches the LIVE behaviour (no default cap, no truncation hint), with
  `--limit N` honored and `--limit 0` unlimited.
- `bd where --json` shape is `{"database_path","path","prefix","schema_version":1}`
  (alphabetical). billy maps both `path` and `database_path` to the `.issues`
  directory — files ARE the store, so no separate DB file exists.

## M1 wave A (bead billy-1gk)

Landed against the spike:

- **A1 reopen envelope.** reopen emits NO derived counts (verified live: same
  presenter as close). Golden `testdata/reopen.json`.
- **A2 list default limit.** `bd list --help` claims a default of 50, but live
  `bd list` returns every non-closed row with no hint — bd's help is a dead
  knob. billy `list` has no default cap and no truncation hint; `--limit N`
  honored, `--limit 0` unlimited. (`ready`'s default-100 + hint stays: it IS
  live-verified.)
- **A3 where --json.** Emits `{"database_path","path","prefix","schema_version":1}`
  alphabetically; both paths are the `.issues` directory (files are the store).
- **A4 lossless import.** `Issue.Extra map[string]json.RawMessage` captures
  every unmodeled bd field (`due_at`, `defer_until`, `spec_id`, `pinned`,
  `gates`, …) on import and load, re-emitted after the known fields with
  sorted-key order in stored files and exports. `Extra` never leaks into CLI
  envelopes. Metadata keeps `json.Number` fidelity and literal `<>&`. The
  precomputed/derived bd fields (`*_count`, `is_blocked`, `blocked_by*`,
  lease shims) remain stripped, not preserved.
- **A5 update field clearing.** `--assignee= --design= --description=
  --acceptance= --external-ref=` with an explicitly empty value now CLEARS the
  field (presence tracked separately from the empty value). `--title=` empty is
  a hard error (title required). `--notes=` keeps append semantics (documented;
  bd's empty-notes semantics unknown).
- **A6 external_ref position.** VERIFIED live on a closed+started issue capture:
  `external_ref` sits after `close_reason` and before `labels`/counts, which is
  exactly where the wave-A emitter pins it (`testdata/externalref.json`).
- **A7 metadata escaping.** Metadata values are no longer HTML-escaped
  (`<>&` stay literal), matching `jsonStr`; pinned by test.
- **A8 textArg fidelity.** A single positional text operand passes through
  byte-for-byte (MCP path); multiple operands still join with one space.

## M1 wave B (remaining v1 verb surface)

Landed against the spike. Envelopes verified live against bd 1.3.1 except where
flagged ASSUMPTION.

- **B1 `search <query>`.** Case-insensitive substring over TITLE and ID only
  (verified: a word present only in `description` does NOT match). All statuses
  including closed by default; `--status=`, `--label=` (repeatable), `--limit=`.
  Default limit **50 with SILENT truncation** (verified: 50 rows, no stderr hint
  — unlike `ready`). `--json` is the list presenter array (fixed key order,
  second timestamps, derived counts, raw dep records). Empty query exits 1.
- **B2 `remember <text> [--key <key>]`.** Auto key = slugified text (lowercase,
  runs of non-alphanumerics → one `-`, trimmed, ASCII-only, capped at 64 chars).
  `--key` on an existing key updates in place and PRESERVES `created_at`.
  Envelope `{"action","key","schema_version":1,"value"}` where action is
  `remembered` or `updated` (both verified). Storage
  `.issues/memories/<key>.json` = deterministic `{key, value, created_at,
  updated_at}`. `init` writes `.issues/.gitignore` with `memories/` plus
  `.*.tmp`; `--track-memories` / config `track_memories: true` omits the
  memories line.
- **B3 `recall <key>`.** `{"found","key","schema_version":1,"value"}`; exit 0 in
  BOTH cases (verified) with `value:""` when missing.
- **B4 `memories [keyword]`.** Flat map `{"schema_version":1,"<key>":"<value>",…}`
  (verified shape), keys sorted. **ASSUMPTION:** the keyword filters
  case-insensitively on key OR value (bd's exact semantics were not captured).
- **B5 `forget <key>`.** `{"deleted":"true","key","schema_version":1}` — `deleted`
  is the STRING, not a bool (verified bd quirk). **ASSUMPTION:** a missing key
  emits `"deleted":"false"` and exits 0 (unverified).
- **B6 `prime`.** 2-4KB git-native markdown block: truncation notice, workflow
  heading, memories section with remember/memories/recall/forget usage, session
  close protocol (quality gates → git status → handoff; `git push` IS the sync,
  wait for authority), core rules and a command table. No Dolt/sync language.
  **ASSUMPTION/DEFERRED:** no MCP-mode detection in v1 (M2).
- **B7 `doctor`.** bd's `doctor` is unsupported in embedded mode, so this shape
  is **billy-defined** (ASSUMPTION): checks `config`, `issues` (unreadable or
  malformed JSON), `issue_ids` (id ↔ filename), `prefix` (id vs config prefix),
  `dependencies` (dangling targets + duplicate edges — both WARN, because a
  dangling edge is "cannot say" and never gates reads), `memories` (files present
  while not gitignored and `track_memories` unset → WARN) and `unknown_fields`
  (census of preserved `Extra` keys). Envelope
  `{"checks":[{"details","name","status"}],"healthy":<bool>,"schema_version":1}`,
  alphabetical at both levels. Exit **1 only on a `fail`**; warnings pass.
  Doctor reads RAW files, so `Load`'s normalisation cannot hide a duplicate edge.
- **B8** all new verbs registered in the dispatch, keeping the unknown-verb
  rejection ahead of discovery (a typo in an uninitialised tree still reports the
  typo).

**Still deferred**
- `bd list --help`'s dead "default 50" is bd's bug, not ours — re-verify on the
  next bd bump.
- `doctor`'s dependency/dangling classification is billy's own (bd has no golden
  here); revisit if beads-mcp ever needs a specific shape.
- FTS-backed search remains a possible feature upgrade, not a cache.

## M1 fix-round (two-reviewer pass)

Fixes landed with a regression test each (tests fail on the pre-fix code):

- **F1 reserved memory keys.** `validMemoryKey` now rejects `schema_version` —
  a memory under that key made `MemoriesJSON` emit a DUPLICATE JSON key. `key`
  and `value` stay legal: they are legal members of the flat memories map (it
  emits neither), documented here.
- **F2 doctor tracking claim.** The doctor check `tracked` branch now WARNs
  (`track_memories enabled but memories/ is still gitignored`) instead of
  claiming memories are committed when the `.gitignore` line remains. The
  `prime` block and DESIGN.md state the true direction: gitignored by default,
  `track_memories` opts in, and the `memories/` ignore line must also be
  removed by hand.
- **F3 recall traversal (security).** `LoadMemory` now applies `validMemoryKey`
  (invalid key → not-found) exactly like Remember/Forget, so `recall ../evil`
  cannot read sibling/parent files.
- **F4 init idempotency.** `InitWith` PRESERVES existing config values unless a
  flag overrides them: re-init on a `--track-memories` store keeps
  `track_memories:true` and the prefix instead of flipping them back.
- **F5 single verb registry.** `cli.go` has ONE `commands` map driving the
  unknown-verb check, store discovery and dispatch; the duplicated verb list and
  the unreachable trailing unknown-command block are gone. Unknown-verb-before-
  discovery is preserved.
- **F6 `--limit` lower bound.** `search --limit=-1` is now rejected with the
  same `invalid --limit` error as a non-numeric value (previously it silently
  meant "unlimited").
- **F7 forget invalid key.** `Forget` returns an error for an invalid key (like
  `Remember`) instead of `(false,nil)` → `deleted:"false"` exit 0.
- **F8 MemoriesIgnored breadth.** Ignore-line matching now normalises a leading
  `./` or `/` and a trailing `/`, and accepts `memories/**`; negation lines and
  other globs remain a documented limit.
- **F9 prime polish.** Static string writes use `WriteString` (S1039);
  `cmdPrime` dropped its unused params; the truncation line says "re-run
  `billy prime`" (billy has no persisted-output seam).
- **F10 dangling value flag.** A value flag left without a value at argv end
  (e.g. `update <id> --assignee`) now errors `flag --assignee needs a value`
  instead of silently becoming a bool. Pre-existing; new verbs inherit the fix.
- **F11 slug-collision doc.** Distinct texts that slugify to one key overwrite
  each other; an auto-key collision reports `updated`. Documented here.
- **F12 test gaps.** Doctor WARN keeps exit 0; the empty-memories map renders
  `{schema_version:1}` alone; a memories keyword with no match yields an empty
  list; plus the per-fix regressions above.

## Pivot: bd surface removed

Owner decision: **billy is a distinct product.** The bd-shaped CLI and the
beads-MCP compatibility goal are RETIRED; interoperability/integration with
beads is an explicit non-goal. What shipped instead:

- ONE billy-native schema on every verb (`docs/API.md`): alphabetical keys,
  9-digit RFC3339 UTC timestamps, real booleans/numbers, derived fields always
  present (`is_blocked`, `blocked_by`, `dependency_count`, `dependent_count`,
  `comment_count`, `revision`), one stored-edge dependency form, and a single
  view rule (list-shaped verbs omit `comments`; `show` includes them).
- Deleted: `lease_expires_at`/`heartbeat_at` shims, `comments_omitted`,
  `schema_version` envelope fields, the raw-vs-enriched dependency split, the
  per-verb array phase quirks, the flat memories map (now an ARRAY), and the
  reserved-memory-key machinery. Globals `--no-auto-flush`/`--no-auto-import`
  and `BEADS_DIR` are gone (BILLY_DIR only; unknown flags exit 2).
- Exit codes: 0 success, 1 general error, 2 usage/flag error, 3 not initialized
  (`Error: no billy store found`).
- `billy import` STILL accepts a bd JSONL export losslessly (Extra preservation,
  normalization, ID preservation) — but purely as a ONE-TIME migration bridge,
  input-only. `billy export` emits billy's own JSONL (stored fields + preserved
  unknowns; derived recomputed on read).

Everything above this section that claims bd compatibility is retained as
HISTORY of how the storage engine's behaviours were discovered; it no longer
binds the product surface.

## Pivot fix round (API.md-enforcing pass)

After the billy-native rebuild, two reviewers found defects where the code
drifted from `docs/API.md` (the contract). This pass aligns code to the
contract; each fix carries a regression test in `internal/cli/round2_test.go`
or the store package that fails on the pre-fix code.

- **P1 (envelope/store):** `Extra` (migration-preserved unknown fields) is no
  longer emitted in CLI envelopes — it lives ONLY in stored files and
  `export`. `issueKV` stopped appending `extraKV`; `wavea_test.go` now asserts
  envelopes do NOT leak `due_at`/`spec_id`/etc.
- **P2 (import/order):** `revision` (and the already-present `_type`) are in
  `knownIssueKeys`, so an imported precomputed digest/derived key never
  duplicates the derived one in `Extra`. `sortKV` is now `sort.SliceStable`;
  a regression test asserts no envelope ever carries a duplicate member name.
- **P3 (doctor):** dropped the `schema_version` output field, the
  `SchemaVersion` constant/comment, and the stale search-test pin — `doctor`
  is now `{healthy,checks}` only, per API.md.
- **P4:** deleted the dead `T.Sec()` (second-precision bd variant, no callers).
- **P5:** one `commentKV(c, issueID)` builder (envelope `comment`/`comments`
  and stored files share it; `issue_id` is envelope-only) and one dep-edge
  builder (`depEdgeKV`); removed the duplicate `storedDepKV` and the inline
  comment builder. Adding a field is now a one-place edit.
- **P6:** corrected the stale "lease shims" comment on `Claim` (re-claim
  restarts the in-progress clock); removed the stale `schema_version` entry
  from the traversal-rejected key list; added a test that no bd-computed key
  reaches `Extra`.
- **P7 (CLI):** `export` honors the positional path, then `--output`, then
  stdout (the operand was previously discarded).
- **P8:** `dep add/remove` report the ACHIEVED action (`added`/`removed`/
  `unchanged`; duplicate add / absent remove = unchanged, exit 0), `dep add`
  refuses a nonexistent target (exit 1), and `dep remove` normalizes the type
  BEFORE removal.
- **P9:** one shared `--limit` parser: non-numeric or negative → exit 2 on
  every verb; `0` = unlimited; defaults ready 100 (+stderr hint), search 50
  (silent), list none.
- **P10:** `--dir` is init-only; any other verb rejects it (exit 2).
- **P11:** `update` and `create` validate `--status` (open|in_progress|closed)
  and `--priority` (0-4); invalid → exit 2.
- **P12:** table-driven contract coverage for the API.md verb rows (dep
  remove, comments, prime bd-free wording, doctor healthy + exit-1-on-fail,
  import path-required + `{imported,skipped}`, export's three routes,
  memories timestamps, where.prefix, empty-argv→2, `--` terminator,
  dangling-value-flag→2, BILLY_DIR discovery, claim-of-closed refusal, ready
  100+hint+`--limit 0`, search silent-50, one-schema parity across every
  issue-returning verb, and 9-digit precision on every timestamp field).
- **P13:** `--help` works with a positional (`billy show --help` → help,
  exit 0); `--estimate=abc` → exit 2; `import` with no path → exit 2 (no
  silent stdin); dropped the undocumented `P`/`p` prefix strip in
  `parseIntFlag`.
