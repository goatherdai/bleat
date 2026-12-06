package store_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/goatherdai/billy/internal/store"
)

// wavebIndex builds a fixture set: titles, one description-only mention, a
// closed issue whose title matches, and an id that matches.
func wavebIndex(n int) *store.Index {
	issues := []*store.Issue{
		{ID: "spike-a", Title: "Fix Widget Crash", Status: store.StatusOpen, Priority: 2, Labels: []string{"bug"}},
		{ID: "spike-b", Title: "Unrelated", Description: "mentions widget only here", Status: store.StatusOpen, Priority: 2},
		{ID: "spike-widget", Title: "Another", Status: store.StatusInProgress, Priority: 2},
		{ID: "spike-c", Title: "widget cleanup", Status: store.StatusClosed, Priority: 2, Labels: []string{"chore"}},
	}
	for i := 0; i < n; i++ {
		issues = append(issues, &store.Issue{
			ID: fmt.Sprintf("spike-f%02d", i), Title: fmt.Sprintf("widget filler %02d", i),
			Status: store.StatusOpen, Priority: 2,
		})
	}
	for _, i := range issues {
		i.Normalize()
	}
	return store.NewIndex(issues)
}

func TestSearchMatchesTitleAndIDOnly(t *testing.T) {
	ix := wavebIndex(0)
	got := ix.Search("WIDGET", store.Filter{}, 0)
	ids := map[string]bool{}
	for _, i := range got {
		ids[i.ID] = true
	}
	for _, want := range []string{"spike-a", "spike-widget", "spike-c"} {
		if !ids[want] {
			t.Errorf("search missed %s (case-insensitive title/id match)", want)
		}
	}
	if ids["spike-b"] {
		t.Error("search matched a description-only word")
	}
	if len(got) != 3 {
		t.Errorf("search returned %d issues, want 3: %v", len(got), ids)
	}
}

func TestSearchFiltersAndLimit(t *testing.T) {
	ix := wavebIndex(60)
	if got := ix.Search("widget", store.Filter{}, 0); len(got) != 63 {
		t.Fatalf("uncapped search = %d, want 63", len(got))
	}
	if got := ix.Search("widget", store.Filter{}, 50); len(got) != 50 {
		t.Fatalf("default-capped search = %d, want 50", len(got))
	}
	closed := ix.Search("widget", store.Filter{Statuses: []string{store.StatusClosed}}, 0)
	if len(closed) != 1 || closed[0].ID != "spike-c" {
		t.Fatalf("status filter = %v", closed)
	}
	labelled := ix.Search("widget", store.Filter{Labels: []string{"bug"}}, 0)
	if len(labelled) != 1 || labelled[0].ID != "spike-a" {
		t.Fatalf("label filter = %v", labelled)
	}
	if got := ix.Search("  ", store.Filter{}, 0); len(got) != 0 {
		t.Fatalf("blank query matched %d", len(got))
	}
}

func TestDoctorCleanStoreIsHealthy(t *testing.T) {
	s := wavebStore(t)
	iss := &store.Issue{ID: "spike-ok", Title: "Fine", Status: store.StatusOpen, Priority: 2}
	iss.Normalize()
	if err := s.Save(iss); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Doctor()
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	if !rep.Healthy || rep.Failed() != 0 {
		t.Fatalf("clean store not healthy: %+v", rep.Checks)
	}
	for _, c := range rep.Checks {
		if c.Status == store.CheckWarn {
			t.Errorf("clean store warned: %s: %s", c.Name, c.Details)
		}
	}
	js := store.DoctorJSON(rep)
	if !contains(js, `{"checks":[`) || !contains(js, `"healthy":true`) ||
		!contains(js, `"schema_version":1`) || !contains(js, `"name":"config","status":"ok"`) {
		t.Fatalf("doctor json = %s", js)
	}
}

func TestDoctorDetectsSeededDefects(t *testing.T) {
	s := wavebStore(t)
	// malformed file
	writeRaw(t, s.Dir, "spike-bad.json", "{not json")
	// id/file mismatch + prefix mismatch
	writeRaw(t, s.Dir, "spike-mismatch.json",
		`{"id":"other-id","title":"x","status":"open","priority":2}`)
	// dangling dep target
	writeRaw(t, s.Dir, "spike-dangle.json",
		`{"id":"spike-dangle","title":"x","status":"open","priority":2,`+
			`"dependencies":[{"depends_on_id":"spike-gone","type":"blocks"}]}`)
	// duplicate edges (Load would normalise these away; doctor reads raw)
	writeRaw(t, s.Dir, "spike-dupe.json",
		`{"id":"spike-dupe","title":"x","status":"open","priority":2,`+
			`"dependencies":[{"depends_on_id":"spike-dangle","type":"blocks"},`+
			`{"depends_on_id":"spike-dangle","type":"blocks"}]}`)
	// unmodeled field census
	writeRaw(t, s.Dir, "spike-extra.json",
		`{"id":"spike-extra","title":"x","status":"open","priority":2,"due_at":"2027-01-01T00:00:00Z"}`)

	rep, err := s.Doctor()
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	if rep.Healthy {
		t.Fatal("doctor reported a defective store healthy")
	}
	status := map[string]string{}
	details := map[string]string{}
	for _, c := range rep.Checks {
		status[c.Name] = c.Status
		details[c.Name] = c.Details
	}
	for name, want := range map[string]string{
		"issues": store.CheckFail, "issue_ids": store.CheckFail, "prefix": store.CheckFail,
		"dependencies": store.CheckWarn,
	} {
		if status[name] != want {
			t.Errorf("check %s = %q, want %q (%s)", name, status[name], want, details[name])
		}
	}
	if !contains(details["dependencies"], "dangling") || !contains(details["dependencies"], "duplicate") {
		t.Errorf("dependency details missing both findings: %q", details["dependencies"])
	}
	if !contains(details["unknown_fields"], "due_at(1)") {
		t.Errorf("unknown-field census = %q", details["unknown_fields"])
	}
}

func TestDoctorWarnsOnTrackedMemories(t *testing.T) {
	s := wavebStore(t)
	// Remove the default gitignore line to simulate memories that would be
	// committed while track_memories is unset.
	writeRaw(t, s.Dir, store.GitignoreName, ".*.tmp\n")
	if _, _, err := s.Remember("note", "note", nowForTest()); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Doctor()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rep.Checks {
		if c.Name == "memories" {
			if c.Status != store.CheckWarn {
				t.Fatalf("memories check = %q, want warn", c.Status)
			}
			if !rep.Healthy {
				t.Fatal("a warn must not make doctor unhealthy")
			}
			return
		}
	}
	t.Fatal("doctor has no memories check")
}

func contains(haystack, needle string) bool {
	if len(needle) > len(haystack) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// writeRaw seeds a raw file into the store directory.
func writeRaw(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
}

func nowForTest() time.Time { return time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) }
