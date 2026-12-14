package ignore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/MITRAKER/mini-git/internal/bounded"
	"github.com/MITRAKER/mini-git/internal/config"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/repo"
)

// maxPatternFile is the size at which Git refuses an ignore file (Git 2.46
// and later): 100 MiB, counting the newline Git adds after the last line.
// mgit reads no more than that (coding standard, rule 3); real ignore files
// are a few kilobytes.
const maxPatternFile = 100 << 20

// Kind tells Rules.Match what a path is, for the patterns that match
// folders only.
type Kind uint8

// The kinds of path.
const (
	Unknown Kind = iota // look at the working tree, as Git does
	File                // anything but a folder: a file, a symbolic link
	Folder
)

// Rules are the ignore rules of one repository. Load reads your own ignore
// file and .git/info/exclude; the .gitignore file of a folder is read the
// first time a path in that folder needs it.
type Rules struct {
	r       *repo.Repo
	ix      *index.Index
	fold    bool  // core.ignoreCase: patterns ignore the case of letters
	maxSize int64 // maxPatternFile; smaller in tests
	// global holds the patterns of .git/info/exclude and of your own
	// file, in the order Match looks at them.
	global [][]Pattern
	// folders holds the patterns of each folder's .gitignore, once read
	// ("" for the top, otherwise "a/b/").
	folders map[string][]Pattern
	// ignoredFolders remembers, for each folder Match has looked at
	// ("a/b"), the pattern that ignores it, or nil.
	ignoredFolders map[string]*Pattern
	warnings       []string
}

// Load reads the ignore rules of the repository r, whose index is ix (a
// .gitignore file outside a sparse checkout is read from it). A file that
// does not exist holds no patterns; one that cannot be read is skipped
// with a warning (see Warnings), as Git does.
func Load(r *repo.Repo, ix *index.Index) (*Rules, error) {
	return loadWithLimit(r, ix, maxPatternFile)
}

// loadWithLimit is Load, refusing ignore files of maxSize bytes or more
// (counting a newline at the end, as Git does).
func loadWithLimit(r *repo.Repo, ix *index.Index, maxSize int64) (*Rules, error) {
	cfg, err := config.Load(r.GitDir)
	if err != nil {
		return nil, err
	}
	fold, err := cfg.Bool("core.ignorecase", false)
	if err != nil {
		return nil, err
	}
	rs := &Rules{
		r: r, ix: ix, fold: fold, maxSize: maxSize,
		folders: map[string][]Pattern{}, ignoredFolders: map[string]*Pattern{},
	}
	ownPath, ownName, err := ownFile(r, cfg)
	if err != nil {
		return nil, err
	}
	own, err := rs.readGlobal(ownPath, ownName)
	if err != nil {
		return nil, err
	}
	exclude, err := rs.readGlobal(filepath.Join(r.GitDir, "info", "exclude"), ".git/info/exclude")
	if err != nil {
		return nil, err
	}
	// Git reads your own file first, and looks at the file it read last
	// first.
	rs.global = [][]Pattern{exclude, own}
	return rs, nil
}

// ownFile returns your own ignore file for all your repositories: the path
// to open, and its name as Git shows it. It is core.excludesFile, or
// $XDG_CONFIG_HOME/git/ignore (~/.config/git/ignore by default) when that
// is not set (see config.UserFile). Like Git, which runs at the top of the
// working tree, mgit takes a relative path from there; an empty
// core.excludesFile means no file at all.
func ownFile(r *repo.Repo, cfg *config.Config) (path, name string, err error) {
	name, err = cfg.UserFile("core.excludesfile", "ignore", r.WorkTree)
	return config.InFolder(r.WorkTree, name), name, err
}

// readGlobal reads .git/info/exclude or your own ignore file, at path, as
// Git does: a file that does not exist holds no patterns, one that cannot
// be read is skipped with a warning, and something that is not a file (a
// folder), or a file that is too large, is an error.
func (rs *Rules) readGlobal(path, name string) ([]Pattern, error) {
	if path == "" {
		return nil, nil
	}
	fi, err := os.Stat(path)
	switch {
	case isMissing(err):
		return nil, nil
	case err != nil:
		rs.warn(name, err)
		return nil, nil
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("cannot use %s as an exclude file: it is not a file", name)
	}
	data, err := rs.readFile(path)
	var tooLarge *bounded.TooLargeError
	switch {
	case errors.Is(err, fs.ErrPermission):
		rs.warn(name, err)
		return nil, nil
	case errors.As(err, &tooLarge):
		return nil, fmt.Errorf("cannot use %s as an exclude file: it is %d bytes or more", name, rs.maxSize)
	case err != nil:
		return nil, fmt.Errorf("cannot use %s as an exclude file: %w", name, err)
	}
	return parse(data, name, ""), nil
}

