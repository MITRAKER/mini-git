package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MITRAKER/mini-git/internal/config"
	"github.com/MITRAKER/mini-git/internal/history"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/revision"
)

const tagPrefix = "refs/tags/"
const tagUsage = "mgit tag [-a -m <message>] <name> [<object>] | mgit tag [-l] | mgit tag -d <name>..."

func runTag(args []string, out *output) error {
	fs := newFlagSet("tag")
	annotate := fs.Bool("a", false, "create an annotated tag")
	list := fs.Bool("l", false, "list tags")
	fs.BoolVar(list, "list", false, "list tags")
	remove := fs.Bool("d", false, "delete tags")
	fs.BoolVar(remove, "delete", false, "delete tags")
	var messages stringList
	fs.Var(&messages, "m", "tag message (also creates an annotated tag)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	annotated := *annotate || len(messages) > 0
	if invalidTagOptions(*list, *remove, annotated, fs.NArg()) {
		return usageError(tagUsage)
	}
	r, err := findRepo()
	if err != nil {
		return err
	}
	switch {
	case *remove:
		return deleteTags(r, fs.Args(), out)
	case fs.NArg() == 0:
		return listTags(r, out)
	case fs.NArg() > 2:
		return usageError(tagUsage)
	}
	return createTag(r, fs.Arg(0), fs.Arg(1), annotated, messages)
}

func invalidTagOptions(list, remove, annotated bool, names int) bool {
	return (list && (names > 0 || remove)) || (annotated && (list || remove || names == 0))
}

func tagRef(name string) (string, error) {
	ref := tagPrefix + name
	if err := repo.CheckRefName(ref); err != nil || strings.HasPrefix(name, "-") {
		return "", fmt.Errorf("'%s' is not a valid tag name", name)
	}
	return ref, nil
}

func listTags(r *repo.Repo, out *output) error {
	refs, _, err := r.ListRefs(tagPrefix)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		out.printf("%s\n", strings.TrimPrefix(ref.Name, tagPrefix))
	}
	return nil
}

func createTag(r *repo.Repo, name, target string, annotated bool, messages []string) error {
	ref, err := tagRef(name)
	if err != nil {
		return err
	}
	if target == "" {
		target = "HEAD"
	}
	h, err := revision.Resolve(r, target)
	if err != nil {
		return fmt.Errorf("cannot tag '%s': %w", target, err)
	}
	typ, _, err := r.Objects.Read(h)
	if err != nil {
		return err
	}
	if annotated {
		h, err = annotatedTag(r, name, h, typ, messages)
		if err != nil {
			return err
		}
	}
	return r.CreateRef(ref, h)
}

func annotatedTag(r *repo.Repo, name string, h object.Hash, typ object.Type, messages []string) (object.Hash, error) {
	if len(messages) == 0 {
		return object.Hash{}, errors.New("an annotated tag needs a message (-m)")
	}
	cfg, err := config.Load(r.GitDir)
	if err != nil {
		return object.Hash{}, err
	}
	tagger, err := history.Identity(cfg, history.Committer, time.Now())
	if err != nil {
		return object.Hash{}, err
	}
	message := history.CleanupMessage(history.JoinParagraphs(messages))
	body := fmt.Sprintf("object %s\ntype %s\ntag %s\ntagger %s\n\n%s", h, typ, name, tagger, message)
	return r.Objects.Write(object.Tag, []byte(body))
}

func deleteTags(r *repo.Repo, names []string, out *output) error {
	if len(names) == 0 {
		return usageError(tagUsage)
	}
	var failures []error
	for _, name := range names {
		h, err := deleteTag(r, name)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		out.printf("Deleted tag '%s' (was %s)\n", name, r.Objects.Abbrev(h, 7))
	}
	return errors.Join(failures...)
}

func deleteTag(r *repo.Repo, name string) (object.Hash, error) {
	ref, err := tagRef(name)
	if err != nil {
		return object.Hash{}, err
	}
	h, exists, err := r.ResolveRef(ref)
	if err == nil && !exists {
		err = fmt.Errorf("tag '%s' not found", name)
	}
	if err != nil {
		return object.Hash{}, err
	}
	if target, symbolic, err := r.SymrefTarget(ref); err != nil || symbolic {
		if err != nil {
			return object.Hash{}, err
		}
		return h, r.DeleteSymref(ref, target)
	}
	return h, r.DeleteRef(ref, h)
}
