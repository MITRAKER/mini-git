package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/MITRAKER/mini-git/internal/checkout"
	"github.com/MITRAKER/mini-git/internal/history"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/lockfile"
	"github.com/MITRAKER/mini-git/internal/merge"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/status"
)

const mergeUsage = "mgit merge [--ff-only | --no-ff] [-m <message>] <revision>"

type mergeOptions struct {
	name    string
	message string
	ffOnly  bool
	noFF    bool
}

func runMerge(args []string, out *output) error {
	fs := newFlagSet("merge")
	ffOnly := fs.Bool("ff-only", false, "refuse a merge that cannot fast-forward")
	noFF := fs.Bool("no-ff", false, "create a merge commit even if a fast-forward is possible")
	fs.Bool("no-edit", false, "accept the generated merge message (the default)")
	var messages stringList
	fs.Var(&messages, "m", "merge commit message")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || (*ffOnly && *noFF) {
		return usageError(mergeUsage)
	}
	r, err := findWorkTree()
	if err != nil {
		return err
	}
	options := mergeOptions{
		name: fs.Arg(0), message: history.CleanupMessage(history.JoinParagraphs(messages)),
		ffOnly: *ffOnly, noFF: *noFF,
	}
	return mergeRevision(r, options, out)
}

func mergeRevision(r *repo.Repo, opt mergeOptions, out *output) (err error) {
	if stateErr := checkMergeState(r); stateErr != nil {
		return stateErr
	}
	theirs, err := startCommit(r, opt.name)
	if err != nil {
		return err
	}
	ix, indexLock, err := index.ReadLocked(r.IndexPath())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, indexLock.Rollback()) }()
	head, err := r.Head()
	if err != nil {
		return err
	}
	plan, err := planMerge(r, ix, head, theirs, opt)
	if err != nil {
		return err
	}
	if plan.hash == head.Commit && head.HasCommit {
		out.printf("Already up to date.\n")
		return nil
	}
	if updateErr := plan.install(r, head, ix, indexLock); updateErr != nil {
		return updateErr
	}
	plan.report(r, head, out)
	return nil
}

func (p mergePlan) install(r *repo.Repo, head repo.Head, ix *index.Index, indexLock *lockfile.Lock) (err error) {
	target, err := r.HeadTarget()
	if err != nil {
		return err
	}
	refLock, err := r.PrepareRefUpdate(target, p.hash, head.Commit, head.HasCommit)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, refLock.Rollback()) }()
	current, err := r.HeadTarget()
	if err != nil {
		return err
	}
	if current != target || headRef(head) != target {
		return errors.New("HEAD changed while this command was running")
	}
	if applyErr := p.apply(r, ix, indexLock); applyErr != nil {
		return applyErr
	}
	return refLock.Commit()
}

