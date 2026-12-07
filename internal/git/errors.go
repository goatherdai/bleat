package git

import (
	"errors"
	"strconv"
	"strings"
)

// Kind is an implementation-neutral error classification.
type Kind string

const (
	KindNotARepo       Kind = "not-a-repo"
	KindNoRemote       Kind = "no-remote"
	KindConflict       Kind = "conflict"
	KindDirty          Kind = "dirty"
	KindDetachedHead   Kind = "detached-head"
	KindAuthFailed     Kind = "auth-failed"
	KindNetwork        Kind = "network"
	KindNonFastForward Kind = "non-fast-forward"
	KindUnknown        Kind = "unknown"
)

// Error is the ONLY error type the seam returns for git failures. Stderr and
// Stdout are preserved verbatim for diagnostics; callers branch on Kind.
// Stdout matters: git's "nothing to commit" no-op message goes there.
type Error struct {
	Kind     Kind
	Op       string // git subcommand ("push", "pull", ...)
	ExitCode int
	Stderr   string
	Stdout   string
}

func (e *Error) Error() string {
	return "git " + e.Op + ": " + string(e.Kind) + " (exit " +
		strconv.Itoa(e.ExitCode) + "): " + strings.TrimSpace(e.Stderr+e.Stdout)
}

// classify maps exit status + output text to a neutral Kind. Git exit codes
// are nearly useless (1 for almost everything), so this is message-pattern
// driven, ordered most-specific first.
//
// GOTCHA (bleat-22n5): never substring-match a lowercase keyword anywhere in
// stderr — a remote URL or path containing "Conflict" false-positived. Check
// non-fast-forward markers BEFORE generic conflict markers, and match git's
// uppercase CONFLICT or specific phrases (could not apply / automatic merge
// failed / fix conflicts). Golden stderr fixtures belong in tests; this
// mapping is the brittle part of the seam.
func classify(op string, code int, stdout, stderr string) *Error {
	s := strings.ToLower(stderr)
	kind := KindUnknown
	switch {
	case strings.Contains(s, "not a git repository"):
		kind = KindNotARepo
	case strings.Contains(s, "not a symbolic ref"):
		kind = KindDetachedHead
	case strings.Contains(s, "non-fast-forward") ||
		strings.Contains(s, "fetch first") ||
		strings.Contains(s, "[rejected]"):
		kind = KindNonFastForward
	case strings.Contains(stderr, "CONFLICT") ||
		strings.Contains(s, "could not apply") ||
		strings.Contains(s, "automatic merge failed") ||
		strings.Contains(s, "fix conflicts"):
		kind = KindConflict
	case strings.Contains(s, "you have unstaged changes") ||
		strings.Contains(s, "please commit your changes or stash them") ||
		strings.Contains(s, "your local changes") ||
		strings.Contains(s, "cannot pull with rebase"):
		kind = KindDirty
	case strings.Contains(s, "authentication failed") ||
		strings.Contains(s, "permission denied (publickey") ||
		strings.Contains(s, "could not read username") ||
		strings.Contains(s, "terminal prompts disabled"):
		kind = KindAuthFailed
	case strings.Contains(s, "could not resolve host") ||
		strings.Contains(s, "connection refused") ||
		strings.Contains(s, "connection timed out") ||
		strings.Contains(s, "network is unreachable") ||
		strings.Contains(s, "unable to access"):
		kind = KindNetwork
	case strings.Contains(s, "does not appear to be a git repository") ||
		strings.Contains(s, "could not read from remote repository") ||
		strings.Contains(s, "no configured push destination") ||
		strings.Contains(s, "bad repository"): // git push with empty remote+branch
		kind = KindNoRemote
	}
	return &Error{Kind: kind, Op: op, ExitCode: code, Stderr: stderr, Stdout: stdout}
}

// isNoOpCommit reports the neutral error from `git commit` when there was
// nothing to stage. Git writes this message to stdout, not stderr.
func isNoOpCommit(err error) bool {
	var ge *Error
	if !errors.As(err, &ge) {
		return false
	}
	return strings.Contains(ge.Stdout, "nothing to commit") ||
		strings.Contains(ge.Stderr, "nothing to commit") ||
		strings.Contains(ge.Stdout, "nothing added to commit")
}
