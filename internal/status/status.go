// Package status works out what `mgit status` reports by comparing three
// snapshots of the project:
//
//	HEAD (last commit)  <->  index (staging area)  <->  working tree (disk)
//	   "Changes to be committed"   "Changes not staged for commit"
//
// plus the files on disk that the index does not know about ("untracked"),
// and, if you ask, the ones that the ignore rules hide ("ignored").
package status

import (
	"fmt"
	"os"
	"sort"

	"github.com/MITRAKER/mini-git/internal/history"
	"github.com/MITRAKER/mini-git/internal/ignore"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/untracked"
)

// Status codes, the same letters `git status --short` prints.
const (
	Unchanged   byte = ' '
	Added       byte = 'A'
	Modified    byte = 'M'
	Deleted     byte = 'D'
	TypeChanged byte = 'T' // a file became a symbolic link, or the other way round
)

// Change is one tracked path that differs somewhere.
type Change struct {
	Path     string
	Staged   byte // HEAD vs index
	Unstaged byte // index vs working tree
}

// UntrackedMode says which untracked files status lists (git status
// -u<mode>).
type UntrackedMode uint8

// The untracked modes.
const (
	// NormalUntracked lists a folder that holds no tracked file once, as
	// "folder/" (-unormal, the default).
	NormalUntracked UntrackedMode = iota
	// AllUntracked lists every untracked file (-uall).
	AllUntracked
	// NoUntracked lists no untracked file, and no ignored one either (-uno).
	NoUntracked
)

// Options choose which files status lists besides the tracked ones.
type Options struct {
	Untracked UntrackedMode
	Ignored   untracked.IgnoredMode // git status --ignored[=<mode>]
}

// Result is everything status reports.
type Result struct {
	Head      repo.Head
	Changes   []Change // sorted by path
	Untracked []string // sorted; whole untracked folders end in "/"
	Ignored   []string // sorted; whole ignored folders end in "/"
	Warnings  []string // the ignore files and folders that could not be read
}

// Compute builds the status of a repository.
func Compute(r *repo.Repo, ix *index.Index, opts Options) (*Result, error) {
	head, err := r.Head()
	if err != nil {
		return nil, err
	}
	committed, err := headFiles(r, head)
	if err != nil {
		return nil, err
	}
	changes, err := diff(r, ix, committed)
	if err != nil {
		return nil, err
	}
	res := &Result{Head: head, Changes: changes}
	if opts.Untracked == NoUntracked {
		return res, nil // like Git, which does not even read the ignore rules then
	}
	others, err := listOthers(r, ix, opts)
	if err != nil {
		return nil, err
	}
	res.Untracked, res.Ignored, res.Warnings = others.Untracked, others.Ignored, others.Warnings
	return res, nil
}

// listOthers lists the files that the index does not track, following the
// ignore rules (see package untracked).
func listOthers(r *repo.Repo, ix *index.Index, opts Options) (*untracked.Result, error) {
	rules, err := ignore.Load(r, ix)
	if err != nil {
		return nil, err
	}
	others, err := untracked.List(r, ix, "", untracked.Options{
		Folders: opts.Untracked == NormalUntracked,
		Ignored: opts.Ignored,
		Rules:   rules,
	})
	if err != nil {
		return nil, err
	}
	others.Warnings = append(rules.Warnings(), others.Warnings...)
	return others, nil
}

// diff compares the snapshots: HEAD with the index, and the index with the
// working tree. It returns the changed paths in order.
func diff(r *repo.Repo, ix *index.Index, committed map[string]history.File) ([]Change, error) {
	changes := changeSet{}
	changes.compareHeadToIndex(committed, ix)
	if err := changes.compareIndexToWorktree(r, ix); err != nil {
		return nil, err
	}
	return changes.sorted(), nil
}

// headFiles flattens the last commit's tree into path -> file. Before the
// first commit nothing is committed yet.
func headFiles(r *repo.Repo, head repo.Head) (map[string]history.File, error) {
	if !head.HasCommit {
		return map[string]history.File{}, nil
	}
	return history.CommitFiles(r.Objects, head.Commit)
}

// changeSet collects one Change per path.
type changeSet map[string]*Change

// get returns the Change for p, creating it if needed.
func (s changeSet) get(p string) *Change {
	if c, ok := s[p]; ok {
		return c
	}
	c := &Change{Path: p, Staged: Unchanged, Unstaged: Unchanged}
	s[p] = c
	return c
}

// compareHeadToIndex finds what the next commit would change. An entry
// added with `git add -N` has nothing staged yet: like Git, the next commit
// leaves it out.
func (s changeSet) compareHeadToIndex(committed map[string]history.File, ix *index.Index) {
	for _, e := range ix.Entries {
		if e.IntentToAdd {
			continue
		}
		old, ok := committed[e.Path]
		switch {
		case !ok:
			s.get(e.Path).Staged = Added
		case !index.SameKind(old.Mode, e.Mode):
			s.get(e.Path).Staged = TypeChanged
		case old.Hash != e.Hash || old.Mode != e.Mode:
			s.get(e.Path).Staged = Modified
		}
	}
	for p := range committed {
		if e := ix.Get(p); e == nil || e.IntentToAdd {
			s.get(p).Staged = Deleted
		}
	}
}

