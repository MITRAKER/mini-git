package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/MITRAKER/mini-git/internal/config"
	"github.com/MITRAKER/mini-git/internal/ignore"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/quote"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/status"
	"github.com/MITRAKER/mini-git/internal/untracked"
)

const addUsage = "mgit add [-f | --force] [--] <path>..."

// addArgs are the options and paths of mgit add.
type addArgs struct {
	force bool // add ignored files too
	paths []string
}

// mgit add [-f] <path>...
//
// For each file: store its contents as a blob and record the blob in the
// index. A folder adds everything inside it. A path that no longer exists on
// disk is removed from the index, which stages the deletion.
//
// Like Git, add skips the files that the ignore rules hide (see package
// ignore), unless -f is given, and reports the ignored paths you named once
// the others are added; the command then fails. It never skips a tracked
// file: its changes are staged, ignored or not. It also leaves alone the
// entries marked assume-unchanged or skip-worktree (see leftAlone). A path
// that matches nothing but skip-worktree entries is reported in the end too.
func runAdd(args []string) (err error) {
	a, err := parseAddArgs(args)
	if err != nil {
		return err
	}
	if len(a.paths) == 0 {
		return errors.New("nothing specified, nothing added (try 'mgit add .')")
	}
	r, err := findWorkTree()
	if err != nil {
		return err
	}
	ix, lock, err := index.ReadLocked(r.IndexPath())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Rollback()) }()
	ad := &adder{r: r, ix: ix}
	if !a.force {
		if ad.rules, err = ignore.Load(r, ix); err != nil {
			return err
		}
	}
	for _, p := range a.paths {
		if err := ad.addPath(p); err != nil {
			return err
		}
	}
	ad.printWarnings()
	status.CheckRacy(r, ix)
	if err := ix.CommitLocked(lock); err != nil {
		return err
	}
	return ad.report()
}

// parseAddArgs reads the options of mgit add, which may come before or
// after the paths, as in Git; everything after "--" is a path.
func parseAddArgs(args []string) (addArgs, error) {
	var a addArgs
	for i, arg := range args {
		switch {
		case arg == "--":
			a.paths = append(a.paths, args[i+1:]...)
			return a, nil
		case arg == "-f" || arg == "--force":
			a.force = true
		case arg == "-h" || arg == "--help":
			return a, usageError(addUsage)
		case strings.HasPrefix(arg, "-") && arg != "-":
			return a, fmt.Errorf("unknown option %q\n%w", arg, usageError(addUsage))
		default:
			a.paths = append(a.paths, arg)
		}
	}
	return a, nil
}

// adder stages the paths of one mgit add.
type adder struct {
	r        *repo.Repo
	ix       *index.Index
	rules    *ignore.Rules // nil with -f: nothing is ignored
	ignored  []string      // the ignored paths that were named (see ignoredPart)
	sparse   []string      // the paths that matched nothing but skip-worktree entries
	warnings []string      // the folders that could not be read
}

// leftAlone reports an entry that add and commit -a do not touch, as in Git:
// one marked assume-unchanged (its file is taken to be unchanged) or
// skip-worktree (its file is outside the sparse checkout).
func leftAlone(e *index.Entry) bool { return e.AssumeUnchanged || e.SkipWorktree }

// addPath stages one path given on the command line.
func (ad *adder) addPath(arg string) error {
	rel, err := ad.r.RelPath(arg)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(ad.r.AbsPath(rel))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	hidden, err := ad.ignoredPart(rel, fi)
	if err != nil {
		return err
	}
	if hidden != "" {
		ad.ignored = append(ad.ignored, hidden)
	}
	switch {
	case fi == nil:
		return ad.stageDeletion(rel, arg)
	case fi.IsDir():
		return ad.addDir(rel, arg, hidden != "")
	}
	return ad.addOneFile(rel, arg, fi, hidden != "")
}

// addOneFile stages the file rel, which fi describes, unless its entry is
// left alone or the file is hidden: ignored and not tracked. arg is the
// path as given.
func (ad *adder) addOneFile(rel, arg string, fi os.FileInfo, hidden bool) error {
	e := ad.ix.Get(rel)
	switch {
	case e != nil && leftAlone(e):
		if e.SkipWorktree {
			ad.sparse = append(ad.sparse, arg)
		}
		return nil
	case e == nil && hidden:
		return nil // reported in the end, not added
	}
	return addFile(ad.r, ad.ix, rel, fi)
}

// ignoredPart returns the part of the path rel that the ignore rules hide,
// as Git reports it: the first of the folders above rel, from the top, and
// then rel itself, that is ignored; "" if none is. fi describes rel, or is
// nil if nothing is there. A tracked file is never ignored.
func (ad *adder) ignoredPart(rel string, fi os.FileInfo) (string, error) {
	if ad.rules == nil || rel == "" {
		return "", nil
	}
	folder, err := ad.ignoredFolder(rel)
	if err != nil || folder != "" {
		return folder, err
	}
	if fi == nil || (!fi.IsDir() && ad.ix.Get(rel) != nil) {
		return "", nil
	}
	kind := ignore.File
	if fi.IsDir() {
		kind = ignore.Folder
	}
	if ignored, err := ad.rules.Ignored(rel, kind); err != nil || !ignored {
		return "", err
	}
	return rel, nil
}

