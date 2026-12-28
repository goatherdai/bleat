# bleat CLI usage report — agent-driven session, 2026-12-28

**CLI under test:** bleat 2.1.1 (89b2b63, built 2026-12-28), nested mode against the
yaah issues store (goatherdai/yaah-issues, 770 issues).

**Session context.** An AI coding agent (Mistral Vibe) drove the CLI end to end
against a real nested store: ~20 `search`/`list`/`show` queries, 5 `create` calls,
7 `dep add` edges, 1 mistaken edge (created during probing) plus its `dep remove`
cleanup, `doctor` twice, and one `sync --push`. Everything below is from that
session, verified against the source afterward. The goal of this report: where an
agent — or any script author — hits friction, and what would remove it.

Findings are ranked. Each carries the symptom as experienced, the source-level
explanation, and a suggestion. A short "worked well" section and a corrections
section (claims from the live session that did not survive source verification)
close it out.

---

## 1. No per-command help — flags are undiscoverable [high]

**Symptom.** `bleat create --help`, `bleat dep add --help`, and `bleat help create`
all print the same global usage block; the topic operand is ignored. There is no
way to learn from the CLI that `create` accepts `--label(s)`, `--type`,
`--priority`, `--acceptance`, `--design`, `--estimate`, `--assignee`, `--actor`,
and the short aliases `-d/-p/-t/-l/-n/-a` — or that `dep add` takes `--type`.

**Source.** `internal/cli/cli.go:148-172`: every `--help`/`-h` path and the `help`
verb route to one global `env.usage()`; operands are never consulted.

**Impact for agents.** The flag registry already exists and is closed
(`knownFlags` + `valueFlags` in `internal/cli/flags.go`), but it is not exposed.
An agent that cannot guess a flag has no discovery path except source code — and
an agent without repo access has none at all. In this session the workaround was
to exploit fail-fast parsing: append a deliberately unknown flag and observe
which flag the parser blames.

```bash
# "Error: unknown flag --bogus" proves every preceding flag is real:
bleat create "probe" --label x --type bug --priority 2 --acceptance a --design d --actor p --bogus
# exit 2, no issue created — a safe flag-existence probe
```

This works only because unknown flags are a hard usage error (good!), and it
should not need to exist.

**Suggestion.** `help <verb>` and `<verb> --help` print that verb's usage: its
operands, its value flags (from `valueFlags`), its short aliases (from
`canonical`), and one line per flag. The data is already maintained; only the
routing is missing. This single change removes most of the session's friction.

## 2. `dep add --type` accepts any string — a probe became a real edge [high]

**Symptom.** While probing whether `--type` was a real flag, the session ran:

```bash
bleat dep add yaah-njjq yaah-1166 --type bogus   # exit 0
bleat dep list yaah-njjq --json
# [{"type":"bogus","depends_on_id":"yaah-1166",...}]  — a garbage edge, committed
```

The store accepted and committed a `bogus`-typed edge. The documented vocabulary
is five types (`blocks`, `related`, `parent`, `discovered-from`, `duplicates`);
nothing rejects anything else.

**Source.** `internal/store/model.go:265 NormalizeDepType`: known aliases
normalize to canonical forms; **the default case returns the input lowercased
and trimmed, passing unknown types through**. `AddDep` (deps.go) normalizes and
inserts without validation.

**Impact.** Typos and stale vocabulary become durable state in a store whose
selling point is integrity (`doctor` validates edges, but only for dangling or
duplicate edges, not for type vocabulary). A downstream consumer switching on
edge type will silently ignore an unknown type — the failure is latent, not
loud.

**Suggestion.** Validate at the CLI layer: reject unknown `--type` values with
exit 2 and the accepted list in the message. If pass-through is intentional
(for forward-compat or custom edge types), then at minimum document it in
`docs/API.md` and make `doctor` report edge types outside the known set.

## 3. `dep remove` reports a type the removed edge did not have [medium]

**Symptom.** Cleaning up the `bogus` edge above:

```bash
bleat dep remove yaah-njjq yaah-1166 --json
# {"action":"removed","type":"blocks",...}
```

The removed edge was type `bogus`, but the envelope said `blocks`. At first read
this looks like the wrong edge was touched (or a `blocks` edge silently
vanished); only `dep list` confirmed the right edge was gone.

**Source.** Intentional per the code comment (deps.go `RemoveDep`): with no
`--type`, *any*-type edges to the target are removed, and the result's `Type`
field is the normalized **input** — empty input normalizes to `blocks`. The
removal was correct; the report describes the filter, not the removed edge(s).

**Impact.** An agent consuming the JSON cannot tell from the envelope what was
actually removed. The field reads as "the type of what was removed" and is
actually "the type filter that was applied, defaulted".