// compareIndexToWorktree finds edits you have not staged with `add` yet.
// Like Git, it does not look at the files marked --assume-unchanged or
// --skip-worktree.
func (s changeSet) compareIndexToWorktree(r *repo.Repo, ix *index.Index) error {
	for _, e := range ix.Entries {
		if e.AssumeUnchanged || e.SkipWorktree {
			continue
		}
		code, err := worktreeChange(r, ix, e)
		if err != nil {
			return err
		}
		if code != Unchanged {
			s.get(e.Path).Unstaged = code
		}
	}
	return nil
}

// worktreeChange compares one index entry with the file on disk. A file
// added with `git add -N` is all new: nothing of it is staged yet.
func worktreeChange(r *repo.Repo, ix *index.Index, e *index.Entry) (byte, error) {
	w, err := ReadWorktree(r, ix, e)
	switch {
	case err != nil:
		return Unchanged, err
	case !w.Exists:
		return Deleted, nil
	case e.IntentToAdd:
		return Added, nil
	case !index.SameKind(w.Mode, e.Mode):
		return TypeChanged, nil
	case w.Mode != e.Mode || w.Hash != e.Hash:
		return Modified, nil
	}
	return Unchanged, nil
}

// Worktree is what the working tree holds at a tracked path.
type Worktree struct {
	Exists bool
	Mode   uint32      // the mode Git would record for the file
	Hash   object.Hash // the blob hash of its contents; zero for a special file
}

// Missing tells what it means when the tracked path of the entry e has no
// file on disk (repo.Repo.StatTracked): unchanged is true for a submodule
// that is not checked out, an empty folder at the path of a submodule
// entry, which Git does not count as deleted. Otherwise the file was
// deleted, or a folder took its place. A folder that holds a repository is
// an error that wraps repo.ErrNestedRepo.
func Missing(r *repo.Repo, e *index.Entry) (unchanged bool, err error) {
	f, err := r.FolderAt(e.Path)
	switch {
	case err != nil:
		return false, err
	case f == repo.RepoFolder:
		return false, fmt.Errorf("%s %w", e.Path, repo.ErrNestedRepo)
	}
	return f == repo.PlainFolder && e.Mode == index.ModeSubmodule, nil
}

// ReadWorktree looks at the file on disk for the entry e of the index ix.
// When the file's stat information shows that it is unchanged
// (ix.UpToDate), it is not read: that is the fast path that makes status
// quick. Otherwise it is read and hashed; so is a file added with
// `git add -N`, whose contents the index does not have. A FIFO or other
// special file is never opened: opening a FIFO waits for a writer.
func ReadWorktree(r *repo.Repo, ix *index.Index, e *index.Entry) (Worktree, error) {
	fi, found, err := r.StatTracked(e.Path)
	switch {
	case err != nil:
		return Worktree{}, err
	case !found:
		unchanged, err := Missing(r, e)
		if err != nil || !unchanged {
			return Worktree{}, err
		}
		return Worktree{Exists: true, Mode: e.Mode, Hash: e.Hash}, nil
	case !e.IntentToAdd && ix.UpToDate(e, fi):
		return Worktree{Exists: true, Mode: e.Mode, Hash: e.Hash}, nil
	}
	return readFile(r, e.Path, fi)
}

// readFile hashes the file at path, which fi describes. A special file is
// reported with no hash: it can never match an entry.
func readFile(r *repo.Repo, path string, fi os.FileInfo) (Worktree, error) {
	if !repo.IsFileOrLink(fi.Mode()) {
		return Worktree{Exists: true, Mode: index.ModeOf(fi)}, nil
	}
	content, err := repo.ReadWorktreeFile(r.AbsPath(path), fi)
	if err != nil {
		return Worktree{}, err
	}
	return Worktree{Exists: true, Mode: index.ModeOf(fi), Hash: object.Compute(object.Blob, content)}, nil
}

// CheckRacy runs before a command writes an index that it read from disk.
// It compares the file of every racily clean entry (see index.Index.Racy)
// with the entry: a file that changed has its entry smudged, so that the
// change is still noticed once the new index file is newer than the file;
// the others are marked as checked. Without this, writing the index
// smudges every racily clean entry, changed or not (see
// index.Index.CommitLocked), and later commands must read those files again.
// A file it cannot read is left to that: smudging is always safe.
func CheckRacy(r *repo.Repo, ix *index.Index) {
	for _, e := range ix.Entries {
		if !ix.Racy(e) {
			continue
		}
		fi, found, err := r.StatTracked(e.Path)
		if err != nil || !found || !e.StatMatches(fi) {
			continue // the stat information already tells that it changed, or CommitLocked smudges it
		}
		w, err := readFile(r, e.Path, fi)
		switch {
		case err != nil:
			continue
		case w.Mode == e.Mode && w.Hash == e.Hash:
			e.MarkChecked()
		default:
			e.Smudge()
		}
	}
}

// sorted returns the changes in path order.
func (s changeSet) sorted() []Change {
	paths := make([]string, 0, len(s))
	for p := range s {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]Change, 0, len(paths))
	for _, p := range paths {
		out = append(out, *s[p])
	}
	return out
}
