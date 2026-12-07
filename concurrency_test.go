package bleat

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func concurrentStore(t *testing.T) *Store {
	t.Helper()
	s, err := Init(t.TempDir(), "tst")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func drainErrors(t *testing.T, errs <-chan error) {
	t.Helper()
	for err := range errs {
		t.Errorf("concurrent operation failed: %v", err)
	}
}

func TestConcurrentCreateUpdateClose(t *testing.T) {
	s := concurrentStore(t)
	const n = 20
	now := time.Now()

	// Create concurrently: ids must be unique and every issue must land.
	ids := make(chan string, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			iss, err := s.Create(CreateSpec{Title: fmt.Sprintf("issue-%02d", i)}, now)
			if err != nil {
				errs <- err
				return
			}
			ids <- iss.ID
		}(i)
	}
	wg.Wait()
	close(ids)
	close(errs)
	drainErrors(t, errs)

	all := make([]string, 0, n)
	for id := range ids {
		all = append(all, id)
	}
	if len(all) != n {
		t.Fatalf("created %d issues, want %d", len(all), n)
	}
	seen := map[string]bool{}
	for _, id := range all {
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
	}

	// Concurrent updates on distinct issues must all survive.
	updErrs := make(chan error, n)
	for _, id := range all {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			title := "updated-" + id
			if _, err := s.Update(id, UpdateSpec{Title: &title}, now); err != nil {
				updErrs <- err
			}
		}(id)
	}
	wg.Wait()
	close(updErrs)
	drainErrors(t, updErrs)

	loaded, err := s.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, iss := range loaded {
		if iss.Title != "updated-"+iss.ID {
			t.Errorf("%s title = %q, want updated-%s", iss.ID, iss.Title, iss.ID)
		}
	}

	// Concurrent close: one atomic write per issue, no lost updates.
	closeErrs := make(chan error, n)
	for _, id := range all {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			iss, err := s.Load(id)
			if err != nil {
				closeErrs <- err
				return
			}
			if err := s.CloseIssue(iss, "done", now); err != nil {
				closeErrs <- err
			}
		}(id)
	}
	wg.Wait()
	close(closeErrs)
	drainErrors(t, closeErrs)

	st, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Total != n || st.Closed != n {
		t.Fatalf("stats = %+v, want total=%d closed=%d", st, n, n)
	}
}

func TestConcurrentCommentsSameIssue(t *testing.T) {
	s := concurrentStore(t)
	iss, err := s.Create(CreateSpec{Title: "shared"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.AddComment(iss, "agent", fmt.Sprintf("comment-%02d", i), time.Now())
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	drainErrors(t, errs)

	got, err := s.Load(iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Comments) != n {
		t.Fatalf("comments = %d, want %d", len(got.Comments), n)
	}
	seen := map[string]bool{}
	for _, c := range got.Comments {
		if seen[c.Text] {
			t.Fatalf("duplicate comment %q", c.Text)
		}
		seen[c.Text] = true
	}
	for i := 0; i < n; i++ {
		if !seen[fmt.Sprintf("comment-%02d", i)] {
			t.Fatalf("comment-%02d lost", i)
		}
	}
}

func TestIndexSnapshotDuringWrites(t *testing.T) {
	s := concurrentStore(t)
	errs := make(chan error, 64)
	var wg sync.WaitGroup

	// Writer: create then close repeatedly while readers scan the store.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			iss, err := s.Create(CreateSpec{Title: fmt.Sprintf("w-%02d", i)}, time.Now())
			if err != nil {
				errs <- err
				return
			}
			if err := s.CloseIssue(iss, "done", time.Now()); err != nil {
				errs <- err
				return
			}
		}
	}()

	// Readers: every snapshot must be internally consistent. RLock excludes
	// writers for the whole scan, so no partially written set is observable.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				ix, err := s.Index()
				if err != nil {
					errs <- err
					return
				}
				// Derive stats from the SAME snapshot: two separate facade
				// calls could legitimately observe different writes.
				st := ix.ComputeStats()
				if len(ix.Issues) != st.Total {
					errs <- fmt.Errorf("index %d issues vs stats total %d", len(ix.Issues), st.Total)
					return
				}
				if st.Total != st.Open+st.InProgress+st.Closed {
					errs <- fmt.Errorf("inconsistent stats: %+v", st)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	drainErrors(t, errs)
}
