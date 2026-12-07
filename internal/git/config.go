package git

import (
	"errors"
	"strings"
)

// ConfigGet returns the value of a git config key, or "" when unset (exit 1
// with no output). A missing repo surfaces the underlying error.
func ConfigGet(dir, key string) (string, error) {
	out, err := ExecGit{}.run(dir, "config", "config", "--get", key)
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.ExitCode == 1 && strings.TrimSpace(ge.Stdout) == "" {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ConfigSetLocal sets a repo-local git config key (writes .git/config).
func ConfigSetLocal(dir, key, value string) error {
	_, err := ExecGit{}.run(dir, "config", "config", key, value)
	return err
}
