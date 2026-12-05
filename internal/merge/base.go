// Package merge plans a two-parent merge before the worktree is changed.
package merge

import (
	"errors"
	"fmt"

	"github.com/MITRAKER/mini-git/internal/history"
	"github.com/MITRAKER/mini-git/internal/object"
)

// Base returns the best common ancestor of two commits. It refuses unrelated
// histories or multiple best bases, which would need a merged virtual base.
func Base(store *object.Store, ours, theirs object.Hash) (object.Hash, error) {
	if ours == theirs {
		return ours, nil
	}
	left, err := history.Reachable(store, []object.Hash{ours})
	if err != nil {
		return object.Hash{}, err
	}
	if left[theirs] {
		return theirs, nil
	}
	common, older, err := commonCommits(store, left, ours, theirs)
	if err != nil {
		return object.Hash{}, err
	}
	var bases []object.Hash
	for h := range common {
		if !older[h] {
			bases = append(bases, h)
		}
	}
	switch len(bases) {
	case 0:
		return object.Hash{}, errors.New("refusing to merge unrelated histories")
	case 1:
		return bases[0], nil
	}
	return object.Hash{}, errors.New("multiple best merge bases require a virtual merge base")
}

// A common commit's parents are common too. Marking those parents removes
// every ancestor of a better base, irrespective of commit dates.
func commonCommits(store *object.Store, left map[object.Hash]bool, ours, theirs object.Hash) (common, older map[object.Hash]bool, err error) {
	w, err := history.NewWalker(store, []object.Hash{theirs})
	if err != nil {
		return nil, nil, err
	}
	common, older = map[object.Hash]bool{}, map[object.Hash]bool{}
	for range history.MaxWalk + 1 {
		h, c, ok, err := w.Next()
		switch {
		case err != nil:
			return nil, nil, err
		case !ok:
			return common, older, nil
		case h == ours:
			return map[object.Hash]bool{ours: true}, nil, nil // a fast-forward
		case !left[h]:
			continue
		}
		common[h] = true
		for _, p := range c.Parents {
			older[p] = true
		}
	}
	return nil, nil, fmt.Errorf("history has more than %d commits", history.MaxWalk)
}
