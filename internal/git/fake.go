package git

import "fmt"

// FakeGit is a configurable in-memory Git for unit tests of layers built on
// the port. Fn fields override one operation each; unset fields use harmless
// defaults (nil error / empty sha / clean status). Calls records every method
// invocation as "Op(args...)" so policy tests can assert the operation order.
type FakeGit struct {
	InitFn        func(dir string, bare bool, branch string) error
	CloneFn       func(url, dir string) error
	CommitAllFn   func(dir, message string, author Author) (string, error)
	CommitPathsFn func(dir string, paths []string, message string, author Author) (string, error)
	PushFn        func(dir, remote, branch string) error
	FetchFn       func(dir, remote string) error
	PullRebaseFn  func(dir, remote, branch string, author Author) error
	AbortRebaseFn func(dir string) error
	StatusFn      func(dir string) (Status, error)
	RevParseFn    func(dir, ref string) (string, error)
	CurrentBrFn   func(dir string) (string, error)
	Calls         []string
}

var _ Git = (*FakeGit)(nil)

func (f *FakeGit) record(format string, args ...any) {
	f.Calls = append(f.Calls, fmt.Sprintf(format, args...))
}

func (f *FakeGit) Init(dir string, bare bool, branch string) error {
	f.record("Init(%s,%t,%s)", dir, bare, branch)
	if f.InitFn != nil {
		return f.InitFn(dir, bare, branch)
	}
	return nil
}

func (f *FakeGit) Clone(url, dir string) error {
	f.record("Clone(%s,%s)", url, dir)
	if f.CloneFn != nil {
		return f.CloneFn(url, dir)
	}
	return nil
}

func (f *FakeGit) CommitAll(dir, message string, author Author) (string, error) {
	f.record("CommitAll(%s,%s)", dir, message)
	if f.CommitAllFn != nil {
		return f.CommitAllFn(dir, message, author)
	}
	return "", nil
}

func (f *FakeGit) CommitPaths(dir string, paths []string, message string, author Author) (string, error) {
	f.record("CommitPaths(%s,%v,%s)", dir, paths, message)
	if f.CommitPathsFn != nil {
		return f.CommitPathsFn(dir, paths, message, author)
	}
	return "", nil
}

func (f *FakeGit) Push(dir, remote, branch string) error {
	f.record("Push(%s,%s,%s)", dir, remote, branch)
	if f.PushFn != nil {
		return f.PushFn(dir, remote, branch)
	}
	return nil
}

func (f *FakeGit) Fetch(dir, remote string) error {
	f.record("Fetch(%s,%s)", dir, remote)
	if f.FetchFn != nil {
		return f.FetchFn(dir, remote)
	}
	return nil
}

func (f *FakeGit) PullRebase(dir, remote, branch string, author Author) error {
	f.record("PullRebase(%s,%s,%s)", dir, remote, branch)
	if f.PullRebaseFn != nil {
		return f.PullRebaseFn(dir, remote, branch, author)
	}
	return nil
}

func (f *FakeGit) AbortRebase(dir string) error {
	f.record("AbortRebase(%s)", dir)
	if f.AbortRebaseFn != nil {
		return f.AbortRebaseFn(dir)
	}
	return nil
}

func (f *FakeGit) Status(dir string) (Status, error) {
	f.record("Status(%s)", dir)
	if f.StatusFn != nil {
		return f.StatusFn(dir)
	}
	return Status{Clean: true}, nil
}

func (f *FakeGit) RevParse(dir, ref string) (string, error) {
	f.record("RevParse(%s,%s)", dir, ref)
	if f.RevParseFn != nil {
		return f.RevParseFn(dir, ref)
	}
	return "fake-sha", nil
}

func (f *FakeGit) CurrentBranch(dir string) (string, error) {
	f.record("CurrentBranch(%s)", dir)
	if f.CurrentBrFn != nil {
		return f.CurrentBrFn(dir)
	}
	return "main", nil
}
