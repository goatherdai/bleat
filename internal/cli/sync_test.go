package cli_test

import "testing"

func TestSyncRequiresExplicitDirection(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	for _, args := range [][]string{
		{"sync"},
		{"sync", "--push", "--pull"},
		{"sync", "--all", "extra"},
	} {
		if code := h.run(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2 (stderr %s)", args, code, h.err.String())
		}
	}
}

func TestSyncOutsideRepoFails(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	if code := h.run("sync", "--push"); code != 1 {
		t.Fatalf("exit %d, want 1 (stderr %s)", code, h.err.String())
	}
}
