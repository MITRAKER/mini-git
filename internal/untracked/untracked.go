// Package untracked lists the files in the working tree that the index
// does not track, and the ignored ones, the way Git does for `git status`
// and `git add` (Git's read_directory, in dir.c).
//
// It walks the folders of the working tree and gives every path one of
// four answers: nothing to report (a tracked file, ".git", a special file),
// look inside (a folder with tracked files in it), ignored, or untracked.
// A folder that the index knows nothing about gets one answer for all it
// holds: untracked if any file in it is (git status then shows "folder/"),
// ignored if all its files are, nothing if it holds no file at all (Git
// does not track empty folders). A folder with a repository of its own in
// it (a ".git") is another project: it is reported as a whole, never
// looked into.
//
// Git's code calls itself for each folder. mgit keeps no recursion (coding
// standard, rule 1): a stack holds the folders being read, innermost last,
// and each folder's answer goes back to the folder around it when it is
// done, as Git's calls return.
package untracked

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/MITRAKER/mini-git/internal/ignore"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/repo"
)

// maxDirs bounds how many folders one walk reads (coding standard, rule
// 2).
const maxDirs = 1 << 20

// IgnoredMode says which ignored paths List reports.
type IgnoredMode uint8

const (
	// HideIgnored reports no ignored path.
	HideIgnored IgnoredMode = iota
	// ShowIgnored reports the ignored files too (git status --ignored);
	// a folder whose files are all ignored is reported once, as
	// "folder/".
	ShowIgnored
	// MatchIgnored reports the paths that an ignore pattern matches
	// (--ignored=matching): an ignored folder as "folder/", without
	// looking inside, but each ignored file of a folder that is not
	// ignored itself.
	MatchIgnored
)

// Options choose what List reports.
type Options struct {
	// Folders reports a folder that holds no tracked file as one path,
	// "folder/", instead of each file in it, and not at all when it holds
	// no untracked file (git status, -unormal). Without it, every file is
	// listed (git add, git status -uall).
	Folders bool
	Ignored IgnoredMode
	// Rules are the ignore rules; nil ignores nothing (git add -f).
	Rules *ignore.Rules
}

// Result is what List found.
type Result struct {
	Untracked []string // sorted; a folder ends with "/"
	Ignored   []string // sorted; a folder ends with "/"
	Warnings  []string // folders that could not be read, in Git's words
}

// treatment is the answer for one path (Git's enum path_treatment). The
// order matters: a folder's answer is the largest one of what it holds.
type treatment uint8

const (
	none      treatment = iota // nothing to report
	recurse                    // a folder with tracked files: look inside
	excluded                   // ignored
	untracked                  // untracked
)

// frame is a folder being read: one call of Git's
// read_directory_recursive.
type frame struct {
	dir     string // "" for the top, otherwise "a/b/"
	entries []os.DirEntry
	next    int // the next entry to look at
	// checkOnly only finds the folder's answer, listing nothing: enough
	// to know whether "folder/" is untracked, ignored or empty. With
	// stopEarly, any file in it will do: the folder is ignored.
	checkOnly, stopEarly bool
	state                treatment // the largest answer so far
	done                 bool      // checkOnly has its answer: read no more
	// A folder that holds no tracked file (looked at by treatFolder) gets
	// its answer fixed up when it is done (see finish); one entered to
	// look inside (recurse) does not.
	whole                    bool
	excluded                 bool // (whole) the folder itself is ignored
	oldUntracked, oldIgnored int  // (whole) the lengths of the lists when it started
}

// walker is one walk over the working tree.
type walker struct {
	r       *repo.Repo
	ix      *index.Index
	opts    Options
	tracked map[string]bool // the folders with a tracked file inside, at any depth
	stack   []*frame
	dirs    int // the folders read so far
	res     Result
}

// List walks the working tree of r, starting in the folder start ("" for
// the whole tree, otherwise a repository path ending in "/", which the
// caller has checked is not ignored), and reports the paths that the index
// ix does not track, as opts says.
func List(r *repo.Repo, ix *index.Index, start string, opts Options) (*Result, error) {
	return list(r, ix, start, opts, maxDirs)
}

// list is List, reading at most limit folders.
func list(r *repo.Repo, ix *index.Index, start string, opts Options, limit int) (*Result, error) {
	w := &walker{r: r, ix: ix, opts: opts, tracked: trackedDirs(ix)}
	w.open(&frame{dir: start})
	// Each round takes one entry or one folder off the stack: the loop is
	// bounded by what the folders hold, and at most limit are read.
	for len(w.stack) > 0 {
		if w.dirs > limit {
			return nil, fmt.Errorf("more than %d folders in the working tree", limit)
		}
		f := w.stack[len(w.stack)-1]
		if f.done || f.next == len(f.entries) {
			w.stack = w.stack[:len(w.stack)-1]
			if len(w.stack) > 0 {
				w.finish(f)
			}
			continue
		}
		de := f.entries[f.next]
		f.next++
		if err := w.treat(f, de); err != nil {
			return nil, err
		}
	}
	w.res.Untracked = w.others(w.res.Untracked)
	w.res.Ignored = w.others(w.res.Ignored)
	return &w.res, nil
}

// open reads the folder of f and puts it on the stack. Like Git, it warns
// about a folder it cannot read, and goes on as if it were empty.
func (w *walker) open(f *frame) {
	w.dirs++
	entries, err := os.ReadDir(w.r.AbsPath(f.dir))
	if err != nil {
		name := f.dir
		if name == "" {
			name = "."
		}
		w.res.Warnings = append(w.res.Warnings, fmt.Sprintf("could not open directory '%s': %v", name, unwrap(err)))
	}
	f.entries = entries
	w.stack = append(w.stack, f)
}