// readFile reads an ignore file, refusing one that is too large with a
// *bounded.TooLargeError: Git adds a newline at the end before it checks
// the size, so the largest file it takes is one byte short of maxSize.
func (rs *Rules) readFile(path string) ([]byte, error) {
	return bounded.ReadFile(path, rs.maxSize-1)
}

// tooLarge records that the ignore file called name is not read because it
// is too large, in Git's words.
func (rs *Rules) tooLarge(name string) {
	rs.warnings = append(rs.warnings, "ignoring excessively large pattern file: "+name)
}

// isMissing reports an error that means there is no such file, which Git
// does not warn about: the file, or a folder on its path, does not exist,
// or a file stands where a folder on its path should be.
func isMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// warn records that the ignore file called name could not be read, in
// Git's words.
func (rs *Rules) warn(name string, err error) {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err // the path is in the message already
	}
	rs.warnings = append(rs.warnings, fmt.Sprintf("unable to access '%s': %v", name, err))
}

// Warnings returns the warnings about ignore files that could not be read,
// each once, for the command to print ("warning: ...").
func (rs *Rules) Warnings() []string { return rs.warnings }

// folder returns the patterns of the .gitignore file of the folder dir (""
// or "a/b/"), reading it the first time.
func (rs *Rules) folder(dir string) ([]Pattern, error) {
	if patterns, done := rs.folders[dir]; done {
		return patterns, nil
	}
	data, err := rs.readFolderFile(dir + ".gitignore")
	if err != nil {
		return nil, err
	}
	patterns := parse(data, dir+".gitignore", dir)
	rs.folders[dir] = patterns
	return patterns, nil
}

// readFolderFile reads the .gitignore file at the repository path rel the
// way Git does (add_patterns, with PATTERN_NOFOLLOW). It never follows a
// symbolic link: like a file it may not read, a link is skipped with a
// warning. When there is no file it can read, the index's version counts
// if the index marks the file skip-worktree (outside a sparse checkout). A
// folder there holds no patterns, and neither does a file that is too
// large, which gets a warning.
func (rs *Rules) readFolderFile(rel string) ([]byte, error) {
	fi, err := rs.r.Lstat(rel)
	switch {
	case err == nil && fi.Mode().IsRegular():
		data, readErr := rs.readFile(rs.r.AbsPath(rel))
		var tooLarge *bounded.TooLargeError
		if errors.As(readErr, &tooLarge) {
			rs.tooLarge(rel) // and no index version: Git did read the file
			return nil, nil
		}
		if !errors.Is(readErr, fs.ErrPermission) {
			return data, readErr
		}
		rs.warn(rel, readErr)
	case err == nil && fi.Mode()&fs.ModeSymlink != 0:
		rs.warn(rel, syscall.ELOOP) // what Git's open(O_NOFOLLOW) says about a link
	case err == nil:
		return nil, nil // a folder, or a special file mgit does not open
	case !isMissing(err):
		rs.warn(rel, err)
	}
	return rs.indexVersion(rel)
}

