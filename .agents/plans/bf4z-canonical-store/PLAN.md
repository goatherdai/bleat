---
name: bf4z-canonical-store
description: Design-first plan for the git-native canonical store: cross-location issue creation without dirtying sessions, facade-first for the embedding follow-on
status: approved
---

# bf4z — Git-native canonical store (cross-location, no session dirtying)

DESIGN-FIRST. Killer feature: add/manage bleat issues for a repo from any location/worktree without dirtying an active code session. Keep the **embedding follow-on (epic bleat-gmiv)** explicitly in view — design facade-first so embedding is a clean later step, not a retrofit.

## Verified current mechanics
- `store.Discover(start)`: `BLEAT_DIR` (absolute .issues dir) wins; else walk up from cwd to `.issues/`. `--dir` is init-only.
- `Config`: only `Prefix`, `TrackMemories`. **No location/branch/remote pointer.**
- **bleat does NOT shell out to git at all** — writes are atomic `os.Rename` per issue file; commit/push/pull is entirely EXTERNAL (prime.go just says "git push"). No sync/commit verb.
- Concurrency: file-per-issue atomic writes; DESIGN.md relies on git non-fast-forward → pull/rebase/retry for cross-machine. NO in-process mutex (that lives only in the MCP layer) → see cq5k.

## Core principle
Cross-location sync rides **git itself** (commit/push/pull), NOT GitHub. GitHub sync (M7 lo6d/zb8g) is the human↔machine interface concern; keep them separate. The session gets dirtied today only because bleat discovers `.issues` from cwd, so a worktree's store IS its own checkout. Fix = decouple the tracker from code worktrees via ONE canonical store.

## Design decisions (forks + recommendations)
**D1 — Location/topology.** Canonical store = a dedicated tracker worktree.
- Option A (main-integral): dedicated worktree checked out to `main`, used ONLY for tracker writes; code sessions on feature branches target it. Issues stay in main history (repo-integral). Constraint: main is occupied by the tracker worktree.
- Option B (dedicated tracker branch): orphan/long-lived `bleat` branch holding `.issues`; tracker worktree checks it out; merge→main to publish. Keeps issue commits out of code-session rebases; avoids main occupancy; but issues live on a separate branch (less repo-integral).
- RECOMMEND A for repo-integrality; B if issue-commit noise in code history is a concern. **OWNER DECISION.**

**D2 — Discovery / config pointer (facade-first).** Add a canonical pointer so discovery isn't cwd/env-bound.
- Extend `Config` (in the code worktree's committed `.issues/config.json`) with a canonical pointer; `store.Discover` reads it and redirects. Lives in store/facade so CLI, MCP, AND embedded yaah inherit it.
- Pointer portability: absolute/relative PATH (simple, machine-specific) vs BRANCH/REMOTE (portable, materialize-on-demand). **OWNER DECISION**; recommend path for v1, branch/remote later.
- `BLEAT_DIR` stays the explicit override (works today).

**D3 — Propagation.** bleat is file-only today.
- Option (a) stay file-only + document the external git workflow (commit/push from canonical; pull elsewhere). Purest git-native, least code. RECOMMEND v1.
- Option (b) add a `bleat sync` verb orchestrating commit/push/pull (git-aware; new git-binary dependency + failure modes). Ergonomic follow-on.
- Option (c) auto-commit per write — heavy, changes the write model; not recommended.

**D4 — Concurrency (depends on cq5k).** Multi-writer canonical store: per-file atomic writes safe; git commit needs index-lock serialization; cross-machine push/pull non-ff retry. In-process embedded yaah needs the cq5k mutex. **Sequence cq5k before/with bf4z implementation.**

**D5 — Session-dirtying guarantee + tests.** Code worktree status stays clean because writes go to canonical, never its checkout. Tests: create from location B → assert location A worktree clean; issue propagates via commit/pull; multi-writer concurrency; pointer discovery redirect.

**D6 — MCP + embedding follow-on (DO NOT FORGET).** MCP server discovers from cwd → must honor the config pointer (covered by store.Discover change) or BLEAT_DIR. Embedded yaah facade.Discover inherits the pointer transparently; requires cq5k concurrency. Design facade-first; link epic gmiv. The canonical-store discovery must NOT be CLI-only env hacks.

## Implementation breakdown (file AFTER design approval)
1. Config pointer schema + `store.Discover` redirect (facade-first) + tests.
2. Canonical-store setup: documented `git worktree add` pattern; optional `bleat init --canonical` helper.
3. Propagation workflow docs (external git v1); optional `bleat sync` verb later.
4. Tests: no-dirty multi-worktree, multi-writer concurrency, pointer discovery.
5. Docs: DESIGN.md canonical-store section + a multi-worktree/multi-location workflow guide.

## Open questions for owner — ALL SETTLED 2026-12-06/07

The forks below are decided; the authoritative record lives in
`docs/DESIGN.md` → "Canonical store" (decision table D1–D6 + D-read + D-write)
and the workflow guide `docs/CANONICAL-STORE.md`. Implementation is phased
P0–P4 in DESIGN.md and tracked by `bleat-xjb4`.

- D1 topology → central registry + central canonical clone keyed on repo-id (portable A).
- D2 pointer → repo-id UUID in `.issues/config.json` (not path/branch/remote).
- D3 propagation → git-aware core via the seam + explicit `bleat sync` (IMPLEMENTED).
- read path → merged local+canonical with provenance (`location`, `needs_sync`).
- write path → canonical only; local visibility via merged read (no second write target).

## Follow-on linkage
- Embedding epic **gmiv** (concurrency cq5k is a prerequisite; facade-first discovery). 
- M7 **lo6d/zb8g** stays separate (human interface / generic backend); cross-location is git-native, not GitHub.
