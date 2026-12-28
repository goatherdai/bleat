package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

// assertAlphaDeep verifies every JSON object at every nesting level has its
// members in alphabetical order, so the github envelopes' TOP-LEVEL members and
// their nested actions/results are both pinned (map marshaling sorts keys; this
// catches an ordered-struct or append-order regression).
func assertAlphaDeep(t *testing.T, raw string) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	var walk func()
	walk = func() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("token: %v", err)
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return
		}
		switch d {
		case '{':
			var keys []string
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					t.Fatalf("key: %v", err)
				}
				keys = append(keys, kt.(string))
				walk()
			}
			if _, err := dec.Token(); err != nil {
				t.Fatalf("close obj: %v", err)
			}
			if !sort.StringsAreSorted(keys) {
				t.Fatalf("object keys not alphabetical: %v\n%s", keys, raw)
			}
		case '[':
			for dec.More() {
				walk()
			}
			if _, err := dec.Token(); err != nil {
				t.Fatalf("close arr: %v", err)
			}
		}
	}
	walk()
}

// TestGithubEnvelopesAlphabetical pins the github dry-run and apply envelopes
// (top level and nested action/result objects) with the assertAlphabetical
// harness plus a deep walker.
func TestGithubEnvelopesAlphabetical(t *testing.T) {
	h := newHarness(t)
	h.initStore(t)
	createIssue(t, h, "One")

	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/widget/issues", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1,"number":1,"html_url":"https://github.com/acme/widget/issues/1","state":"open","title":"One","body":"","labels":[]}`))
			return
		}
		_, _ = w.Write([]byte("[]"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("BLEAT_GITHUB_API_BASE", srv.URL)
	t.Setenv("GITHUB_TOKEN", "x")

	dry := h.mustRun(t, "github", "push", "--dry-run", "--repo", "acme/widget", "--json")
	assertAlphabetical(t, dry)
	assertAlphaDeep(t, dry)

	apply := h.mustRun(t, "github", "push", "--repo", "acme/widget", "--json")
	assertAlphabetical(t, apply)
	assertAlphaDeep(t, apply)

	// The pull envelopes (M7) obey the same rule: dry-run and apply, with
	// nested actions/results/conflicts all alphabetical.
	mux2 := http.NewServeMux()
	mux2.HandleFunc("/repos/acme/widget/issues", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1,"number":1,"html_url":"https://github.com/acme/widget/issues/1","state":"open","title":"One","body":"","labels":[]}`))
	})
	srv2 := httptest.NewServer(mux2)
	defer srv2.Close()
	t.Setenv("BLEAT_GITHUB_API_BASE", srv2.URL)

	pdry := h.mustRun(t, "github", "pull", "--dry-run", "--repo", "acme/widget", "--json")
	assertAlphabetical(t, pdry)
	assertAlphaDeep(t, pdry)

	papply := h.mustRun(t, "github", "pull", "--repo", "acme/widget", "--json")
	assertAlphabetical(t, papply)
	assertAlphaDeep(t, papply)
}
