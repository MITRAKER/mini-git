package merge

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/MITRAKER/mini-git/internal/history"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/quote"
)

// Trees builds the result of merging two snapshots with a common base.
// Paths changed on one side are taken directly. Regular files edited on
// both sides can be combined when their text edits do not overlap.
func Trees(store *object.Store, base, ours, theirs map[string]history.File) (map[string]history.File, error) {
	paths := make(map[string]bool, len(ours)+len(theirs))
	for name := range ours {
		paths[name] = true
	}
	for name := range theirs {
		paths[name] = true
	}
	result := make(map[string]history.File, len(paths))
	var conflicts []string
	for name := range paths {
		f, err := chooseFile(store, base[name], ours[name], theirs[name])
		switch {
		case errors.Is(err, errConflict):
			conflicts = append(conflicts, quote.Path(name))
		case err != nil:
			return nil, fmt.Errorf("cannot merge %s: %w", quote.Path(name), err)
		case f.Mode != 0:
			result[name] = f
		}
	}
	conflicts = append(conflicts, directoryConflicts(result)...)
	if len(conflicts) != 0 {
		sort.Strings(conflicts)
		return nil, fmt.Errorf("merge conflicts detected. Working tree and index left unchanged.\n\t%s", strings.Join(conflicts, "\n\t"))
	}
	return result, nil
}

var errConflict = errors.New("merge conflict")

func chooseFile(store *object.Store, base, ours, theirs history.File) (history.File, error) {
	switch {
	case ours == theirs || theirs == base:
		return ours, nil
	case ours == base:
		return theirs, nil
	case !regular(base) || !regular(ours) || !regular(theirs):
		return history.File{}, errConflict
	}
	mode := ours.Mode
	if ours.Mode == base.Mode {
		mode = theirs.Mode
	}
	hash, err := chooseContent(store, base.Hash, ours.Hash, theirs.Hash)
	return history.File{Mode: mode, Hash: hash}, err
}

func regular(f history.File) bool { return f.Mode == index.ModeFile || f.Mode == index.ModeExecutable }

func directoryConflicts(files map[string]history.File) []string {
	conflicts := map[string]bool{}
	for name := range files {
		for dir := name; strings.Contains(dir, "/"); {
			dir = dir[:strings.LastIndexByte(dir, '/')]
			if _, exists := files[dir]; exists {
				conflicts[quote.Path(dir)] = true
			}
		}
	}
	paths := make([]string, 0, len(conflicts))
	for name := range conflicts {
		paths = append(paths, name)
	}
	return paths
}
