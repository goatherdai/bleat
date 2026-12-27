package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PointerName is the committed code-repo file that names the issues repo's
// remote: .issues.json = {"remote": "<url>"}. Its presence at a repo root is
// the switch into nested mode (docs/ISSUES-REPO.md D2): .issues/ is then a
// checkout of its OWN repository, ignored by the code repo.
const PointerName = ".issues.json"

// Pointer is the one-line pointer file at the code-repo root.
type Pointer struct {
	Remote string `json:"remote"`
}

// ReadPointer reads the pointer at repoRoot. A missing file is os.ErrNotExist,
// not a valid empty Pointer — callers must distinguish "no nested mode" from
// "nested mode with remote X".
func ReadPointer(repoRoot string) (*Pointer, error) {
	b, err := os.ReadFile(filepath.Join(repoRoot, PointerName))
	if err != nil {
		return nil, err
	}
	p := &Pointer{}
	if err := json.Unmarshal(b, p); err != nil {
		return nil, fmt.Errorf("%s: %w", PointerName, err)
	}
	return p, nil
}

// WritePointer atomically writes the pointer at repoRoot. Only the remote is
// stored; identity IS the remote URL (D3).
func WritePointer(repoRoot string, p *Pointer) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(filepath.Join(repoRoot, PointerName), b)
}

// PointerExists reports whether repoRoot carries a pointer file, whatever its
// contents (a malformed pointer still switches mode; doctor reports it).
func PointerExists(repoRoot string) bool {
	_, err := os.Stat(filepath.Join(repoRoot, PointerName))
	return err == nil
}

// bleatHome is the base directory for bleat's user-level files. BLEAT_HOME
// overrides the OS home dir (test seam; see BLEAT_GITHUB_API_BASE for the same
// pattern). Defaults to ~ so nested git dirs live at ~/.bleat/stores.
func bleatHome() (string, error) {
	if v := strings.TrimSpace(os.Getenv("BLEAT_HOME")); v != "" {
		return v, nil
	}
	return os.UserHomeDir()
}

// StoresRoot is the user-level home of nested issues-repo git dirs:
// ~/.bleat/stores (BLEAT_HOME overrides ~ for tests). Each checkout's git
// dir lives at <StoresRoot>/<hash>/git so it survives `git clean -fdx` and
// code-repo checkouts (docs/ISSUES-REPO.md topology).
func StoresRoot() (string, error) {
	home, err := bleatHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".bleat", "stores"), nil
}

// EnsureGitignoreLine adds line to repoRoot/.gitignore when no existing line
// already ignores that path, creating the .gitignore when absent. It returns
// true when the file changed. Nested init uses it for ".issues/" so the
// checkout stays invisible to the code repo (D2) without clobbering a
// hand-maintained .gitignore.
func EnsureGitignoreLine(repoRoot, line string) (bool, error) {
	path := filepath.Join(repoRoot, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == line || strings.TrimSpace(strings.TrimSuffix(l, "/")) == strings.TrimSpace(line) {
			return false, nil
		}
	}
	out := data
	if len(out) > 0 && !strings.HasSuffix(string(out), "\n") {
		out = append(out, '\n')
	}
	out = append(out, []byte(line+"\n")...)
	return true, writeFileAtomic(path, out)
}

// IssuesREADME is the README init generates at the root of a nested issues
// repo (D7): what the repository is, the format, and how a fresh checkout
// bootstraps. It is written only when absent — a hand-tuned README is never
// overwritten.
func IssuesREADME(prefix string) []byte {
	bt := "`"
	lines := []string{
		"# " + prefix + " issues",
		"",
		"This repository IS a [bleat](https://github.com/goatherdai/bleat) issue",
		"tracker. It is checked out at " + bt + ".issues/" + bt + " inside the code repository, which",
		"commits only the one-line pointer " + bt + ".issues.json" + bt + " naming this remote — code",
		"history and issue history never mix.",
		"",
		"## Format",
		"",
		"One JSON file per issue (" + prefix + "-<suffix>.json), plus " + bt + "config.json" + bt,
		"(holding the prefix). Files are the single source of truth; every derived",
		"value — blocked, ready, counts — is computed on read. The JSON contract:",
		"docs/API.md in the bleat repo.",
		"",
		"## Workflow",
		"",
		"```bash",
		"bleat init          # materialize .issues/ from the pointer (fresh clone)",
		"bleat ready         # available work; bleat show <id> for one issue",
		"bleat create --title \"...\"",
		"bleat update <id> --claim",
		"bleat close <id> --reason \"...\"",
		"bleat sync --push   # publish issues (git push publishes code; independent)",
		"bleat doctor        # store integrity + nested checkout checks",
		"```",
		"",
		"Every issue mutation commits in THIS repository (commit-per-mutation, on",
		"main). " + bt + "bleat sync --push" + bt + " publishes them; " + bt + "git push" + bt + " in the code",
		"repo publishes code — the two are independent, each under its own authority.",
		"",
		"If " + bt + ".issues/" + bt + " ever disappears (a hard clean, a fresh clone), " + bt + "bleat init" + bt,
		"restores it from this remote.",
		"",
	}
	return []byte(strings.Join(lines, "\n"))
}
