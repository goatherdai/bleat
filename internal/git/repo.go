package git

import "strings"

// IsRepo reports whether dir is inside a git working tree. bleat's file-only
// mode (store outside a repo) skips commit-on-write; git-native mode commits.
func IsRepo(dir string) bool {
	_, err := ExecGit{}.run(dir, "rev-parse", "rev-parse", "--show-toplevel")
	return err == nil
}

// RemoteURL returns the URL of the named remote, or "" if unset (or if the
// name is empty). Used by canonical init to record the origin to clone from.
func RemoteURL(dir, name string) string {
	if name == "" {
		return ""
	}
	out, err := ExecGit{}.run(dir, "remote", "remote", "get-url", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
