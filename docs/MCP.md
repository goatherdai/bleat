# bleat MCP server (`bleat mcp`)

bleat ships a native MCP server as a subcommand of the SAME binary — no
Python wrapper, no second process to install. It replaces the retired
beads-mcp path (a FastMCP server shelling out to `bd … --json`): the server
runs IN-PROCESS against the public facade (`github.com/goatherdai/bleat`),
and every tool returns the exact deterministic envelope JSON the CLI prints
(`docs/API.md`), byte for byte.

```sh
bleat mcp            # speaks MCP over stdin/stdout; runs until stdin closes
```

- **Transport:** stdio (newline-delimited JSON-RPC). Stdout is the protocol
  channel — nothing else prints to it in mcp mode; diagnostics go to stderr.
- **Shutdown:** exit is 0 on stdin EOF or cancellation; on an abrupt stdin
  close the SDK retires in-flight requests, so responses to buffered-but-
  unprocessed calls may be dropped — a clean client shutdown keeps stdin
  open until responses arrive.
- **Flags:** none beyond the global `--actor=<name>` (the default actor for
  mutating tools). Any other flag is a usage error (exit 2).
- **Store discovery:** per tool call, honoring `BLEAT_DIR` and walking up
  from the working directory. The server starts fine without a store; tools
  report the not-initialized error until `bleat init` has run.