func checkMergeState(r *repo.Repo) error {
	_, err := os.Lstat(filepath.Join(r.GitDir, "MERGE_HEAD"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	return errors.New("resolve the merge already in progress with git before merging again")
}

func headRef(head repo.Head) string {
	if head.Branch == "" {
		return "HEAD"
	}
	return "refs/heads/" + head.Branch
}

type mergePlan struct {
	hash     object.Hash
	fast     bool
	from, to map[string]history.File
}

func planMerge(r *repo.Repo, ix *index.Index, head repo.Head, theirs object.Hash, opt mergeOptions) (mergePlan, error) {
	if !head.HasCommit {
		if opt.noFF {
			return mergePlan{}, errors.New("cannot create a merge commit before the first commit")
		}
		files, err := history.CommitFiles(r.Objects, theirs)
		return mergePlan{hash: theirs, fast: true, to: files}, err
	}
	base, err := merge.Base(r.Objects, head.Commit, theirs)
	if err != nil {
		return mergePlan{}, err
	}
	switch {
	case base == theirs:
		return mergePlan{hash: head.Commit}, nil
	case opt.ffOnly && base != head.Commit:
		return mergePlan{}, errors.New("not possible to fast-forward")
	}
	ours, err := history.CommitFiles(r.Objects, head.Commit)
	if err != nil {
		return mergePlan{}, err
	}
	incoming, err := history.CommitFiles(r.Objects, theirs)
	if err != nil {
		return mergePlan{}, err
	}
	if base == head.Commit && !opt.noFF {
		return mergePlan{hash: theirs, fast: true, from: ours, to: incoming}, nil
	}
	return threeWayPlan(r, ix, head, theirs, base, ours, incoming, opt)
}

func threeWayPlan(r *repo.Repo, ix *index.Index, head repo.Head, theirs, base object.Hash, ours, incoming map[string]history.File, opt mergeOptions) (mergePlan, error) {
	if !mergeIndexMatches(ix, ours) {
		return mergePlan{}, errors.New("commit or unstage your index changes before creating a merge commit")
	}
	ancestor, err := history.CommitFiles(r.Objects, base)
	if err != nil {
		return mergePlan{}, err
	}
	result, err := merge.Trees(r.Objects, ancestor, ours, incoming)
	if err != nil {
		return mergePlan{}, err
	}
	message := opt.message
	if message == "" {
		message = defaultMergeMessage(r, opt.name, head.Branch)
	}
	hash, err := mergeCommit(r, result, []object.Hash{head.Commit, theirs}, message)
	return mergePlan{hash: hash, from: ours, to: result}, err
}

func mergeIndexMatches(ix *index.Index, files map[string]history.File) bool {
	if len(ix.Entries) != len(files) {
		return false
	}
	for _, e := range ix.Entries {
		f := files[e.Path]
		if e.Stage != 0 || e.Mode != f.Mode || e.Hash != f.Hash {
			return false
		}
	}
	return true
}

func defaultMergeMessage(r *repo.Repo, name, destination string) string {
	suffix := "\n"
	if destination != "" && destination != "master" {
		suffix = " into " + destination + "\n"
	}
	if ref, err := repo.BranchRef(name); err == nil {
		if _, exists, err := r.ResolveRef(ref); err == nil && exists {
			return fmt.Sprintf("Merge branch '%s'%s", name, suffix)
		}
	}
	if ref, err := tagRef(name); err == nil {
		if _, exists, err := r.ResolveRef(ref); err == nil && exists {
			return fmt.Sprintf("Merge tag '%s'%s", name, suffix)
		}
	}
	return fmt.Sprintf("Merge commit '%s'%s", name, suffix)
}

func mergeCommit(r *repo.Repo, files map[string]history.File, parents []object.Hash, message string) (object.Hash, error) {
	entries := make([]*index.Entry, 0, len(files))
	for name, f := range files {
		entries = append(entries, &index.Entry{Path: name, Mode: f.Mode, Hash: f.Hash})
	}
	tree, err := history.WriteTree(r.Objects, entries)
	if err != nil {
		return object.Hash{}, err
	}
	c, err := history.NewCommitData(r, tree, parents, message)
	if err != nil {
		return object.Hash{}, err
	}
	return history.WriteCommit(r.Objects, c)
}

func (p mergePlan) apply(r *repo.Repo, ix *index.Index, lock *lockfile.Lock) error {
	newIx, err := checkout.Switch(r, ix, p.from, p.to, cwdPath(r))
	if err != nil {
		return err
	}
	status.CheckRacy(r, newIx)
	return newIx.CommitLocked(lock)
}

func (p mergePlan) report(r *repo.Repo, head repo.Head, out *output) {
	if p.fast {
		if head.HasCommit {
			out.printf("Updating %s..%s\n", r.Objects.Abbrev(head.Commit, 7), r.Objects.Abbrev(p.hash, 7))
		}
		out.printf("Fast-forward\n")
		return
	}
	out.printf("Merge commit %s\n", r.Objects.Abbrev(p.hash, 7))
}
