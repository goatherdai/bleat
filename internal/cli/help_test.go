package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestPerVerbHelp(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"create", "--help"}, []string{"Usage: bleat create", "-d, --description=<value>", "-p, --priority=<value>", "-t, --type=<value>", "-l, --labels=<value>", "-a, --assignee=<value>", "--acceptance-criteria", "--estimate=<value>", "--json", "--actor=<value>"}},
		{[]string{"update", "--help"}, []string{"--claim", "-n, --notes=<value>", "--status=<value>"}},
		{[]string{"help", "create"}, []string{"Usage: bleat create", "--design=<value>", "--deps=<value>", "--external-ref=<value>"}},
		{[]string{"dep", "add", "--help"}, []string{"Usage: bleat dep add <id> <depends-on-id> [--type <type>]", "--type=<value>"}},
		{[]string{"help", "dep", "remove"}, []string{"Usage: bleat dep remove", "--type=<value>"}},
		{[]string{"help", "dep"}, []string{"dep add", "dep remove", "dep list"}},
		{[]string{"github", "pull", "--help"}, []string{"Usage: bleat github pull", "--dry-run", "--repo=<value>"}},
		{[]string{"help", "github"}, []string{"github push", "github pull"}},
		{[]string{"help", "list"}, []string{"--summary", "--limit=<value>", "-l, --labels=<value>, --label", "--label-any=<value>"}},
		{[]string{"help", "sync"}, []string{"--push", "--pull", "--all", "--remote=<value>", "--dry-run"}},
		{[]string{"help", "init"}, []string{"--prefix=<value>", "--dir=<value>", "--remote=<value>", "--track-memories"}},
		{[]string{"help"}, []string{"bleat — a git-native issue tracker", "bleat help <verb>"}},
		{[]string{"--help"}, []string{"bleat — a git-native issue tracker"}},
	}
	for _, tc := range cases {
		out, errb := &bytes.Buffer{}, &bytes.Buffer{}
		code := Run(tc.args, &Env{Stdout: out, Stderr: errb, Cwd: t.TempDir()})
		if code != 0 {
			t.Fatalf("%v: exit %d, stderr=%s", tc.args, code, errb.String())
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v: missing %q in stdout:\n%s", tc.args, want, out.String())
			}
		}
	}
}

func TestHelpUnknownTopicIsUsageError(t *testing.T) {
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	code := Run([]string{"help", "nonexistent"}, &Env{Stdout: out, Stderr: errb, Cwd: t.TempDir()})
	if code != 2 {
		t.Fatalf("help nonexistent: exit %d, want 2", code)
	}
	if !strings.Contains(errb.String(), `unknown help topic "nonexistent"`) {
		t.Fatalf("stderr = %q", errb.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout should be empty on usage error: %q", out.String())
	}
}

// TestHelpRegistryIntegrity pins the help surface against the flag allowlist
// and verb registry, so no new flag or verb can ship undiscoverable.
func TestHelpRegistryIntegrity(t *testing.T) {
	for v := range commands {
		if _, ok := helpEntries[v]; !ok {
			t.Errorf("verb %q has no help entry", v)
		}
	}
	for _, v := range []string{"version", "help"} {
		if _, ok := helpEntries[v]; !ok {
			t.Errorf("pseudo-verb %q has no help entry", v)
		}
	}
	documented := map[string]bool{}
	for topic, entry := range helpEntries {
		for _, name := range append(append([]string{}, entry.flags...), globalHelpFlags...) {
			if !knownFlags[name] {
				t.Errorf("help topic %q lists unknown flag %q", topic, name)
			}
			if _, ok := flagHelp[name]; !ok {
				t.Errorf("flag %q has no description", name)
			}
			documented[name] = true
		}
	}
	for name := range knownFlags {
		if canonicalName(name) != name {
			continue // alias spelling
		}
		if !documented[name] {
			t.Errorf("known flag %q is undiscoverable from help", name)
		}
	}
	for name := range flagHelp {
		if !knownFlags[name] {
			t.Errorf("flagHelp describes unknown flag %q", name)
		}
	}
}
