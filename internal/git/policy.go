package git

import "errors"

// PushWithRetry is the non-fast-forward recovery POLICY built on top of the
// Git port (deliberately not an interface method: policy is backend-agnostic).
// It pushes, and on a rejected non-fast-forward update fetches, rebases and
// pushes again. If the rebase conflicts it aborts, leaving the caller's clone
// exactly as it was, and returns KindConflict. A third writer racing the
// second push is surfaced to the caller for another retry.
func PushWithRetry(g Git, dir, remote, branch string, author Author) (string, error) {
	err := g.Push(dir, remote, branch)
	if err == nil {
		return g.RevParse(dir, "HEAD")
	}
	var ge *Error
	if !errors.As(err, &ge) || ge.Kind != KindNonFastForward {
		return "", err
	}
	if err := g.Fetch(dir, remote); err != nil {
		return "", err
	}
	if err := g.PullRebase(dir, remote, branch, author); err != nil {
		if errors.As(err, &ge) && ge.Kind == KindConflict {
			_ = g.AbortRebase(dir) // restore pre-rebase state; no loss
		}
		return "", err
	}
	if err := g.Push(dir, remote, branch); err != nil {
		return "", err
	}
	return g.RevParse(dir, "HEAD")
}