// unwrap drops the path from an error that names it.
func unwrap(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

// treat gives the entry de of the folder f its answer (Git's treat_path).
func (w *walker) treat(f *frame, de os.DirEntry) error {
	if repo.IsGitDirName(de.Name()) {
		return nil // a repository's own folder is never content
	}
	p := f.dir + de.Name()
	typ := de.Type()
	if !typ.IsDir() && w.ix.Get(p) != nil {
		return nil // a tracked file
	}
	ex, err := w.ignored(p, typ.IsDir())
	if err != nil {
		return err
	}
	switch {
	case ex && w.opts.Ignored == HideIgnored:
		w.done(f, p, excluded) // not even a folder is looked into
	case typ.IsDir():
		w.treatFolder(f, p+"/", ex)
	case !repo.IsFileOrLink(typ):
		w.done(f, p, none) // a FIFO, a socket or a device, which Git cannot store
	case ex:
		w.done(f, p, excluded)
	default:
		w.done(f, p, untracked)
	}
	return nil
}

// ignored reports whether the ignore rules ignore p.
func (w *walker) ignored(p string, isDir bool) (bool, error) {
	if w.opts.Rules == nil {
		return false, nil
	}
	kind := ignore.File
	if isDir {
		kind = ignore.Folder
	}
	return w.opts.Rules.Ignored(p, kind)
}

// treatFolder gives the folder d ("a/b/") of the folder f its answer, or
// starts reading it (Git's treat_directory). ex tells whether d is
// ignored.
func (w *walker) treatFolder(f *frame, d string, ex bool) {
	name := strings.TrimSuffix(d, "/")
	switch {
	case w.tracked[name]:
		w.open(&frame{dir: d, checkOnly: f.checkOnly, stopEarly: f.stopEarly})
		return
	case w.isSubmodule(name):
		w.done(f, d, none) // Git does not look inside a submodule
		return
	case w.hasRepository(name):
		w.done(f, d, pick(ex))
		return
	case ex && w.opts.Ignored == MatchIgnored:
		w.done(f, d, excluded) // reported as a whole, empty or not
		return
	case !w.opts.Folders:
		w.open(&frame{dir: d, checkOnly: f.checkOnly, stopEarly: f.stopEarly})
		return
	}
	// The folder is answered as a whole. To list the ignored files in it,
	// it must be read in full; otherwise its answer is enough.
	checkOnly := w.opts.Ignored == HideIgnored
	w.open(&frame{
		dir: d, checkOnly: checkOnly, stopEarly: checkOnly && ex,
		whole: true, excluded: ex, oldUntracked: len(w.res.Untracked), oldIgnored: len(w.res.Ignored),
	})
}

// pick is the answer for a path that is ignored (ex) or else untracked.
func pick(ex bool) treatment {
	if ex {
		return excluded
	}
	return untracked
}

// isSubmodule reports whether the index has a submodule at the path.
func (w *walker) isSubmodule(p string) bool {
	e := w.ix.Get(p)
	return e != nil && e.Mode == index.ModeSubmodule
}

// hasRepository reports whether the folder p holds a repository of its
// own, as mgit counts one everywhere (repo.Repo.FolderAt): a ".git" folder
// or file in it. A folder it cannot look at counts as a plain folder, as
// in Git.
func (w *walker) hasRepository(p string) bool {
	f, err := w.r.FolderAt(p)
	return err == nil && f == repo.RepoFolder
}

// finish hands the answer of the folder c, which has just been read, to
// the folder around it, which is on top of the stack now.
func (w *walker) finish(c *frame) {
	parent := w.stack[len(w.stack)-1]
	if !c.whole {
		parent.state = max(parent.state, c.state)
		w.done(parent, c.dir, recurse)
		return
	}
	// The end of Git's treat_directory, for a folder answered as a whole.
	state := c.state
	if state == excluded {
		if w.opts.Ignored == MatchIgnored {
			state = none // the ignored files in it are listed, not the folder
		} else {
			w.res.Ignored = w.res.Ignored[:c.oldIgnored] // the folder is listed instead
		}
	}
	if w.opts.Ignored != HideIgnored {
		w.res.Untracked = w.res.Untracked[:c.oldUntracked] // "folder/" stands for them
	}
	w.done(parent, c.dir, state)
}

// done records the answer state for the path p of the folder f (the rest
// of Git's read_directory_recursive loop): f's own answer is the largest
// of its paths' answers, and a folder read in full lists the path.
func (w *walker) done(f *frame, p string, state treatment) {
	f.state = max(f.state, state)
	if f.checkOnly {
		switch {
		case f.stopEarly && f.state >= excluded:
			f.state, f.done = excluded, true
		case f.state == untracked:
			f.done = true
		}
		return
	}
	switch state {
	case excluded:
		if w.opts.Ignored != HideIgnored {
			w.res.Ignored = append(w.res.Ignored, p)
		}
	case untracked:
		w.res.Untracked = append(w.res.Untracked, p)
	}
}

// others sorts the paths and keeps those the index does not have (Git's
// index_name_is_other): "x/" is not reported when x is a tracked file,
// which status shows as deleted instead.
func (w *walker) others(paths []string) []string {
	out := paths[:0]
	for _, p := range paths {
		if w.ix.Get(strings.TrimSuffix(p, "/")) == nil {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// trackedDirs returns every folder that holds a tracked path at any depth.
func trackedDirs(ix *index.Index) map[string]bool {
	dirs := map[string]bool{}
	for _, e := range ix.Entries {
		d := e.Path
		for range strings.Count(e.Path, "/") {
			d = path.Dir(d)
			if dirs[d] {
				break // its parents are recorded already
			}
			dirs[d] = true
		}
	}
	return dirs
}
