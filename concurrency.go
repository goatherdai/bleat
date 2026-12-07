package bleat

import (
	"time"

	"github.com/goatherdai/bleat/internal/store"
)

// Concurrency contract (bleat-cq5k):
//
// The facade Store is SAFE FOR CONCURRENT USE. A single sync.RWMutex serializes
// whole operations, not just individual file writes: a multi-step composition
// such as Create/Update/AddDep (load -> mutate -> save, plus reverse edges) is
// atomic with respect to other facade operations, and Index/Ready/List/Stats
// see a consistent snapshot of the whole .issues directory.
//
// internal/store remains the UNSYNCHRONIZED primitive: file writes are atomic
// (temp + fsync + rename + dir fsync), but its methods do not lock. It is used
// directly only by the single-threaded CLI; embedders must go through this
// facade. Future git-aware operations must run under the same facade lock (or
// be externally serialized) so a commit cannot race an issue write.

// The helpers below are the unlocked primitives called by the public methods
// and by compositions while the facade lock is already held. They MUST NOT be
// called without holding s.mu — calling a public locking method from inside a
// composition would self-deadlock (sync.RWMutex is not reentrant).
func (s *Store) config() (Config, error) { return s.s.Config() }

// writeStore resolves where writes go: the canonical store when managed, else
// the local store. Reads stay local (Index merges); writes redirect here so a
// canonical-managed store never dirties its checkout.
func (s *Store) writeStore() (*store.Store, error) { return s.s.WriteStore() }

func (s *Store) exists(id string) bool {
	ws, err := s.writeStore()
	if err != nil {
		return false
	}
	return ws.Exists(id)
}

func (s *Store) path(id string) string {
	ws, err := s.writeStore()
	if err != nil {
		return s.s.Path(id)
	}
	return ws.Path(id)
}

func (s *Store) load(id string) (*Issue, error) {
	ws, err := s.writeStore()
	if err != nil {
		return nil, err
	}
	return ws.Load(id)
}

func (s *Store) loadAll() ([]*Issue, error) { return s.s.LoadAll() }

func (s *Store) save(i *Issue) error { return s.s.Save(i) }

func (s *Store) newID(prefix string) (string, error) { return s.s.NewID(prefix) }

func (s *Store) claim(i *Issue, actor string, now time.Time) error {
	return s.s.Claim(i, actor, now)
}

func (s *Store) index() (*Index, error) {
	return s.s.Index()
}
