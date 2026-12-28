# bleat

A simple, git-native issue tracker: issues are one deterministic JSON file
per issue inside a git repository of their own — no server, no database.
Every derived value (blocked, ready, counts, the reverse dependency index)
is computed at read time.

In a git repo, bleat runs the **nested issues repo** layout: the code repo
commits a one-line pointer (`.issues.json`) naming a separate issues
repository, and `.issues/` is a checkout of it — issue history is its own
git history, its own remote, its own diffs, and the code repo's log stays
code. Outside git, the same store is just plain files (file-only mode).

**Why:** issue tracking should be an AI-native experience, not another
service to run. Issues are integral to the repository they refer to, so
they belong in git — just not in the code's history. bleat eliminates the
tracking service entirely: no daemon, no database, and sync IS git
(`bleat sync` pushes and pulls the issues repository).

bleat has its own command surface and its own JSON contract — see
[`docs/API.md`](docs/API.md). It is inspired by `bd` but is not a clone and does not aim for
beads interoperability or parity: it can coexist with beads, and a one-time `bleat import`
of a bd JSONL export is the only migration bridge (input-only). Optional
two-way GitHub sync (push a mirror, pull GitHub edits back).

## Install

```sh
# One-liner: downloads the latest release binary for your OS/arch.
curl -fsSL https://raw.githubusercontent.com/goatherdai/bleat/main/install.sh | sh

# Or build from source (Go 1.24+):
go install github.com/goatherdai/bleat/cmd/bleat@latest
```

