# bleat

A simple, git-native issue tracker: issues ride with the repository as tracked
files under `.issues/` — one deterministic JSON file per issue, no server, no
database. Every derived value (blocked, ready, counts, the reverse dependency
index) is computed at read time.

bleat has its own command surface and its own JSON contract — see
[`docs/API.md`](docs/API.md). It is inspired by `bd` but is not a clone and does not aim for
beads interoperability or parity: it can coexist with beads, and a one-time `bleat import`
of a bd JSONL export is the only migration bridge (input-only). Optional
one-way push sync to GitHub issues.
