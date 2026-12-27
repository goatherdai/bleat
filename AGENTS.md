# Agent Instructions

This project tracks work with **bleat** (git-native, `.issues/`). In nested
mode — this repo's layout — `.issues/` is a checkout of its own repository,
named by the committed pointer `.issues.json`; every issue mutation commits
inside it automatically. `bleat where` reports the mode.

`.beads/` is **read-only migrated history** (losslessly imported via
`docs/MIGRATION.md`). Do not run `bd` commands against it or this store —
`bd` and `bleat` are different trackers that merely coexist.

## Quick Reference

```bash
bleat ready              # find available work
bleat show <id>          # view issue details (comments included)
bleat update <id> --claim  # claim work atomically
bleat close <id>         # complete work
bleat doctor             # store integrity + nested checkout checks
```

## Publishing (nested mode)

`bleat sync --push` publishes **issues**; `git push` publishes **code**.
The two are independent — each needs its own explicit authority. A fresh
clone bootstraps the store with `bleat init` (or any `bleat sync`, which
also materializes `.issues/` from the pointer). A conflicting pull aborts
losslessly; resolve deliberately and retry.

## Non-Interactive Shell Commands

**ALWAYS use non-interactive flags** with file operations to avoid hanging
on confirmation prompts.

Shell commands like `cp`, `mv`, and `rm` may be aliased to include `-i`
(interactive) mode on some systems, causing the agent to hang indefinitely
waiting for y/n input.

**Use these forms instead:**
```bash
# Force overwrite without prompting
cp -f source dest           # NOT: cp source dest
mv -f source dest           # NOT: mv source dest
rm -f file                  # NOT: rm file

# For recursive operations
rm -rf directory            # NOT: rm -r directory
cp -rf source dest          # NOT: cp -r source dest
```

**Other commands that may prompt:**
- `scp` - use `-o BatchMode=yes` for non-interactive
- `ssh` - use `-o BatchMode=yes` to fail instead of prompting
- `apt-get` - use `-y` flag
- `brew` - use `HOMEBREW_NO_AUTO_UPDATE=1` env var