Prebuilt binaries for linux/darwin/windows (amd64/arm64) are also attached to
each [release](https://github.com/goatherdai/bleat/releases) as
`bleat-<os>-<arch>[.exe]`, plus a `checksums.txt`. The Windows installer is
[`install.ps1`](install.ps1).

## Quickstart

```sh
# git-native: one issues repository per code repo
git init myproj && cd myproj
git remote add origin git@github.com:you/myproj.git
gh repo create you/myproj-issues --private      # the issues repo (once)
bleat init --remote=https://github.com/you/myproj-issues.git --prefix=myproj

# plain files, no git needed
bleat init --prefix=myproj
```

```sh
bleat create "Fix the flux capacitor" --priority=1 --type=bug
bleat list                     # open + in-progress issues (closed excluded)
bleat ready                    # open issues with no open blockers
bleat update myproj-a1b2 --claim # atomic: assignee + in_progress + started_at
bleat close myproj-a1b2 --reason "shipped in v0.2"
bleat sync --push              # publish the issues repo (git push publishes code)
```

`init --remote` writes the pointer and materializes the checkout:

```
myproj/                    # the CODE repo
  .issues.json             # committed pointer: {"remote": "<issues repo url>"}
  .gitignore               # .issues/ is ignored here
  .issues/                 # checkout OF THE ISSUES REPO (not code-tracked)
    config.json            # {prefix, track_memories}
    README.md              # generated: what this repo is, how to sync
    <id>.json              # one deterministic file per issue (id first)
    memories/<key>.json    # key/value notes (gitignored by default)
```

The checkout's git dir lives at `~/.bleat/stores/<hash>/git`, so it survives
`git clean -fdx` and fresh clones — `bleat init` (or any `bleat sync`)
restores `.issues/` from the pointer's remote in one step. Every mutation
commits inside the issues repo (one commit per mutation, on `main`); issue
state is branch-independent — a write from any linked worktree or feature
branch is immediately the single shared state.

## Command tour

## Command tour

| verb | what it does |
|------|--------------|
| `init --prefix <p> [--remote <url>]` | create the store; `--remote` = the nested issues repo |
| `sync --push\|--pull\|--all [--dry-run]` | publish/update the issues repo (never the code repo) |
| `create <title> [flags]` | new issue |
| `show <id>...` | read issues (with comments) |
| `list` / `ready` / `blocked` | query issues (`ready` = open, unblocked) |
| `update <id> [--claim]` | modify an issue; `--claim` is one atomic write |
| `close` / `reopen <id>...` | state changes |
| `dep add\|remove\|list <id> [<other>]` | dependency edges (only `blocks` gates readiness) |
| `comment` / `comments <id>` | structured comments |
| `note <id> <text>` | append free-form notes |
| `search <q> [--status --label]` | title + id substring search |
| `stats` | counts summary |
| `remember` / `recall` / `memories` / `forget` | key/value memory store |
| `prime` | print the git-native workflow block |
| `doctor` | health check (exit 1 on fail) |
| `where` | store path, prefix, issue count, and mode (`nested`/`legacy`/`file-only`) |
| `import <file.jsonl>` | one-time bd/bleat JSONL import |
| `export [file]` | bleat JSONL to a file or stdout |
| `github push [--dry-run] [--repo o/n]` | mirror issues to GitHub issues |
| `github pull [--dry-run] [--repo o/n]` | reconcile GitHub edits back into bleat (two-way sync) |
| `mcp` | native MCP server over stdio (see [`docs/MCP.md`](docs/MCP.md)) |
| `version` | print the version |

Global flags: `--json`, `--actor=<name>`, `--limit`, `BLEAT_DIR` to point at a
store; `--json --summary` emits lean list envelopes. Run `bleat help <verb>`
or `<verb> --help` for that verb's flags. Exception: `mcp` takes only
`--actor` — every other verb flag (`--json`, `--limit`, …) is a usage error
under `mcp` (`--help` still prints usage, as everywhere). Full flag lists and
every output shape live in [`docs/API.md`](docs/API.md) — it is the
authoritative contract.

## GitHub sync (push + pull)

```sh
GITHUB_TOKEN=ghp_… bleat github push                 # mirror every issue to GitHub
bleat github push --repo owner/name --dry-run        # preview the exact plan
bleat github pull                                    # reconcile GitHub edits back
bleat github pull --dry-run                          # preview merges, adoptions, conflicts
```

- **Push mirrors bleat to GitHub; pull reconciles GitHub back into bleat.**
  Pull runs a field-level 3-way merge against the last-pushed snapshot
  (`metadata.sync.base`): a field changed on one side wins, identical changes
  converge, and a field changed differently on both sides is reported as a
  per-field conflict — apply is ATOMIC: any conflict writes nothing and
  exits 1 with the conflicts array; resolve and re-run.
- **GitHub-only issues are adopted** as new bleat issues (remote title, body
  sections, labels, first assignee, timestamps and author preserved); comments
  written on GitHub become bleat comments once (deduped by the sync bookmark).
  Locked or deleted/transferred remotes are skipped with warnings.
- **Idempotent and resume-safe.** Each issue's content hash and sync bookmark
  (`metadata.sync`) ride in the issue file itself, so re-running skips
  unchanged issues, pull twice is a no-op, and an aborted run resumes where
  it stopped.
- **Auth** comes from `GITHUB_TOKEN` or `GH_TOKEN`.
- **`--dry-run` previews the exact apply plan** (would create / update / skip /
  comment, plus any conflicts) and writes nothing — no GitHub writes, no
  local writes.

## MCP server

`bleat mcp` serves the tracker over stdio as a native MCP server — the same
binary, no wrapper process. Every tool returns the exact JSON envelope the
CLI prints. Point any MCP client at it:

```yaml
# example: yaah mcp_servers config
mcp_servers:
  bleat:
    command: bleat
    args: ["mcp"]
    transport: stdio
```

21 tools cover the tracker surface (create/show/list/ready/blocked/update/
claim/close/reopen/dep/comment/comments/note/stats/search/remember/recall/
memories/forget/doctor/where). Tool reference, limits and the SDK pin live in
[`docs/MCP.md`](docs/MCP.md).

## Migrating from bd

Migration is a one-time bridge; after it, bleat's own format is the only
interchange format.

```sh
bd export --all -o bd-all.jsonl   # FULL export at cutover (not the lossy passive file)
bleat import bd-all.jsonl --dry-run   # review the census first
bleat import bd-all.jsonl
bleat doctor
```

The `.beads/` tree is left in place as read-only history; `bd` and `bleat`
install side by side against different stores, so a repo can run both during a
cutover. See [`docs/MIGRATION.md`](docs/MIGRATION.md) for the full procedure.

## Development

```sh
go build ./...
go vet ./...
gofmt -l .            # must print nothing
go test ./...
```

The nested issues-repo design is [`docs/ISSUES-REPO.md`](docs/ISSUES-REPO.md)
(the record: topology, discovery, sync semantics, migration), the seam contract
in [`docs/GIT-SEAM.md`](docs/GIT-SEAM.md), the JSON contract in
[`docs/API.md`](docs/API.md), and the bd migration procedure in
[`docs/MIGRATION.md`](docs/MIGRATION.md).
