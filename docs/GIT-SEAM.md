# Git seam — interface contract and semantics record

**Issues:** `bleat-10jl` (foundational epic), `bleat-jmsc` (this design record),
`bleat-4xuo` (canonical-store topology), `bleat-cq5k` (concurrency), `bleat-gmiv` (embedding).

**Status:** design record. Validated by the throwaway prototype spike `bleat-22n5`
(os/exec adapter + local bare remotes, 6/6 tests pass; full findings in its issue
comment and in `.scratch/git-seam-spike/REPORT.md` in the prototype worktree).
No production code changes are implied by this document.

## Principles

1. **bleat is git-native**: the CLI drives git for storage/sync (clone canonical store,
   commit-on-write, push/pull sync), not as an external chore left to the user.
2. **One port, swappable adapters**: callers depend on a `Git` interface limited to the
   common subset that native git and a future embedded backend can both honor. No
   `*exec.ExitError`, go-git error, or porcelain output escapes the adapter.
3. **Facade stays stdlib-only**: `os/exec` is stdlib, so `github.com/goatherdai/bleat`
   inherits no third-party dep. A future go-git adapter is isolated in its own module
   and wired at the edge (CLI main / facade constructor).
4. **`internal/store` stays git-free**: file-per-issue atomic writes (`os.Rename`) remain
   the primitive, testable without git. Git orchestration is a layer ABOVE the store:

```
cmd/bleat ─▶ internal/cli ─▶ [git orchestration] ─▶ internal/store (files only)
                  │                    ▲
                  └──▶ bleat facade ───┘ ◀── internal/mcp / external embedder
                                  Git port + ExecGit adapter wired at the edge
```

## Part I — interface contract

```go
// Git is the backend-neutral port. Adapters: ExecGit (os/exec) now; go-git later.
type Git interface {
    Init(dir string, bare bool, branch string) error
    Clone(url, dir string) error
    CommitAll(dir, message string, author Author) (sha string, err error)
    CommitPaths(dir string, paths []string, message string, author Author) (sha string, err error)
    Push(dir, remote, branch string) error
    Fetch(dir, remote string) error
    PullRebase(dir, remote, branch string, author Author) error
    AbortRebase(dir string) error
    Status(dir string) (Status, error)
    RevParse(dir, ref string) (string, error)
    CurrentBranch(dir string) (string, error) // KindDetachedHead when detached
}

type Author struct{ Name, Email string }

type Status struct {
    Clean       bool     // no porcelain entries at all (tracked or untracked)
    Entries     []string // raw porcelain v1 lines ("XY path")
    Branch      string   // empty when detached
    Detached    bool
    HasUpstream bool
    Ahead, Behind int    // last-known remote-tracking refs; Fetch first for fresh values
}
```

Contract details:

- `CommitAll` stages everything and commits; `CommitPaths` stages ONLY the given paths
  (relative to `dir`) and commits. Both return the new HEAD sha, or `("", nil)` when
  nothing changed (idempotent). The no-op message is on **stdout**, so the adapter must
  inspect both streams. Issue writes use `CommitPaths` scoped to `.issues/`; `CommitAll`
  stays for full-repo operations. Both are in the common subset (a go-git adapter can
  stage explicit paths).
- `Status` does NOT fetch. `Ahead`/`Behind` are undefined without an upstream, and stale
  until `Fetch`. Use `git status --porcelain=v1 -z` and `core.quotepath=false` in the
  implementation; do not parse human-readable status.
- `CurrentBranch` on a detached HEAD returns a neutral `KindDetachedHead`. The exec
  adapter detects `symbolic-ref --short -q HEAD` exiting 1 with empty stderr (after a
  successful status established repo-ness).
- Identity is **per-call** via `git -c user.name=… -c user.email=…`; the adapter never
  reads ambient config implicitly. At the edge, `LoadAuthor(dir)` reads `user.name` /
  `user.email` from git config and returns `ErrNoIdentity` if either is unset.
- `AbortRebase` is part of the port: it is required for lossless conflict recovery.
- Deliberately OUT of the port: linked-worktree management, interactive rebase, auth
  dialogs, other native-only features. Config/remote read is not yet validated by the
  spike; add it only if the common subset holds for both backends.

### Neutral error contract

```go
type Kind string // NotARepo | NoRemote | Conflict | Dirty | DetachedHead |
                 // AuthFailed | Network | NonFastForward | Unknown

type Error struct {
    Kind     Kind
    Op       string // subcommand for attribution ("push", "pull", ...)
    ExitCode int
    Stderr   string // verbatim for diagnostics
    Stdout   string // verbatim; git's no-op message lives here
}
```

- `*Error` is the ONLY error type returned for git failures; no backend-specific type leaks.
- Git exit codes are useless for classification (1 for almost everything), so mapping is
  message-pattern driven. Ordering and anchoring matter: check **non-fast-forward** markers
  (`fetch first`, `[rejected]`, `non-fast-forward`) BEFORE generic conflict markers; match
  git's uppercase `CONFLICT`, `could not apply`, `automatic merge failed`, `fix conflicts`.
  A lowercase substring match on "conflict" false-positived on a remote URL containing a
  test name with that word.
