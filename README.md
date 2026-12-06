# bleat

A simple, git-native issue tracker: issues ride with the repository as tracked
files under `.issues/` — one deterministic JSON file per issue, no server, no
database. Every derived value (blocked, ready, counts, the reverse dependency
index) is computed at read time.

**Why:** issue tracking should be an AI-native experience, not another service
to run. Issues are integral to the repository they refer to — they belong in
its history, its diffs, and its clones — so there is no compelling reason to
track them separately. bleat eliminates the additional tracking service
entirely: no daemon, no database, no sync protocol beyond git itself.

bleat has its own command surface and its own JSON contract — see
[`docs/API.md`](docs/API.md). It is inspired by `bd` but is not a clone and does not aim for
beads interoperability or parity: it can coexist with beads, and a one-time `bleat import`
of a bd JSONL export is the only migration bridge (input-only). Optional
one-way push sync to GitHub issues.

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
bleat init --prefix=myproj     # create .issues/ in the current repo
bleat create "Fix the flux capacitor" --priority=1 --type=bug
bleat list                     # open + in-progress issues (closed excluded)
bleat ready                    # open issues with no open blockers
bleat update myproj-a1b2 --claim # atomic: assignee + in_progress + started_at
bleat close myproj-a1b2 --reason "shipped in v0.2"
```

`init` writes a tiny tree, and everything under it is just git-tracked text:

```
.issues/
  config.json          # {prefix, track_memories}
  .gitignore           # memories/ ignored unless you opt in
  <id>.json            # one deterministic file per issue (id first)
  memories/<key>.json  # key/value notes (gitignored by default)
```

Because the store is ordinary files, commits, branches, merges, and code
review all work on issues the same way they do on code — no sync step, no
database to corrupt.

## Command tour

| verb | what it does |
|------|--------------|
| `init --prefix <p> [--track-memories]` | create `.issues/` |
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
| `where` | print the store path, prefix, and issue count |
| `import <file.jsonl>` | one-time bd/bleat JSONL import |
| `export [file]` | bleat JSONL to a file or stdout |
| `github push [--dry-run] [--repo o/n]` | mirror issues to GitHub issues |
| `mcp` | native MCP server over stdio (see [`docs/MCP.md`](docs/MCP.md)) |
| `version` | print the version |

Global flags: `--json`, `--actor=<name>`, `--limit`, `BLEAT_DIR` to point at a
store. Exception: `mcp` takes only `--actor` — every other verb flag
(`--json`, `--limit`, …) is a usage error under `mcp` (`--help` still prints
usage, as everywhere). Full flag lists and every output shape live in
[`docs/API.md`](docs/API.md) — it is the authoritative contract.

## GitHub mirror (one-way push)

```sh
GITHUB_TOKEN=ghp_… bleat github push                 # default repo from origin
bleat github push --repo owner/name --dry-run        # preview the exact plan
```

- **The repository is the source of truth.** Push is one-way only; you never
  edit issues on GitHub and pull them back.
- **Idempotent and resume-safe.** Each issue's content hash and sync bookmark
  (`metadata.sync`) ride in the issue file itself, so re-running skips
  unchanged issues and resumes an aborted push where it stopped.
- **Auth** comes from `GITHUB_TOKEN` or `GH_TOKEN`.
- **`--dry-run` previews the exact apply plan** (would create / update / skip /
  comment) and writes nothing — no GitHub writes, no local writes.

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

The design and storage model are in [`docs/DESIGN.md`](docs/DESIGN.md), the
JSON contract in [`docs/API.md`](docs/API.md), and the migration procedure in
[`docs/MIGRATION.md`](docs/MIGRATION.md).
