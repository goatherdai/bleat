package cli_test

// Cross-spelling drift guard (bleat-772t): cli cmdUpdate and facade
// Store.Update share the update POLICY but deliberately differ in flag
// wording (cli: `invalid --status %q`; facade: `invalid status value %q` —
// docs/MCP.md documents the adaptation, docs/API.md pins the CLI exit
// codes). This test runs the SAME scenarios through both surfaces on
// identically seeded stores and asserts they agree on accept/reject and on
// the CLI exit-code CLASS — never on the exact message wording. It must
// fail if either policy drifts (e.g. one surface starts accepting an
// invalid status, or a present-empty field stops being a no-op/clear).

import (
	"testing"
	"time"

	"github.com/goatherdai/bleat"
)

func driftStrPtr(s string) *string { return &s }
func driftIntPtr(n int) *int       { return &n }

func TestUpdatePolicyDrift(t *testing.T) {
	cases := []struct {
		name         string
		args         []string // cli flags after `update bt-x`
		spec         bleat.UpdateSpec
		wantExit     int // pinned CLI exit class: 0 accept, 1 error, 2 usage
		closed       bool
		seedNotes    string // notes seeded before the scenario (exercises append)
		wantStatus   string // absolute achieved-state pins: parity alone cannot
		wantAssignee string // catch a drift shared by BOTH surfaces
		wantNotes    string
	}{
		{
			name: "invalid status", args: []string{"--status", "bogus"},
			spec: bleat.UpdateSpec{Status: driftStrPtr("bogus")}, wantExit: 2,
		},
		{
			name: "priority below range", args: []string{"--priority=-1"},
			spec: bleat.UpdateSpec{Priority: driftIntPtr(-1)}, wantExit: 2,
		},
		{
			name: "priority above range", args: []string{"--priority=5"},
			spec: bleat.UpdateSpec{Priority: driftIntPtr(5)}, wantExit: 2,
		},
		{
			name: "present-empty title refused", args: []string{"--title="},
			spec: bleat.UpdateSpec{Title: driftStrPtr("")}, wantExit: 1,
		},
		{
			name: "present-empty status alone changes nothing (nothing-to-update)", args: []string{"--status="},
			spec: bleat.UpdateSpec{Status: driftStrPtr("")}, wantExit: 1,
		},
		{
			name: "present-empty status no-op beside a real change",
			args: []string{"--status=", "--priority=1"},
			spec: bleat.UpdateSpec{Status: driftStrPtr(""), Priority: driftIntPtr(1)}, wantExit: 0,
		},
		{
			name: "claim on closed refused", args: []string{"--claim"},
			spec: bleat.UpdateSpec{Claim: true, Actor: "tester"}, wantExit: 1, closed: true,
		},
		{
			name: "no fields nothing to update", args: nil,
			spec: bleat.UpdateSpec{}, wantExit: 1,
		},
		{
			name: "present-empty clearable clears", args: []string{"--assignee="},
			spec: bleat.UpdateSpec{Assignee: driftStrPtr("")}, wantExit: 0,
		},
		{
			// Claim ACCEPT path: assignee kept, status in_progress, started_at
			// stamped (timestamps legitimately differ, so they are excluded
			// from the field compare and only checked non-zero below).
			name: "claim on open accepts", args: []string{"--claim"},
			spec: bleat.UpdateSpec{Claim: true, Actor: "tester"}, wantExit: 0,
			wantStatus: "in_progress", wantAssignee: "bob",
		},
		{
			// Notes APPEND branch: pre-existing notes join with a newline.
			name: "notes append", args: []string{"--notes", "second"},
			spec: bleat.UpdateSpec{Notes: "second"}, wantExit: 0,
			seedNotes: "first", wantNotes: "first\nsecond",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("BLEAT_DIR", "")
			hc := newHarness(t)
			hc.initStore(t)
			hf := newHarness(t)
			hf.initStore(t)
			for _, h := range []*harness{hc, hf} {
				h.mustRun(t, "create", "seed", "--id", "bt-x", "--assignee", "bob", "--json")
				if c.seedNotes != "" {
					h.mustRun(t, "update", "bt-x", "--notes", c.seedNotes, "--json")
				}
				if c.closed {
					h.mustRun(t, "close", "bt-x", "--json")
				}
			}
			st, err := bleat.Discover(hf.env.Cwd)
			if err != nil {
				t.Fatalf("facade Discover: %v", err)
			}

			code := hc.run(append([]string{"update", "bt-x"}, c.args...)...)
			_, ferr := st.Update("bt-x", c.spec, time.Now())

			// Accept/reject parity: the policies must agree, whatever the
			// (legitimately different) message wording.
			if (code == 0) != (ferr == nil) {
				t.Fatalf("policy drift: cli exit=%d (stderr=%s), facade err=%v",
					code, hc.err.String(), ferr)
			}
			// Exit-code class pin (docs/API.md): usage errors stay 2,
			// general errors stay 1.
			if code != c.wantExit {
				t.Fatalf("cli exit=%d, want %d (stderr=%s)", code, c.wantExit, hc.err.String())
			}
			if code != 0 {
				return
			}
			// On accept, the achieved state must match field-for-field
			// (timestamps legitimately differ between the two runs).
			a, err := hc.env.Store.Load("bt-x")
			if err != nil {
				t.Fatalf("cli store Load: %v", err)
			}
			b, err := st.Load("bt-x")
			if err != nil {
				t.Fatalf("facade Load: %v", err)
			}
			for _, f := range []struct {
				name string
				x, y string
			}{
				{"status", a.Status, b.Status},
				{"title", a.Title, b.Title},
				{"description", a.Description, b.Description},
				{"design", a.Design, b.Design},
				{"acceptance", a.Acceptance, b.Acceptance},
				{"assignee", a.Assignee, b.Assignee},
				{"external_ref", a.ExternalRef, b.ExternalRef},
				{"notes", a.Notes, b.Notes},
			} {
				if f.x != f.y {
					t.Fatalf("achieved %s drift: cli=%q facade=%q", f.name, f.x, f.y)
				}
			}
			if a.Priority != b.Priority {
				t.Fatalf("achieved priority drift: cli=%d facade=%d", a.Priority, b.Priority)
			}
			// Absolute pins: a drift shared by BOTH surfaces would pass the
			// parity compare above, so the achieved outcome is also pinned.
			if c.wantStatus != "" && a.Status != c.wantStatus {
				t.Fatalf("achieved status = %q, want %q", a.Status, c.wantStatus)
			}
			if c.wantAssignee != "" && a.Assignee != c.wantAssignee {
				t.Fatalf("achieved assignee = %q, want %q", a.Assignee, c.wantAssignee)
			}
			if c.wantNotes != "" && a.Notes != c.wantNotes {
				t.Fatalf("achieved notes = %q, want %q", a.Notes, c.wantNotes)
			}
			if c.spec.Claim && (a.StartedAt.Time.IsZero() || b.StartedAt.Time.IsZero()) {
				t.Fatalf("claim must stamp started_at on both surfaces: cli=%v facade=%v", a.StartedAt, b.StartedAt)
			}
		})
	}
}
