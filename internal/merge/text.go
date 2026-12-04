package merge

import (
	"bytes"
	"fmt"

	"github.com/MITRAKER/mini-git/internal/diff"
	"github.com/MITRAKER/mini-git/internal/object"
)

// Bound the work of comparing three versions of one text file.
const maxText = 8 << 20

func chooseContent(store *object.Store, base, ours, theirs object.Hash) (object.Hash, error) {
	switch {
	case ours == theirs || theirs == base:
		return ours, nil
	case ours == base:
		return theirs, nil
	}
	var texts [3][]byte
	for i, h := range [3]object.Hash{base, ours, theirs} {
		typ, data, err := store.Read(h)
		if err != nil {
			return object.Hash{}, err
		}
		if typ != object.Blob {
			return object.Hash{}, fmt.Errorf("%s is %s, expected a blob", h, typ)
		}
		if len(data) > maxText || bytes.IndexByte(data, 0) != -1 {
			return object.Hash{}, errConflict
		}
		texts[i] = data
	}
	combined, err := combineText(texts[0], texts[1], texts[2])
	if err != nil {
		return object.Hash{}, err
	}
	return store.Write(object.Blob, combined)
}

type edit struct {
	start       int
	end         int
	replacement []byte
}

func textEdits(base, side []byte) ([]edit, error) {
	changes, err := diff.Lines(base, side)
	if err != nil {
		return nil, err
	}
	lines := bytes.SplitAfter(side, []byte("\n"))
	edits := make([]edit, 0, len(changes))
	for _, c := range changes {
		data := bytes.Join(lines[c.New:c.New+c.Inserted], nil)
		edits = append(edits, edit{start: c.Old, end: c.Old + c.Deleted, replacement: data})
	}
	return edits, nil
}

func combineText(base, ours, theirs []byte) ([]byte, error) {
	a, err := textEdits(base, ours)
	if err != nil {
		return nil, err
	}
	b, err := textEdits(base, theirs)
	if err != nil {
		return nil, err
	}
	lines := bytes.SplitAfter(base, []byte("\n"))
	var result bytes.Buffer
	pos := 0
	for range len(a) + len(b) {
		if len(a) == 0 && len(b) == 0 {
			break
		}
		var next edit
		next, a, b, err = nextEdit(a, b)
		if err != nil {
			return nil, err
		}
		result.Write(bytes.Join(lines[pos:next.start], nil))
		result.Write(next.replacement)
		pos = next.end
	}
	result.Write(bytes.Join(lines[pos:], nil))
	return result.Bytes(), nil
}

func nextEdit(a, b []edit) (next edit, remainingA, remainingB []edit, err error) {
	switch {
	case len(b) == 0:
		return a[0], a[1:], b, nil
	case len(a) == 0:
		return b[0], a, b[1:], nil
	case a[0].start < b[0].start && a[0].end <= b[0].start:
		return a[0], a[1:], b, nil
	case b[0].start < a[0].start && b[0].end <= a[0].start:
		return b[0], a, b[1:], nil
	case a[0].start == b[0].start && a[0].end == b[0].end && bytes.Equal(a[0].replacement, b[0].replacement):
		return a[0], a[1:], b[1:], nil
	}
	return edit{}, a, b, errConflict
}
