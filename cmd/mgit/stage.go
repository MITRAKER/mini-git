package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/MITRAKER/mini-git/internal/ignore"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/quote"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/status"
)

// mgit add <path>...
//
// For each file: store its contents as a blob and record the blob in the
// index. A folder adds everything inside it. A path that no longer exists on
// disk is removed from the index, which stages the deletion.
//
// Like Git, add leaves alone the entries marked assume-unchanged or
// skip-worktree (see leftAlone). A path that matches nothing but
// skip-worktree entries is reported once the other paths are added, and the
// command fails.
func runAdd(args []string) (err error) {
	if len(args) == 0 {
		return errors.New("nothing specified, nothing added (try 'mgit add .')")
	}
	r, err := findWorkTree()
	if err != nil {
		return err
	}
	checker, err := ignore.Load(r)
	if err != nil {
		return err
	}
	ix, lock, err := index.ReadLocked(r.IndexPath())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Rollback()) }()
	var sparse, ignored []string
	for _, arg := range args {
		onlySparse, err := addPath(r, ix, checker, arg)
		switch {
		case errors.Is(err, errIgnoredPath):
			ignored = append(ignored, arg)
		case err != nil:
			return err
		case onlySparse:
			sparse = append(sparse, arg)
		}
	}
	status.CheckRacy(r, ix)
	if err := ix.CommitLocked(lock); err != nil {
		return err
	}
	return addWarnings(ignored, sparse)
}

var errIgnoredPath = errors.New("ignored path")

func addWarnings(ignored, sparse []string) error {
	var errs []error
	if len(ignored) > 0 {
		errs = append(errs, fmt.Errorf("these paths are ignored:\n%s", strings.Join(ignored, "\n")))
	}
	if len(sparse) > 0 {
		errs = append(errs, fmt.Errorf("these paths are outside the sparse checkout (marked skip-worktree), "+
			"so they were not updated in the index:\n%s", strings.Join(sparse, "\n")))
	}
	return errors.Join(errs...)
}

// leftAlone reports an entry that add and commit -a do not touch, as in Git:
// one marked assume-unchanged (its file is taken to be unchanged) or
// skip-worktree (its file is outside the sparse checkout).
func leftAlone(e *index.Entry) bool { return e.AssumeUnchanged || e.SkipWorktree }

// addPath stages one path given on the command line. onlySparse reports a
// path that matched nothing but skip-worktree entries.
func addPath(r *repo.Repo, ix *index.Index, checker *ignore.Checker, arg string) (onlySparse bool, err error) {
	rel, err := r.RelPath(arg)
	if err != nil {
		return false, err
	}
	fi, err := r.Lstat(rel)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return stageDeletion(ix, rel, arg)
	case err != nil:
		return false, err
	}
	if err := checkAddPath(ix, checker, rel, fi.IsDir()); err != nil {
		return false, err
	}
	if fi.IsDir() {
		return addDir(r, ix, checker, rel)
	}
	if e := ix.Get(rel); e != nil && leftAlone(e) {
		return e.SkipWorktree, nil
	}
	return false, addFile(r, ix, rel, fi)
}

func checkAddPath(ix *index.Index, checker *ignore.Checker, rel string, dir bool) error {
	if rel == "" || ix.Get(rel) != nil || (dir && ix.HasUnder(rel)) {
		return nil
	}
	ignored, err := checker.Ignored(rel, dir)
	if err == nil && ignored {
		return errIgnoredPath
	}
	return err
}

// pathEntries are the index entries at a path or in the folder it names.
type pathEntries struct {
	open    []*index.Entry // the entries add looks at
	matched int            // the entries that are not skip-worktree
	sparse  int            // the skip-worktree entries, which Git does not count as a match
}

// entriesAt finds the index entries at rel or under it; rel "" is the whole
// repository.
func entriesAt(ix *index.Index, rel string) pathEntries {
	var pe pathEntries
	for _, e := range ix.Entries {
		if rel != "" && e.Path != rel && !strings.HasPrefix(e.Path, rel+"/") {
			continue
		}
		if e.SkipWorktree {
			pe.sparse++
			continue
		}
		pe.matched++
		if !e.AssumeUnchanged {
			pe.open = append(pe.open, e)
		}
	}
	return pe
}

// stageDeletion forgets a path that is gone from disk: a file, or every
// tracked file under a deleted folder.
func stageDeletion(ix *index.Index, rel, arg string) (onlySparse bool, err error) {
	at := entriesAt(ix, rel)
	if at.matched == 0 {
		if at.sparse > 0 {
			return true, nil
		}
		return false, fmt.Errorf("pathspec '%s' did not match any files", arg)
	}
	for _, e := range at.open {
		ix.Remove(e.Path)
	}
	return false, nil
}

// addFile stores one file as a blob and records it in the index.
func addFile(r *repo.Repo, ix *index.Index, rel string, fi os.FileInfo) error {
	content, err := repo.ReadWorktreeFile(r.AbsPath(rel), fi)
	if err != nil {
		return err
	}
	h, err := r.Objects.Write(object.Blob, content)
	if err != nil {
		return err
	}
	return ix.Set(index.NewEntry(rel, fi, h))
}

// addDir stages everything under the folder rel: new and changed files, and
// the deletion of tracked files that are gone. Symbolic links are added as
// links, never followed, the same as Git does. It returns true if rel
// matched nothing but skip-worktree entries.
func addDir(r *repo.Repo, ix *index.Index, checker *ignore.Checker, rel string) (bool, error) {
	at := entriesAt(ix, rel)
	if err := forgetDeleted(r, ix, at.open); err != nil {
		return false, err
	}
	files, err := r.ListFilesFiltered(rel, func(dir string) (bool, error) {
		if ix.HasUnder(dir) {
			return false, nil
		}
		return checker.Ignored(dir, true)
	})
	if err != nil {
		return false, err
	}
	added := 0
	for _, p := range files {
		staged, err := addFromDir(r, ix, checker, p)
		if err != nil {
			return false, err
		}
		if staged {
			added++
		}
	}
	return at.matched+added == 0 && at.sparse > 0, nil
}