// ignoredFolder returns the first folder above rel, from the top, that the
// ignore rules hide, or "" if none does. Like Git, which finds the paths by
// reading the folders, it stops at a folder that is not on disk.
func (ad *adder) ignoredFolder(rel string) (string, error) {
	dir := ""
	for range strings.Count(rel, "/") {
		folder := rel[:len(dir)+strings.IndexByte(rel[len(dir):], '/')]
		if !isFolder(ad.r, folder) {
			return "", nil
		}
		ignored, err := ad.rules.Ignored(folder, ignore.Folder)
		switch {
		case err != nil:
			return "", err
		case ignored:
			return folder, nil
		}
		dir = folder + "/"
	}
	return "", nil
}

// isFolder reports whether the repository path p is a folder on disk.
func isFolder(r *repo.Repo, p string) bool {
	fi, err := r.Lstat(p)
	return err == nil && fi.IsDir()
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
func (ad *adder) stageDeletion(rel, arg string) error {
	at := entriesAt(ad.ix, rel)
	if at.matched == 0 {
		if at.sparse > 0 {
			ad.sparse = append(ad.sparse, arg)
			return nil
		}
		return fmt.Errorf("pathspec '%s' did not match any files", arg)
	}
	for _, e := range at.open {
		ad.ix.Remove(e.Path)
	}
	return nil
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

// addDir stages everything under the folder rel ("" for the whole working
// tree): the changes to the tracked files, the deletion of those that are
// gone, and the untracked files, unless hidden says that the folder is
// ignored. Symbolic links are added as links, never followed, the same as
// Git does. arg is the path as given, for the report about skip-worktree
// entries.
func (ad *adder) addDir(rel, arg string, hidden bool) error {
	at := entriesAt(ad.ix, rel)
	if err := ad.updateTracked(at.open); err != nil {
		return err
	}
	added := 0
	if !hidden {
		n, err := ad.addUntracked(rel)
		if err != nil {
			return err
		}
		added = n
	}
	if at.matched+added == 0 && at.sparse > 0 {
		ad.sparse = append(ad.sparse, arg)
	}
	return nil
}

// updateTracked stages the changes to the files of the entries (see
// restage): a file that changed is added again, and the entry of one that
// is no longer on disk is removed.
func (ad *adder) updateTracked(entries []*index.Entry) error {
	for _, e := range entries {
		gone, err := restage(ad.r, ad.ix, e)
		if err != nil {
			return err
		}
		if gone {
			ad.ix.Remove(e.Path)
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

// addUntracked adds the untracked files under the folder rel that the
// ignore rules do not hide, and returns how many it added. A repository
// there, or rel itself if it is one, is refused (repo.ErrNestedRepo): Git
// would add it as a submodule.
func (ad *adder) addUntracked(rel string) (int, error) {
	start := ""
	if rel != "" {
		start = rel + "/"
		f, err := ad.r.FolderAt(rel)
		switch {
		case err != nil:
			return 0, err
		case f == repo.RepoFolder:
			return 0, fmt.Errorf("%s %w", rel, repo.ErrNestedRepo)
		}
	}
	found, err := untracked.List(ad.r, ad.ix, start, untracked.Options{Rules: ad.rules})
	if err != nil {
		return 0, err
	}
	ad.warnings = append(ad.warnings, found.Warnings...)
	for _, p := range found.Untracked {
		if strings.HasSuffix(p, "/") {
			return 0, fmt.Errorf("%s %w", strings.TrimSuffix(p, "/"), repo.ErrNestedRepo)
		}
		fi, err := os.Lstat(ad.r.AbsPath(p))
		if err != nil {
			return 0, err
		}
		if err := addFile(ad.r, ad.ix, p, fi); err != nil {
			return 0, err
		}
	}
	return len(found.Untracked), nil
}

// printWarnings prints the warnings about the ignore files and folders that
// could not be read.
func (ad *adder) printWarnings() {
	var warnings []string
	if ad.rules != nil {
		warnings = ad.rules.Warnings()
	}
	for _, w := range append(warnings, ad.warnings...) {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
}

// report tells, once the index is written, about the paths that were not
// added: first the ignored ones, in Git's words, then the ones that matched
// nothing but skip-worktree entries. Either makes the command fail.
func (ad *adder) report() error {
	if len(ad.ignored) > 0 {
		sort.Strings(ad.ignored)
		fmt.Fprintln(os.Stderr, "The following paths are ignored by one of your .gitignore files:")
		for i, p := range ad.ignored {
			if i == 0 || p != ad.ignored[i-1] {
				fmt.Fprintln(os.Stderr, p)
			}
		}
		if ad.hint() { // in the words of Git 2.48 and later
			fmt.Fprint(os.Stderr, "hint: Use -f if you really want to add them.\n"+
				"hint: Disable this message with \"git config set advice.addIgnoredFile false\"\n")
		}
	}
	switch {
	case len(ad.sparse) > 0:
		return fmt.Errorf("these paths are outside the sparse checkout (marked skip-worktree), "+
			"so they were not updated in the index:\n%s", strings.Join(ad.sparse, "\n"))
	case len(ad.ignored) > 0:
		return exitError(exitFail)
	}
	return nil
}

// hint reports whether to explain how to add the ignored files: yes,
// unless advice.addIgnoredFile is false. A config that cannot be read
// changes nothing.
func (ad *adder) hint() bool {
	cfg, err := config.Load(ad.r.GitDir)
	if err != nil {
		return true
	}
	show, err := cfg.Bool("advice.addignoredfile", true)
	return show || err != nil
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
