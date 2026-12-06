package store_test

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/goatherdai/billy/internal/store"
)

// synthCount mirrors the real yaah export size the spike measures against.
const synthCount = 664

var words = strings.Fields("cache dolt proposal settle dispatch supervisor trace bead worktree janitor lease " +
	"heartbeat transcript checkpoint rollback conflict journal idempotent reconcile predicate bounded " +
	"envelope marker route page window zoom transcript spool quarantine retention registry")

// synthIssueText builds a description of roughly the real 2.7KB average.
func synthIssueText(r *rand.Rand, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(words[r.Intn(len(words))])
		if i%12 == 11 {
			b.WriteString("\n")
		} else {
			b.WriteString(" ")
		}
	}
	return b.String()
}

// synthStore generates a realistic 664-issue database in dir.
func synthStore(tb testing.TB, dir string) *store.Store {
	tb.Helper()
	s, err := store.Init(dir, "synth")
	if err != nil {
		tb.Fatalf("init: %v", err)
	}
	r := rand.New(rand.NewSource(42))
	ids := make([]string, 0, synthCount)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for n := 0; n < synthCount; n++ {
		id := fmt.Sprintf("synth-%04d", n)
		ids = append(ids, id)
		iss := &store.Issue{
			ID:          id,
			Title:       fmt.Sprintf("Synthetic issue %d about %s", n, synthIssueText(r, 6)),
			Description: synthIssueText(r, 380),
			Status:      store.StatusOpen,
			Priority:    r.Intn(5),
			IssueType:   []string{"task", "bug", "feature"}[r.Intn(3)],
			CreatedAt:   store.NewT(now.Add(time.Duration(n) * time.Minute)),
			CreatedBy:   []string{"greg", "bob", "carol"}[r.Intn(3)],
			UpdatedAt:   store.NewT(now.Add(time.Duration(n) * time.Minute)),
		}
		if n%3 == 0 {
			iss.Status = store.StatusClosed
			iss.ClosedAt = store.NewT(now.Add(time.Duration(n) * time.Hour))
			iss.CloseReason = "Closed"
		}
		for l := 0; l < 2+r.Intn(3); l++ {
			iss.Labels = append(iss.Labels, []string{"spike", "store", "cli", "p2", "ui"}[r.Intn(5)])
		}
		for d := 0; d < r.Intn(3); d++ {
			target := ids[r.Intn(len(ids))]
			if target != id {
				iss.AddDependency(store.Dependency{DependsOnID: target, Type: store.DepBlocks, CreatedAt: iss.CreatedAt, CreatedBy: "greg"})
			}
		}
		for c := 0; c < r.Intn(3); c++ {
			iss.Comments = append(iss.Comments, store.Comment{
				ID:        store.NewUUID(),
				Author:    "greg",
				Text:      synthIssueText(r, 20),
				CreatedAt: iss.CreatedAt,
			})
		}
		if err := s.Save(iss); err != nil {
			tb.Fatalf("save %s: %v", id, err)
		}
	}
	return s
}

func median(d []time.Duration) time.Duration {
	sort.Slice(d, func(a, b int) bool { return d[a] < d[b] })
	return d[len(d)/2]
}

// TestLatencyReport is the spike's cache decision evidence: cold full-scan
// list and ready over a 664-issue store.
func TestLatencyReport(t *testing.T) {
	if testing.Short() {
		t.Skip("latency probe skipped in -short")
	}
	s := synthStore(t, filepath.Join(t.TempDir(), ".issues"))
	issues, err := s.LoadAll()
	if err != nil {
		t.Fatalf("loadall: %v", err)
	}
	total := 0
	for _, i := range issues {
		total += len(store.StoredBytes(i))
	}
	t.Logf("store: %d issues, %.1f KiB total, %.2f KiB avg", len(issues), float64(total)/1024, float64(total)/1024/float64(len(issues)))

	var listD, readyD []time.Duration
	for run := 0; run < 7; run++ {
		start := time.Now()
		iss, err := s.LoadAll()
		if err != nil {
			t.Fatalf("loadall: %v", err)
		}
		ix := store.NewIndex(iss)
		got := ix.List(store.Filter{})
		listD = append(listD, time.Since(start))
		if len(got) != synthCount {
			t.Fatalf("list returned %d, want %d", len(got), synthCount)
		}

		start = time.Now()
		iss, err = s.LoadAll()
		if err != nil {
			t.Fatalf("loadall: %v", err)
		}
		ix = store.NewIndex(iss)
		_ = ix.Ready()
		readyD = append(readyD, time.Since(start))
	}
	t.Logf("cold full-scan list:  median %s (min %s, max %s)", median(listD), minDur(listD), maxDur(listD))
	t.Logf("cold full-scan ready: median %s (min %s, max %s)", median(readyD), minDur(readyD), maxDur(readyD))
	if median(listD) > 500*time.Millisecond {
		t.Fatalf("list median %s exceeds the 500ms cache-decision budget", median(listD))
	}
}

func minDur(d []time.Duration) time.Duration {
	m := d[0]
	for _, x := range d {
		if x < m {
			m = x
		}
	}
	return m
}

func maxDur(d []time.Duration) time.Duration {
	m := d[0]
	for _, x := range d {
		if x > m {
			m = x
		}
	}
	return m
}

func BenchmarkFullScanList(b *testing.B) {
	s := synthStore(b, filepath.Join(b.TempDir(), ".issues"))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		iss, err := s.LoadAll()
		if err != nil {
			b.Fatalf("loadall: %v", err)
		}
		store.NewIndex(iss).List(store.Filter{})
	}
}

func BenchmarkFullScanReady(b *testing.B) {
	s := synthStore(b, filepath.Join(b.TempDir(), ".issues"))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		iss, err := s.LoadAll()
		if err != nil {
			b.Fatalf("loadall: %v", err)
		}
		store.NewIndex(iss).Ready()
	}
}