func addFromDir(r *repo.Repo, ix *index.Index, checker *ignore.Checker, rel string) (bool, error) {
	if e := ix.Get(rel); e != nil && leftAlone(e) {
		return false, nil
	}
	err := checkAddPath(ix, checker, rel, false)
	switch {
	case errors.Is(err, errIgnoredPath):
		return false, nil
	case err != nil:
		return false, err
	}
	fi, err := r.Lstat(rel)
	if err != nil {
		return false, err
	}
	return true, addFile(r, ix, rel, fi)
}

// forgetDeleted removes the entries whose files are no longer on disk. A
// submodule that is not checked out is not deleted (status.Missing).
func forgetDeleted(r *repo.Repo, ix *index.Index, entries []*index.Entry) error {
	for _, e := range entries {
		fi, found, err := r.StatTracked(e.Path)
		if err != nil {
			return err
		}
		switch {
		case !found:
			gone, err := deleted(r, e)
			if err != nil {
				return err
			}
			if gone {
				ix.Remove(e.Path)
			}
		case !repo.IsFileOrLink(fi.Mode()):
			// ListFiles skips special files, so say why this one is not added.
			return fmt.Errorf("%s: can only add regular files and symbolic links", e.Path)
		}
	}
	return nil
}

// deleted reports whether the file of e, which StatTracked did not find,
// counts as deleted: not when it is a submodule that is not checked out.
func deleted(r *repo.Repo, e *index.Entry) (bool, error) {
	unchanged, err := status.Missing(r, e)
	return !unchanged, err
}

// mgit ls-files [-s]
func runLsFiles(args []string, out *output) error {
	fs := newFlagSet("ls-files")
	stage := fs.Bool("s", false, "show mode, blob hash and stage number")
	if err := fs.Parse(args); err != nil {
		return err
	}
	r, err := findRepo()
	if err != nil {
		return err
	}
	ix, err := index.Read(r.IndexPath())
	if err != nil {
		return err
	}
	for _, e := range ix.Entries {
		if *stage {
			out.printf("%06o %s %d\t%s\n", e.Mode, e.Hash, e.Stage, quote.Path(e.Path))
		} else {
			out.printf("%s\n", quote.Path(e.Path))
		}
	}
	return nil
}

// mgit status [--short]
func runStatus(args []string, out *output) error {
	fs := newFlagSet("status")
	short := fs.Bool("short", false, "print one line per path, like `git status --short`")
	fs.BoolVar(short, "s", false, "same as --short")
	if err := fs.Parse(args); err != nil {
		return err
	}
	r, err := findWorkTree()
	if err != nil {
		return err
	}
	ix, err := index.Read(r.IndexPath())
	if err != nil {
		return err
	}
	res, err := status.Compute(r, ix)
	if err != nil {
		return err
	}
	if *short {
		printShortStatus(out, res)
	} else {
		printLongStatus(r, out, res)
	}
	return nil
}

func printShortStatus(out *output, res *status.Result) {
	for _, c := range res.Changes {
		out.printf("%c%c %s\n", c.Staged, c.Unstaged, quote.PathWithSpaces(c.Path))
	}
	for _, p := range res.Untracked {
		out.printf("?? %s\n", quote.PathWithSpaces(p))
	}
}

// label is how the long status format names a change.
func label(code byte) string {
	switch code {
	case status.Added:
		return "new file:   "
	case status.Modified:
		return "modified:   "
	case status.Deleted:
		return "deleted:    "
	case status.TypeChanged:
		return "typechange: "
	}
	return ""
}

func printLongStatus(r *repo.Repo, out *output, res *status.Result) {
	if res.Head.Branch != "" {
		out.printf("On branch %s\n", res.Head.Branch)
	} else {
		out.printf("HEAD detached at %s\n", r.Objects.Abbrev(res.Head.Commit, 7))
	}
	if !res.Head.HasCommit {
		out.printf("\nNo commits yet\n")
	}
	staged := make([]string, 0, len(res.Changes))
	unstaged := make([]string, 0, len(res.Changes))
	for _, c := range res.Changes {
		if c.Staged != status.Unchanged {
			staged = append(staged, label(c.Staged)+quote.Path(c.Path))
		}
		if c.Unstaged != status.Unchanged {
			unstaged = append(unstaged, label(c.Unstaged)+quote.Path(c.Path))
		}
	}
	untracked := make([]string, len(res.Untracked))
	for i, p := range res.Untracked {
		untracked[i] = quote.Path(p)
	}
	printSection(out, "Changes to be committed:", "these will go into the next commit", staged)
	printSection(out, "Changes not staged for commit:", `use "mgit add <file>..." to stage them`, unstaged)
	printSection(out, "Untracked files:", `use "mgit add <file>..." to start tracking them`, untracked)
	if len(staged)+len(unstaged)+len(untracked) == 0 {
		out.printf("\nnothing to commit, working tree clean\n")
	}
}

// printSection prints one titled list of the long status format, if the
// list is not empty.
func printSection(out *output, title, hint string, lines []string) {
	if len(lines) == 0 {
		return
	}
	out.printf("\n%s\n  (%s)\n", title, hint)
	for _, l := range lines {
		out.printf("\t%s\n", l)
	}
}
