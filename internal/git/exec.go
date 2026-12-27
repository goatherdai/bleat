package git

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ExecGit is the stdlib os/exec-backed adapter. It is a value type so callers
// can pass it directly; Bin overrides the git binary (useful in tests).
type ExecGit struct {
	Bin string
}

var _ Git = ExecGit{}

func (g ExecGit) bin() string {
	if g.Bin != "" {
		return g.Bin
	}
	return "git"
}

// run executes git in dir and converts EVERY failure into *Error. In
// particular *exec.ExitError never escapes the seam.
func (g ExecGit) run(dir, op string, args ...string) (string, error) {
	cmd := exec.Command(g.bin(), args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	if runErr == nil {
		return out.String(), nil
	}
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		return out.String(), classify(op, ee.ExitCode(), out.String(), errb.String())
	}
	// e.g. binary not found — still neutral.
	return out.String(), &Error{Kind: KindUnknown, Op: op, ExitCode: -1, Stderr: runErr.Error()}
}

func identityArgs(a Author) []string {
	return []string{"-c", "user.name=" + a.Name, "-c", "user.email=" + a.Email}
}

func (g ExecGit) Init(dir string, bare bool, branch string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if branch == "" {
		branch = "main"
	}
	args := []string{"init", "--initial-branch=" + branch}
	if bare {
		args = append(args, "--bare")
	}
	_, err := g.run(dir, "init", args...)
	return err
}

func (g ExecGit) Clone(url, dir string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	_, err := g.run(parent, "clone", "clone", url, dir)
	return err
}

func (g ExecGit) CommitAll(dir, message string, author Author) (string, error) {
	return g.commitPaths(dir, nil, message, author)
}

func (g ExecGit) CommitPaths(dir string, paths []string, message string, author Author) (string, error) {
	return g.commitPaths(dir, paths, message, author)
}

// commitPaths is the shared implementation. Empty paths means add -A;
// otherwise stage exactly the given paths after "--" (so a path starting with
// "-" cannot be read as a flag).
func (g ExecGit) commitPaths(dir string, paths []string, message string, author Author) (string, error) {
	addArgs := []string{"add", "-A"}
	if len(paths) == 0 {
		addArgs = append(addArgs, ".")
	} else {
		addArgs = append(addArgs, "--")
		addArgs = append(addArgs, paths...)
	}
	if _, err := g.run(dir, "add", addArgs...); err != nil {
		return "", err
	}
	args := append(identityArgs(author), "commit", "-m", message)
	if _, err := g.run(dir, "commit", args...); err != nil {
		if isNoOpCommit(err) {
			return "", nil // idempotent no-op, not a failure
		}
		return "", err
	}
	return g.RevParse(dir, "HEAD")
}

func (g ExecGit) Push(dir, remote, branch string) error {
	_, err := g.run(dir, "push", "push", remote, branch)
	return err
}

func (g ExecGit) Fetch(dir, remote string) error {
	_, err := g.run(dir, "fetch", "fetch", remote)
	return err
}

func (g ExecGit) PullRebase(dir, remote, branch string, author Author) error {
	// rebase.autoStash must be OFF regardless of user config: with it on, git
	// stashes a dirty tree, fast-forwards, then pops into conflicts — leaving
	// the store mid-unmerged while pull still exits 0, so KindDirty (the
	// sync contract: abort, store untouched) would never fire.
	args := append(identityArgs(author), "-c", "rebase.autoStash=false", "pull", "--rebase", remote, branch)
	_, err := g.run(dir, "pull", args...)
	return err
}

func (g ExecGit) AbortRebase(dir string) error {
	_, err := g.run(dir, "rebase", "rebase", "--abort")
	return err
}

func (g ExecGit) Status(dir string) (Status, error) {
	var st Status
	// -z avoids quoting/space ambiguity; quotepath=false keeps paths literal.
	out, err := g.run(dir, "status",
		"-c", "core.quotepath=false", "status", "--porcelain=v1", "-z")
	if err != nil {
		return st, err
	}
	st.Entries = parsePorcelain(out)
	st.Clean = len(st.Entries) == 0

	branch, err := g.run(dir, "symbolic-ref", "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		var ge *Error
		// -q on detached HEAD: exit 1, EMPTY stderr. Status above already
		// proved repo-ness, so this signature is unambiguous here.
		if errors.As(err, &ge) && ge.ExitCode == 1 && strings.TrimSpace(ge.Stderr) == "" {
			st.Detached = true
		} else {
			return st, err
		}
	} else {
		st.Branch = strings.TrimSpace(branch)
	}

	// --verify --quiet avoids a noisy fatal on "no upstream configured".
	if _, err := g.run(dir, "rev-parse", "rev-parse", "--verify", "--quiet", "@{upstream}"); err != nil {
		return st, nil // no upstream: ahead/behind undefined
	}
	st.HasUpstream = true
	counts, err := g.run(dir, "rev-list", "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	if err != nil {
		return st, err
	}
	fields := strings.Fields(counts)
	if len(fields) == 2 {
		st.Ahead, _ = strconv.Atoi(fields[0])
		st.Behind, _ = strconv.Atoi(fields[1])
	}
	return st, nil
}

// parsePorcelain turns `status --porcelain=v1 -z` output into stable entries.
// Renames/copies carry a second NUL-separated path (old name).
func parsePorcelain(out string) []string {
	if out == "" {
		return nil
	}
	fields := strings.Split(out, "\x00")
	entries := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 || f[2] != ' ' {
			continue
		}
		code, path := f[:2], f[3:]
		if strings.ContainsAny(code, "RC") && i+1 < len(fields) {
			entries = append(entries, code+" "+fields[i+1]+" -> "+path)
			i++
			continue
		}
		entries = append(entries, code+" "+path)
	}
	return entries
}

func (g ExecGit) RevParse(dir, ref string) (string, error) {
	out, err := g.run(dir, "rev-parse", "rev-parse", "--verify", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (g ExecGit) CurrentBranch(dir string) (string, error) {
	out, err := g.run(dir, "symbolic-ref", "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
