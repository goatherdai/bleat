# Canonical store — multi-worktree / multi-location workflow

Cross-location issue tracking: file an issue for a repo from any checkout or
machine, without dirtying the session you're working in. One canonical store
per repo holds the authoritative issues; your code checkouts only read it.

> **SUPERSEDED (2026-12-16):** the canonical store is now a nested issues
> repository — see [ISSUES-REPO.md](ISSUES-REPO.md) and epic `bleat-me5n`
> (N0–N4). The `repo_id` + `~/.bleat/config.json` registry and the
> local-vs-canonical read model described below are retired (D3, D6). Kept for
> history.

Status: **superseded** — design settled at `bleat-4xuo` (2026-12-07),
implementation tracked by `bleat-xjb4`; both retired by `bleat-me5n`.

## How it works

- `repo-id`: a UUID committed in the repo's `.issues/config.json`. It travels
  with the repo and is how bleat finds the canonical store on any machine.
- **Central registry** `~/.bleat/config.json`: `repo-id → {path, remote}`.
- **Canonical clone** `~/.bleat/stores/<repo-id>/`: a dedicated clone of the
  repo checked out to `main`, the ONE place issue files are written.

```
~/.bleat/
  config.json                        # repo-id -> { path, remote }
  stores/<repo-id>/.issues/...       # authoritative issues (git clone, on main)
```

## Everyday workflow

```bash
# 1. First use of a repo on this machine (one-time, or after re-clone):
bleat init --canonical    # opts into the canonical store: assigns a repo-id,
                          # sets up ~/.bleat/stores/<repo-id>, registers it in
                          # ~/.bleat/config.json, and commits the config
# (a plain `bleat init` keeps the repo file-only)

# 2. File / edit an issue from ANY checkout or directory (no worktree dirtying):
bleat create "Fix the thing" --json
bleat update yaah-123 --status in_progress --json
bleat close yaah-123 --reason "done"

# 3. See issues — reads merge your local checkout with canonical, tagged:
bleat list --json         # location: local | canonical | both; needs_sync flag
bleat show yaah-123 --json

# 4. Propagate between machines (git-native, non-ff -> fetch/rebase/retry):
bleat sync --push         # publish canonical to origin
bleat sync --pull         # refresh canonical from origin
```

## What "clean session" means

- Issue writes go to the canonical clone, never to your code checkout.
- Your code worktree's `git status` stays clean while you track issues.
- `bleat sync --pull` refreshes the canonical clone from origin (a committed
  pull there); your code checkout catches up with its own `git pull`. In
  canonical mode bleat never writes into your checkout's `.issues/`.

## Reading: local vs canonical

The merged read tells you what needs syncing:

| tag | meaning |
| --- | --- |
| `local` | only in your checkout — un-pushed edits you made locally |
| `canonical` | in the canonical store but not yet pulled into your checkout → **needs sync** |
| `both` | present in both (or `divergent` if they differ) |

Complement `bleat sync --dry-run` (ahead/behind) with the per-issue
`needs_sync` view to see exactly which issues differ.

## Moving / re-cloning a repo

The repo-id (committed) + canonical clone (fixed central path) make location
irrelevant. On a new machine, `bleat init` re-clones the canonical store from
the remote and re-registers it. Nothing to copy by hand.

## Not this feature

- **GitHub mirror** (`bleat github push`, M7) — the human↔machine interface,
  separate from git-native cross-location sync.
- **File-only stores** — a repo outside git (or without a `repo_id`) keeps the
  current behavior: `.issues/` is edited in place, no canonical store.
