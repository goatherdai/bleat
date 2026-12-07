package git

import (
	"errors"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name   string
		stdout string
		stderr string
		want   Kind
	}{
		{"not a repo", "", "fatal: not a git repository (or any parent up to mount point /)", KindNotARepo},
		{"detached", "", "fatal: refs/heads/x is not a symbolic ref", KindDetachedHead},
		{
			// GOTCHA from the spike: the path contains "Conflict" but the
			// operation is a push rejection. Non-ff must win, and no lowercase
			// substring match may run over the path.
			"non-ff with Conflict in path", "",
			"To file:///tmp/TestConflictAbortNoLoss/remote.git\n" +
				" ! [rejected]        main -> main (fetch first)\n" +
				"error: failed to push some refs\n",
			KindNonFastForward,
		},
		{"non-ff marker", "", "error: failed to push some refs\n ! [rejected]        main -> main (non-fast-forward)\n", KindNonFastForward},
		{"rebase conflict", "Rebasing (1/1)\n", "error: could not apply abc123... edit same file\nCONFLICT (content): Merge conflict in .issues/x.json\n", KindConflict},
		{"merge conflict", "", "Automatic merge failed; fix conflicts and then commit the result.", KindConflict},
		{"dirty rebase", "", "error: cannot pull with rebase: You have unstaged changes.", KindDirty},
		{"auth", "", "fatal: Authentication failed for 'https://example.invalid/repo'", KindAuthFailed},
		{"network", "", "fatal: unable to access 'https://example.invalid/': Could not resolve host", KindNetwork},
		{"bad remote name", "", "fatal: 'nope' does not appear to be a git repository\nfatal: Could not read from remote repository.", KindNoRemote},
		{"empty push destination", "", "fatal: bad repository ''", KindNoRemote},
		{"unknown", "", "fatal: Needed a single revision", KindUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classify("push", 1, tt.stdout, tt.stderr)
			if got.Kind != tt.want {
				t.Fatalf("kind = %q, want %q (stderr %q)", got.Kind, tt.want, tt.stderr)
			}
			if got.Stdout != tt.stdout || got.Stderr != tt.stderr {
				t.Fatalf("diagnostics not preserved: %+v", got)
			}
			if got.Op != "push" || got.ExitCode != 1 {
				t.Fatalf("attribution lost: %+v", got)
			}
		})
	}
}

func TestIsNoOpCommit(t *testing.T) {
	// git writes the no-op message to STDOUT, not stderr.
	if !isNoOpCommit(&Error{Op: "commit", Stdout: "On branch main\nnothing to commit, working tree clean\n"}) {
		t.Fatal("stdout no-op message not detected")
	}
	if !isNoOpCommit(&Error{Op: "commit", Stderr: "nothing to commit"}) {
		t.Fatal("stderr no-op message not detected")
	}
	if isNoOpCommit(errors.New("plain error")) {
		t.Fatal("unrelated error treated as no-op")
	}
	if isNoOpCommit(&Error{Op: "commit", Stderr: "fatal: unable to write index"}) {
		t.Fatal("real commit failure treated as no-op")
	}
}

func TestParsePorcelain(t *testing.T) {
	out := "?? new.txt\x00M  changed.go\x00R  renamed.json\x00old.json\x00"
	got := parsePorcelain(out)
	want := []string{"?? new.txt", "M  changed.go", "R  old.json -> renamed.json"}
	if len(got) != len(want) {
		t.Fatalf("entries = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entry %d = %q, want %q", i, got[i], want[i])
		}
	}
	if got := parsePorcelain(""); len(got) != 0 {
		t.Fatalf("empty porcelain = %q, want none", got)
	}
}

func hasCall(calls []string, prefix string) bool {
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func TestFakeGitCommitPaths(t *testing.T) {
	f := &FakeGit{}
	if _, err := f.CommitPaths("/repo", []string{".issues/"}, "msg", Author{}); err != nil {
		t.Fatal(err)
	}
	if !hasCall(f.Calls, "CommitPaths(") {
		t.Fatalf("CommitPaths not recorded: %q", f.Calls)
	}
}

func TestPushWithRetry(t *testing.T) {
	author := Author{Name: "Test", Email: "test@example.invalid"}

	t.Run("success without retry", func(t *testing.T) {
		f := &FakeGit{RevParseFn: func(string, string) (string, error) { return "newsha", nil }}
		sha, err := PushWithRetry(f, "/repo", "origin", "main", author)
		if err != nil || sha != "newsha" {
			t.Fatalf("PushWithRetry = %q, %v", sha, err)
		}
		if hasCall(f.Calls, "Fetch(") || hasCall(f.Calls, "PullRebase(") {
			t.Fatalf("unexpected retry calls: %q", f.Calls)
		}
	})

	t.Run("non-ff then success", func(t *testing.T) {
		pushes := 0
		f := &FakeGit{
			PushFn: func(string, string, string) error {
				pushes++
				if pushes == 1 {
					return &Error{Kind: KindNonFastForward, Op: "push"}
				}
				return nil
			},
			RevParseFn: func(string, string) (string, error) { return "newsha", nil },
		}
		sha, err := PushWithRetry(f, "/repo", "origin", "main", author)
		if err != nil || sha != "newsha" || pushes != 2 {
			t.Fatalf("PushWithRetry = %q, %v, pushes=%d", sha, err, pushes)
		}
		for _, want := range []string{"Fetch(", "PullRebase(", "Push(", "RevParse("} {
			if !hasCall(f.Calls, want) {
				t.Fatalf("missing %s in calls %q", want, f.Calls)
			}
		}
	})

	t.Run("conflict aborts and loses nothing", func(t *testing.T) {
		pushes := 0
		f := &FakeGit{
			PushFn: func(string, string, string) error {
				pushes++
				if pushes == 1 {
					return &Error{Kind: KindNonFastForward, Op: "push"}
				}
				return nil
			},
			PullRebaseFn: func(string, string, string, Author) error {
				return &Error{Kind: KindConflict, Op: "pull"}
			},
		}
		_, err := PushWithRetry(f, "/repo", "origin", "main", author)
		var ge *Error
		if !errors.As(err, &ge) || ge.Kind != KindConflict {
			t.Fatalf("error = %v, want KindConflict", err)
		}
		if !hasCall(f.Calls, "AbortRebase(") || pushes != 1 {
			t.Fatalf("calls = %q, pushes=%d; want abort and no second push", f.Calls, pushes)
		}
	})

	t.Run("unrelated error is not retried", func(t *testing.T) {
		f := &FakeGit{
			PushFn: func(string, string, string) error {
				return &Error{Kind: KindAuthFailed, Op: "push"}
			},
		}
		_, err := PushWithRetry(f, "/repo", "origin", "main", author)
		var ge *Error
		if !errors.As(err, &ge) || ge.Kind != KindAuthFailed {
			t.Fatalf("error = %v, want KindAuthFailed", err)
		}
		if len(f.Calls) != 1 || !hasCall(f.Calls, "Push(") {
			t.Fatalf("calls = %q, want Push only", f.Calls)
		}
	})
}
