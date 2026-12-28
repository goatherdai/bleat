package bleat

import (
	"fmt"
	"time"
)

// AddDep composes the `bleat dep add` policy: load the dependent, default and
// validate the type, refuse a nonexistent target ("unknown dependency
// target: %s"), then add the edge once — a duplicate is "unchanged" and writes
// nothing. Only an achieved add bumps UpdatedAt and saves. DepResult reports
// the ACTUAL edge type involved (the existing edge's type on an unchanged
// duplicate), never a filter echo. Render it with DepActionResultJSON.
func (s *Store) AddDep(id, target, typ, actor string, now time.Time) (DepResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	iss, err := s.load(id)
	if err != nil {
		return DepResult{}, err
	}
	typ, err = ValidateDepType(typ)
	if err != nil {
		return DepResult{}, err
	}
	if !s.exists(target) {
		return DepResult{}, fmt.Errorf("unknown dependency target: %s", target)
	}
	// A duplicate edge to the same target is unchanged; report the type the
	// store actually holds, not the type that was requested.
	if existing := DepEdgeType(iss, target); existing != "" {
		return DepResult{Type: existing, Action: "unchanged"}, nil
	}
	iss.AddDependency(Dependency{
		DependsOnID: target, Type: typ,
		CreatedAt: NewT(now), CreatedBy: actor,
	})
	iss.UpdatedAt = NewT(now)
	if err := s.save(iss); err != nil {
		return DepResult{}, err
	}
	if err := s.commitWrite("bleat: dep add " + id); err != nil {
		return DepResult{}, err
	}
	return DepResult{Type: typ, Types: []string{typ}, Action: "added"}, nil
}

// RemoveDep composes the `bleat dep remove` policy: an empty type removes
// edges to the target of ANY type; a given type is validated, normalized and
// filters the removal. An absent edge is "unchanged" and writes nothing.
// DepResult reports the ACTUAL removed edge type(s), not the defaulted `blocks`
// filter: with one type involved `Type` names it, with several `Types` lists
// them, and an absent any-type remove carries neither.
func (s *Store) RemoveDep(id, target, typ string, now time.Time) (DepResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	iss, err := s.load(id)
	if err != nil {
		return DepResult{}, err
	}
	rmType := ""
	if typ != "" {
		rmType, err = ValidateDepType(typ)
		if err != nil {
			return DepResult{}, err
		}
	}
	types := DepTypesToRemove(iss, target, rmType)
	if len(types) == 0 {
		return DepResult{Type: rmType, Action: "unchanged"}, nil
	}
	iss.RemoveDependency(target, rmType)
	iss.UpdatedAt = NewT(now)
	if err := s.save(iss); err != nil {
		return DepResult{}, err
	}
	if err := s.commitWrite("bleat: dep remove " + id); err != nil {
		return DepResult{}, err
	}
	res := DepResult{Types: types, Action: "removed"}
	if len(types) == 1 {
		res.Type = types[0]
	}
	return res, nil
}
