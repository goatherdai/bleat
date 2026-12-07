package git

// IsRepo reports whether dir is inside a git working tree. bleat's file-only
// mode (store outside a repo) skips commit-on-write; git-native mode commits.
func IsRepo(dir string) bool {
	_, err := ExecGit{}.run(dir, "rev-parse", "rev-parse", "--show-toplevel")
	return err == nil
}
