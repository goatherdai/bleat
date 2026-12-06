package cli

import "testing"

// withModuleVersion swaps the build-info version source for a test and restores
// it afterwards, so the fallback branches are exercised deterministically.
func withModuleVersion(t *testing.T, v string) {
	t.Helper()
	old := moduleVersion
	moduleVersion = func() string { return v }
	t.Cleanup(func() { moduleVersion = old })
}

// withStamp sets the ldflags-stamped variables for a test and restores them.
func withStamp(t *testing.T, ver, com, dt string) {
	t.Helper()
	ov, oc, od := version, commit, date
	version, commit, date = ver, com, dt
	t.Cleanup(func() { version, commit, date = ov, oc, od })
}

// Default (working-tree) build: no ldflags stamp and no build-info version, so
// the output stays exactly the documented contract.
func TestVersionStringDefault(t *testing.T) {
	withModuleVersion(t, "")
	if got, want := versionString(), "bleat version 0.1.0"; got != want {
		t.Fatalf("default version = %q, want %q", got, want)
	}
}

// Release build via -ldflags: version is the v-less tag and commit/date are
// appended. This pins the exact shape .github/workflows/release-please.yml
// produces (it stamps ${TAG_NAME#v}) and the shape documented in docs/API.md:
// `bleat version <ver>[ (<commit> <date>)]`.
func TestVersionStringStamped(t *testing.T) {
	withModuleVersion(t, "")
	withStamp(t, "0.2.0", "abc1234", "2026-01-02T03:04:05Z")
	if got, want := versionString(), "bleat version 0.2.0 (abc1234 2026-01-02T03:04:05Z)"; got != want {
		t.Fatalf("stamped version = %q, want %q", got, want)
	}
}

// `go install ...@vX` build: no ldflags, but build info carries a real module
// version, so the reported version tracks releases instead of freezing.
func TestVersionStringInstalledFallback(t *testing.T) {
	withModuleVersion(t, "0.3.1")
	if got, want := versionString(), "bleat version 0.3.1"; got != want {
		t.Fatalf("installed fallback version = %q, want %q", got, want)
	}
}

// An explicit ldflags stamp wins over any build-info module version.
func TestVersionStringLdflagsWinsOverBuildInfo(t *testing.T) {
	withModuleVersion(t, "0.9.9")
	withStamp(t, "0.2.0", "none", "unknown")
	if got, want := versionString(), "bleat version 0.2.0"; got != want {
		t.Fatalf("ldflags version = %q, want %q", got, want)
	}
}

// moduleVersionFrom filters devel/pre-tag/post-tag pseudo-versions (fallback
// OFF) and strips the leading v from a real tag (fallback ON).
func TestModuleVersionFrom(t *testing.T) {
	cases := map[string]string{
		"":        "",
		"(devel)": "",
		// pre-tag pseudo-versions: no tag before, or a prerelease tag before.
		"v0.0.0-20261206000000-abcdef123456":   "",
		"v0.3.0-0.20261206000000-abcdef123456": "",
		// post-tag pseudo-versions: vX.Y.(Z+1)-0.<ts>-<hash> from @main/@sha.
		"v0.3.1-0.20261206000000-abcdef123456":    "",
		"v1.2.1-0.20261206000000-abcdef123456":    "",
		"v1.2.0-rc.0.20261206000000-abcdef123456": "",
		// +dirty build metadata must not hide the pseudo-version tail
		// (bleat-9gcw): an unclean working-tree build still falls back.
		"v0.0.0-20261206000000-abcdef123456+dirty":   "",
		"v0.3.1-0.20261206000000-abcdef123456+dirty": "",
		// real releases keep the v-less tag.
		"v0.3.1":      "0.3.1",
		"0.3.1":       "0.3.1",
		"v1.2.0-rc.1": "1.2.0-rc.1",
		// build metadata on a real tag is stripped, not treated as a
		// pseudo-version: +incompatible (v2+ module) and a dirty release tree.
		"v1.2.0+incompatible": "1.2.0",
		"v0.3.1+dirty":        "0.3.1",
	}
	for in, want := range cases {
		if got := moduleVersionFrom(in); got != want {
			t.Errorf("moduleVersionFrom(%q) = %q, want %q", in, got, want)
		}
	}
}
