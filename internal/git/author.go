package git

import (
	"errors"
	"strings"
)

// ErrNoIdentity is returned when git config lacks user.name or user.email.
// Callers should surface it as "configure git identity" rather than inventing
// an author (owner decision 2026-12-07, docs/GIT-SEAM.md question 5).
var ErrNoIdentity = errors.New("git identity not configured: set user.name and user.email")

// LoadAuthor reads the commit identity from git config at the EDGE (CLI/facade)
// so the adapter itself never depends on ambient config. The returned Author
// is then passed per-call to CommitAll/CommitPaths/PullRebase via git -c.
func LoadAuthor(dir string) (Author, error) {
	g := ExecGit{}
	name, err := configGet(g, dir, "user.name")
	if err != nil {
		return Author{}, err
	}
	email, err := configGet(g, dir, "user.email")
	if err != nil {
		return Author{}, err
	}
	if name == "" || email == "" {
		return Author{}, ErrNoIdentity
	}
	return Author{Name: name, Email: email}, nil
}

func configGet(g ExecGit, dir, key string) (string, error) {
	out, err := g.run(dir, "config", "config", "--get", key)
	if err == nil {
		return strings.TrimSpace(out), nil
	}
	var ge *Error
	if errors.As(err, &ge) && ge.ExitCode == 1 &&
		strings.TrimSpace(ge.Stdout) == "" && strings.TrimSpace(ge.Stderr) == "" {
		return "", nil // unset key: handled by LoadAuthor's ErrNoIdentity check
	}
	return "", err
}