// indexVersion returns the contents of rel as the index has them, if the
// index marks it skip-worktree. Like a file, a version that is too large
// holds no patterns; Git counts the newline it adds only when the last
// line has none.
func (rs *Rules) indexVersion(rel string) ([]byte, error) {
	e := rs.ix.Get(rel)
	if e == nil || e.Stage != 0 || !e.SkipWorktree {
		return nil, nil
	}
	typ, data, err := rs.r.Objects.Read(e.Hash)
	if err == nil && typ != object.Blob {
		err = fmt.Errorf("%s is a %s, not a blob", e.Hash, typ)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	size := int64(len(data))
	if size > 0 && data[size-1] != '\n' {
		size++
	}
	if size > rs.maxSize {
		rs.tooLarge(rel)
		return nil, nil
	}
	return data, nil
}

// Match returns the pattern that decides whether the path p is ignored,
// or nil if no pattern matches it; p is ignored when the pattern is not
// Negated. p is a repository path ("a/b/c"), and kind says what it is, for
// the patterns that match folders only. This is Git's
// last_matching_pattern:
//
//   - First the folders above p, from the top: each one is matched against
//     the rules that apply to it, and the first one that is ignored decides
//     for p too, since Git never looks inside an ignored folder.
//   - Otherwise the .gitignore files of the folders of p decide, the
//     deepest first, then .git/info/exclude, then your own ignore file: the
//     first file with a matching pattern decides, with the last of its
//     patterns that matches.
//
// A pattern's Source is its file as Git names it in `check-ignore -v`:
// "a/b/.gitignore", ".git/info/exclude", or your own file's path.
func (rs *Rules) Match(p string, kind Kind) (*Pattern, error) {
	dir := "" // the folder that holds p, once the loop is done
	for range strings.Count(p, "/") {
		folder := p[:len(dir)+strings.IndexByte(p[len(dir):], '/')]
		pt, err := rs.ignoredFolder(folder, dir)
		if err != nil || pt != nil {
			return pt, err
		}
		dir = folder + "/"
	}
	return rs.lastMatch(p, dir, kind)
}

// Ignored reports whether the path p is ignored (see Match).
func (rs *Rules) Ignored(p string, kind Kind) (bool, error) {
	pt, err := rs.Match(p, kind)
	return pt != nil && !pt.Negated, err
}

// ignoredFolder returns the pattern that ignores the folder (a repository
// path, "a/b"), or nil if none does. parent is the folder that holds it
// ("" or "a/"), which is not ignored. The answer is remembered: a walk
// over the working tree asks once for every path inside the folder.
func (rs *Rules) ignoredFolder(folder, parent string) (*Pattern, error) {
	if pt, done := rs.ignoredFolders[folder]; done {
		return pt, nil
	}
	pt, err := rs.lastMatch(folder, parent, Folder)
	if err != nil {
		return nil, err
	}
	if pt != nil && pt.Negated {
		pt = nil
	}
	rs.ignoredFolders[folder] = pt
	return pt, nil
}

// lastMatch looks for the pattern that decides about p in the .gitignore
// files of the folders that hold it, from dir (the folder of p, "" or
// "a/b/") up to the top, and then in .git/info/exclude and your own file.
// Like Git, it reads all those .gitignore files first.
func (rs *Rules) lastMatch(p, dir string, kind Kind) (*Pattern, error) {
	lists := make([][]Pattern, 0, strings.Count(dir, "/")+1+len(rs.global))
	for range strings.Count(dir, "/") + 1 {
		patterns, err := rs.folder(dir)
		if err != nil {
			return nil, err
		}
		lists = append(lists, patterns)
		dir = parentFolder(dir)
	}
	m := matcher{rs: rs, path: p, name: lastPart(p), kind: kind}
	var found *Pattern
	for _, patterns := range append(lists, rs.global...) {
		if found = m.last(patterns); found != nil || m.err != nil {
			break
		}
	}
	return found, m.err
}

// lastPart returns the last part of the path p, after its last "/".
func lastPart(p string) string { return p[strings.LastIndexByte(p, '/')+1:] }

// parentFolder returns the folder that holds dir ("a/b/" -> "a/", "a/" ->
// ""). The top has no parent: it gives "".
func parentFolder(dir string) string {
	if dir == "" {
		return ""
	}
	return dir[:strings.LastIndexByte(dir[:len(dir)-1], '/')+1]
}

// matcher matches one path against lists of patterns.
type matcher struct {
	rs         *Rules
	path, name string // the path, and its last part
	kind       Kind   // what the path is; Unknown until a pattern needs to know
	err        error  // the first error, which stops the search
}

// last returns the last pattern of the list that matches, or nil. An
// error (a pattern too slow to match, see wildmatch.Match) goes to m.err.
func (m *matcher) last(patterns []Pattern) *Pattern {
	for i := len(patterns) - 1; i >= 0; i-- {
		p := &patterns[i]
		if p.DirOnly && !m.isFolder() {
			continue
		}
		ok, err := p.matches(m.path, m.name, m.rs.fold)
		if err != nil {
			m.err = fmt.Errorf("%s:%d: %w", p.Source, p.Line, err)
			return nil
		}
		if ok {
			return p
		}
	}
	return nil
}

// isFolder tells whether the path is a folder, looking at the working
// tree the first time if the caller did not say (Git's resolve_dtype). A
// path that cannot be looked at is no folder, as for Git.
func (m *matcher) isFolder() bool {
	if m.kind == Unknown {
		m.kind = File
		if fi, err := m.rs.r.Lstat(m.path); err == nil && fi.IsDir() {
			m.kind = Folder
		}
	}
	return m.kind == Folder
}