- **Concurrency:** all tool calls are serialized with one mutex (the file
  store's read-modify-write operations must not interleave).
- **Errors:** tool errors (`isError: true`) carry the CLI's message wording
  with these NAMED adaptations (everything else matches the CLI verbatim —
  `issue not found: <id>`, `comment needs text`, …):
  - `invalid estimate value %q` / `invalid limit value %q` — the CLI's
    `--estimate` / `--limit` flag spelling dropped; `%q` quoting kept.
  - `invalid status value %q` — the CLI says `invalid --status %q`: the flag
    spelling is dropped AND the word `value` added, matching the
    estimate/limit shape.
  - not-initialized — the CLI prints TWO stderr lines (`Error: no bleat
    store found` + `Hint: …`); the tool error merges them into one sentence:
    `no bleat store found; run 'bleat init' to create .issues/, or set
    BLEAT_DIR to point at it`. The hint text has ONE home,
    `bleat.NotInitializedHint`, shared by both surfaces (drift-pinned by
    tests).
  - `claim needs an issue id` — claim is an MCP-only verb; the CLI's
    equivalent message is update's `update needs an issue id`.

  A bad call never crashes the server. Unknown input fields ARE rejected
  before the handler: the SDK schema-validates arguments (jsonschema-go
  infers `additionalProperties: false` for the input structs;
  `mcp/server.go`'s toolForErr → applySchema → Validate) and returns a
  JSON-RPC invalid-params error — the session survives (pinned by
  TestUnknownInputFieldRejectedSessionSurvives).

## SDK pin

The server uses the official Go SDK,
`github.com/modelcontextprotocol/go-sdk`, **pinned v1.3.0**. Its `go 1.23`
floor fits bleat's `go 1.24` directive; v1.4+ raises the Go floor beyond what
bleat targets today. Upgrade path: bump the Go directive first, then
`go get github.com/modelcontextprotocol/go-sdk@<new>` and re-run the parity
tests in `internal/mcp` — they pin the envelope bytes, so an SDK change that
alters tool framing fails loudly. The SDK is the module's ONLY third-party
dependency subtree; the facade itself stays stdlib-only, so library
consumers of `github.com/goatherdai/bleat` inherit no SDK code.

## Configuring a client (yaah example)

```yaml
mcp_servers:
  bleat:
    command: bleat
    args: ["mcp"]
    transport: stdio
```

Any MCP client that launches a stdio subprocess works the same way:
command `bleat`, args `["mcp"]`.

## Tool reference

21 tools. Input fields are snake_case mirrors of the CLI flag vocabulary;
every input is optional at the schema level so policy validation produces
the CLI-adapted messages (see Errors) as tool errors. Outputs are the CLI
`--json` envelopes
verbatim (see `docs/API.md` for the pinned shapes); the only omission rule
is the CLI's view rule: list-shaped results omit `comments`, object results
include them.

| tool | inputs | output envelope |
|---|---|---|
| `create` | `title` (required), `description`, `design`, `acceptance_criteria`, `id`, `issue_type`, `priority` (0-4, default 2), `assignee`, `owner`, `external_ref`, `labels[]`, `deps[]` (`id` or `type:id`; `blocks:` reverses the edge onto the target), `estimated_minutes`, `actor` | issue object |
| `show` | `ids[]` (comma-split like CLI operands) | array of issue objects (with comments) |
| `list` | filter vocabulary below | array (comments omitted); NO default limit |
| `ready` | filter vocabulary below | array; open + unblocked; **default limit 100** |
| `blocked` | — | array; open issues with open blockers |
| `update` | `id` (required), `status` (present-empty is a NO-OP, CLI parity), `priority`, `title` (present-empty refused), `description`, `design`, `acceptance_criteria`, `assignee`, `external_ref` (present-empty clears), `notes` (appends), `claim`, `actor` | issue object |
| `claim` | `id` (required), `actor` | issue object; atomic assignee + in_progress + started_at; refuses closed |
| `close` | `ids[]`, `reason` (default `Closed`) | array of issue objects |
| `reopen` | `ids[]` | array of issue objects |
| `dep` | `action` (`add`\|`remove`\|`list`), `id`, `depends_on_id` (add/remove), `type` (default blocks; legacy spellings normalized; closed vocabulary blocks/related/parent/discovered-from/duplicates, unknown → tool error), `actor` | add/remove: `{issue_id,depends_on_id,type,action}` (plus `types` when >1 edge type removed) with the ACHIEVED action (added\|removed\|unchanged) and the ACTUAL affected edge type(s); list: edges in both directions |
| `comment` | `id`, `text` (whitespace-only refused), `actor` | comment object `{id,issue_id,author,text,created_at}` |
| `comments` | `id` | array of comment objects |
| `note` | `id`, `text` (appends; whitespace-only refused) | issue object |
| `stats` | — | `{"summary":{...counts...}}` |
| `search` | `query` (required; title+id substring, all statuses), `status[]`, `labels[]`, `sort`, `limit` | array; **default limit 50 (silent)** |
| `remember` | `text` (required), `key` (derived from text when absent) | `{action:created\|updated,key,value}` |
| `recall` | `key` | `{found:bool,key,value}`; found=false is not an error |
| `memories` | `keyword` (key/value substring; empty lists all) | array of `{key,value,created_at,updated_at}` |
| `forget` | `key` | `{deleted:bool,key}`; missing key is not an error |
| `doctor` | — | `{healthy:bool,checks:[...]}`; an unhealthy report sets `isError` (the CLI's exit 1) but still carries the envelope |
| `where` | — | `{path,prefix,issue_count}` |

Multi-id `close`/`reopen` apply per id and STOP at the first failure
(partial apply, matching the CLI): ids processed before the failure stay
changed.

Filter vocabulary (`list`, `ready`): `status[]` (default open+in_progress
for list, open for ready), `priority`, `type`, `assignee`, `no_assignee`,
`labels[]` (all-of), `label_any[]`, `title` (substring), `parent`, `sort`
(hybrid default, priority, oldest, newest, id), `limit`.

### Limits decision

MCP applies the SAME default-limit policy as the CLI: `ready` caps at 100
rows, `search` at 50, `list` is uncapped; an explicit `limit: 0` lifts the
cap everywhere, and a negative limit is a tool error. The ready truncation
hint is the CLI's VERBATIM (`Showing N of M ready issues. Use --limit 0 for
all.`) and goes to stderr in both surfaces — the envelope itself stays
byte-identical, so no hint field is added to the JSON. Both surfaces cap
through the facade's ONE `CapReady` predicate (the CLI's cmdReady included).

### Actor

Mutating tools accept an optional `actor` override; absent it, the server
default applies (the CLI's `--actor`, else `$USER`/`$USERNAME`, else
`unknown` — resolved by the CLI at startup and passed in).

### Deliberately not exposed

The CLI verbs `init`, `import`, `export`, `github push`, `github pull`,
`prime` and `version` are intentionally NOT MCP tools: init/import/export
are one-time setup and interchange operations for the operator's shell,
`github push`/`github pull` are authenticated network operations against
the remote mirror (an operator's decision to make, not an in-session
tool call), and prime/version are CLI context surfaces. Their omission is
a design decision, not a gap. The sync engine itself is facade-shared
(`remotesync`: CLI, MCP and embedders use one implementation), so
exposing pull/push as tools later is a pure addition, not a rework.
