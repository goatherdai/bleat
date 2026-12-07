package bleat

import (
	"fmt"
	"time"
)

// DepResult reports the ACHIEVED outcome of a dep add/remove, matching the
// CLI's dep envelope: Type is the normalized dep type, Action is
// added|removed|unchanged (a duplicate add or an absent remove is unchanged,
// not an error). Render it with DepActionJSON(id, target, res.Type, res.Action).
type DepResult struct {
	Type   string
	Action string
}

// AddDep composes the `bleat dep add` policy: load the dependent, default and
// normalize the type, refuse a nonexistent target ("unknown dependency
// target: %s"), then add the edge once — a duplicate is "unchanged" and writes
// nothing. Only an achieved add bumps UpdatedAt and saves.
func (s *Store) AddDep(id, target, typ, actor string, now time.Time) (DepResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	iss, err := s.load(id)
	if err != nil {
		return DepResult{}, err
	}
	if typ == "" {
		typ = DepBlocks
	}
	typ = NormalizeDepType(typ)
	if !s.exists(target) {
		return DepResult{}, fmt.Errorf("unknown dependency target: %s", target)
	}
	action := "unchanged"
	if iss.AddDependency(Dependency{
		DependsOnID: target, Type: typ,
		CreatedAt: NewT(now), CreatedBy: actor,
	}) {
		action = "added"
		iss.UpdatedAt = NewT(now)
		if err := s.save(iss); err != nil {
			return DepResult{}, err
		}
	}
	if action == "added" {
		if err := s.commitWrite("bleat: dep add " + id); err != nil {
			return DepResult{}, err
		}
	}
	return DepResult{Type: typ, Action: action}, nil
}

// RemoveDep composes the `bleat dep remove` policy: an empty type removes
// edges to the target of ANY type; a given type is normalized and filters the
// removal. An absent edge is "unchanged" and writes nothing. The reported
// Type is the normalized input (empty normalizes to blocks), exactly as the
// CLI renders it.
func (s *Store) RemoveDep(id, target, typ string, now time.Time) (DepResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	iss, err := s.load(id)
	if err != nil {
		return DepResult{}, err
	}
	rmType := typ
	if rmType != "" {
		rmType = NormalizeDepType(rmType)
	}
	renderType := NormalizeDepType(typ)
	action := "unchanged"
	if iss.RemoveDependency(target, rmType) {
		action = "removed"
		iss.UpdatedAt = NewT(now)
		if err := s.save(iss); err != nil {
			return DepResult{}, err
		}
	}
	if action == "removed" {
		if err := s.commitWrite("bleat: dep remove " + id); err != nil {
			return DepResult{}, err
		}
	}
	return DepResult{Type: renderType, Action: action}, nil
}