**Suggestion.** Report the removed edge's actual type(s), or omit `type` when
the filter was any-type. If the current shape is load-bearing for consumers,
document the field's real meaning in `docs/API.md` — the code comment has it;
the docs do not.

## 4. `show --json` returns a top-level array even for one ID [low]

**Symptom.** `bleat show <id> --json` wraps the single issue in a list. A parser
written for the documented "view rule" (show returns the issue with comments)
crashed on `list indices must be integers` and had to handle both shapes.

**Source.** `internal/cli/verbs.go:220 cmdShow` collects `[]*store.Issue` over
all operand IDs and prints `store.ShowJSON(out, ix)` — the array is a coherent
consequence of multi-ID support (`show a b c`).

**Impact.** Small; it is a one-line `d[0] if isinstance(d, list) else d` in
Python. But it surprised a consumer that had read the skill documentation, which
describes the shape of `show` output but not the array wrapper.

**Suggestion.** Keep the array (changing the shape breaks more than it fixes);
state the "always a list, even for one ID" rule explicitly in `docs/API.md` and
in the skill's view-rule paragraph.

## 5. JSON envelopes are heavy for agent consumption [low]

**Symptom.** `bleat search "worktree" --json` returned ~25 KB for 5 issues. The
same full description text appears twice per issue (top-level `description` and
again inside `metadata.sync.base.description`), and the GitHub sync metadata
(`hash`, `number`, `provider`, `pushed_at`, plus a full base copy) rides along
on every result.

**Impact.** For an agent, search results are scanned, not stored; duplicated
descriptions double token cost and halve effective result budgets in
context-limited consumers. Not a correctness issue — a bandwidth one.

**Suggestion.** A summary mode for list-shaped verbs (`--summary` or default)
that emits id, title, status, labels, counts, and timestamps, with the full
envelope behind `--full`. Alternatively, strip `metadata.sync` from CLI JSON
output (it is transport bookkeeping, not issue state).

---

## Worked well

- **Fail-fast flag parsing.** Unknown flags are a hard exit 2 with the offending
  flag named (`internal/cli/flags.go`). No silently accepted no-ops — and the
  behavior that made the probe trick in (1) safe.
- **Exit codes are consistent.** Usage/flag errors exit 2, store errors exit 1,
  not-initialized exits 3 — verified against `usagef` (cli.go:280) and observed
  in practice. (See corrections.)
- **Commit-on-write.** Every mutation (5 creates, 7 dep adds, 1 remove)
  committed cleanly with a `bleat: <verb> <id>` topic, no identity complaints,
  no manual staging.
- **`doctor` in nested mode.** Thirteen checks, including `nested_sync: ahead 21,
  behind 0` — this is how the session knew the subsequent push would carry
  pre-existing local commits, not just its own. Genuinely useful output shape.
- **`sync --push` envelope.** One atomic call, before/after SHAs, branch, remote
  in the JSON result. Nothing to improve.
- **`--json` consistency.** Outside the shape notes above, every verb emitted
  parseable JSON with derived fields always present (`is_blocked`,
  `comment_count`, `revision`), exactly as documented.

## Corrections — live-session claims that did not survive verification

Two claims made during the session (and to the user) were wrong; both are
recorded so the report is honest about its own error rate:

1. **"Missing-argument usage errors exit 1" — false.** `bleat dep add <id>`
   with no target exits 2 (`usagef`, verified). The `returncode: 1` observed
   during the session was the *consuming python one-liner* crashing on empty
   stdin after bleat had already exited 2 — a pipeline artifact, not a CLI
   inconsistency.
2. **"`dep remove` reported the wrong type" — mischaracterized.** The envelope's
   `type` field is the normalized input echo, documented as intentional in the
   `RemoveDep` code comment. The friction in (3) stands, but it is a field-
   semantics problem, not a misreport of the action taken. The removal itself
   was correct and complete.

One further error was the session's own, not the CLI's: a batch loop passed a
two-ID pair as a single argument (the shell does not word-split unquoted
variables), so every `dep add` failed with `usage: bleat dep add <id>
<depends-on-id>`. The CLI's message was accurate and pointed at the missing
operand; the session misread it as a flag problem on the first pass. No CLI
change implied — noted only so the report does not pad its findings with its
own bugs.

## Suggested follow-ups, ranked

1. Per-verb help (finding 1) — highest leverage; the registry already exists.
2. `dep add --type` validation (finding 2) — small change, closes the only path
   by which this session created invalid durable state.
3. `dep remove`/`dep add` result semantics for `type` (finding 3) — or docs.
4. Document the `show` array shape (finding 4) — docs-only.
5. Summary envelopes for list-shaped verbs (finding 5) — convenience for
   machine consumers; defer until a second consumer asks.