- `NoRemote` buckets both a bad remote name and a missing local path — git emits the same
  message family; this ambiguity is irreducible locally. An empty push destination emits
  `fatal: bad repository ''`, a different family that must also map to `NoRemote`.
- `AuthFailed`/`Network` patterns are documented from git's known messages but are NOT
  verified offline; treat as provisional until live tests exist.
- Pin golden stderr fixtures across supported git versions; classification is the
  brittle part of the seam.

### Policy layer (NOT in the port)

`PushWithRetry(g Git, dir, remote, branch string, author Author) (sha string, err error)`:
push → on `NonFastForward`: fetch → pull --rebase → push; on `Conflict`: abort the rebase
and return `KindConflict`, leaving the caller's clone exactly as it was (HEAD, clean tree,
content intact — proven). A third writer racing the second push is surfaced to the caller
for another retry. Continue/skip resolution is not part of the automated policy.

## Part II — semantics decision record

| Topic | Decision | Source / status |
| --- | --- | --- |
| Backend now | Native git via `os/exec` (`ExecGit`), stdlib-only facade | OWNER, `bleat-4xuo` 23:37 |
| Future backend | go-git behind the same port, isolated in its own module; swap is an edge-level constructor change; defer until embedding (`gmiv`) justifies the dep tree | OWNER evaluation + spike feasibility |
| Layering | `internal/store` file-only; git orchestration layer above; CLI + facade git-aware; adapter wired at edge | OWNER, `bleat-10jl` |
| Write target | Canonical clone at `~/.bleat/stores/<repo-id>` (repo-id UUID in `.issues/config.json`), registered in `~/.bleat/config.json`; dev worktree stays clean | OWNER, `bleat-4xuo` 23:24; spike proved no-dirty |
| Who manages canonical clone | bleat itself (init/set up, commit, push/pull), not the user | OWNER, `bleat-4xuo` 23:30 |
| Commit granularity | **Commit-per-mutation** (an issue IS a commit); stage ONLY `.issues/` via `CommitPaths` so unrelated files in the canonical clone can never be swept in. `CommitAll` (add -A) remains for full-repo ops. Batched commits deferred. | OWNER DECISION 2026-12-07 (question 1); supersedes the spike's `add -A` default for issue writes |
| Propagation | Commit locally on write; push/pull via explicit `bleat sync`; auto-push later. **`bleat sync [--push\|--pull\|--all] [--remote=<name>] [--dry-run]`** is a NEW verb with a documented JSON envelope carrying neutral error kinds; direction is explicit (no implicit push+pull default). Existing verb envelopes unchanged. | OWNER DECISION 2026-12-07 (question 3); envelope to be pinned in `docs/API.md` by `bleat-npuk` |
| Failure handling | Neutral `Kind`s to CLI/facade; non-ff retry in the policy layer; conflicts surfaced after lossless abort. `AuthFailed`/`Network` stay PROVISIONAL: pin golden stderr fixtures in unit tests now; live-remote validation is a filed follow-up before these kinds become actionable CLI errors. | Spike-proven except auth/network; OWNER DECISION 2026-12-07 (question 4) |
| Concurrency | Per-file atomic writes + in-process mutex (`bleat-cq5k`) + git index-lock serialization for same-clone writers + cross-machine non-ff retry. **cq5k is done FIRST**, before `npuk` and `xjb4`. | OWNER DECISION 2026-12-07 (question 2); unblocks embedding (`gmiv`) and multi-writer canonical use |
| Conflict UI | Abort-and-report for v1; continue/skip resolution is follow-on work | Agent recommendation |
| Author identity | `LoadAuthor(dir)` reads git config `user.name`/`user.email` at the edge and passes them per-call; missing identity is `ErrNoIdentity` with a clear configure message — no invented identity, no ambient dependence inside the adapter | OWNER DECISION 2026-12-07 (question 5) |
| Test strategy | Fake `Git` for unit tests + real local-git integration tests (bare remote + clones, `file://` URLs); golden stderr fixtures for classification | Spike test suite is the template |

### Decision status

All five owner questions were settled on 2026-12-07 (commit granularity, cq5k sequencing,
sync surface, auth/network validation, author identity). No open design questions remain.
The only deferred item is live auth/network validation, filed as `bleat-bkc7`.

## Acceptance trace (spike evidence)

`bleat-22n5` tests, all passing on the host, back each contract claim: adapter ops and
no-op commit (`TestExecGitOps`), neutral error mapping (`TestNeutralErrorMapping`),
canonical no-dirty flow (`TestCanonicalFlow`), concurrent no-loss retry
(`TestConcurrentWritersNoLoss`), conflict abort no-loss (`TestConflictAbortNoLoss`),
empty-clone pull (`TestEmptyClonePullGotcha`). Implementation acceptance belongs to the
children of `bleat-10jl`, not to this document.
