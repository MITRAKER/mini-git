package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/MITRAKER/mini-git/internal/config"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/quote"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/status"
	"github.com/MITRAKER/mini-git/internal/untracked"
)

const statusUsage = "mgit status [-s | --short] [-u[<mode>] | --untracked-files[=<mode>]] [--ignored[=<mode>]]"

// statusArgs are the options of mgit status.
type statusArgs struct {
	short                    bool
	untrackedArg, ignoredArg string // the values of -u and --ignored, as given
	opts                     status.Options
}

// mgit status [-s] [-u<mode>] [--ignored[=<mode>]]
func runStatus(args []string, out *output) error {
	a, err := parseStatusArgs(args)
	if err != nil {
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
	res, err := status.Compute(r, ix, a.opts)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	if a.short {
		printShortStatus(out, res)
	} else {
		printLongStatus(r, out, res, a.opts)
	}
	return nil
}

// parseStatusArgs reads the options of mgit status. It reads them by hand:
// -u and --ignored take a value only when it is stuck to them ("-uno",
// "--ignored=matching"), which the flag package cannot do. As in Git, the
// last one given wins.
func parseStatusArgs(args []string) (statusArgs, error) {
	a := statusArgs{untrackedArg: "normal", ignoredArg: "no"}
	for _, arg := range args {
		if err := a.option(arg); err != nil {
			return a, err
		}
	}
	err := a.setModes()
	return a, err
}

// option reads one option.
func (a *statusArgs) option(arg string) error {
	switch {
	case arg == "-s" || arg == "--short":
		a.short = true
	case arg == "--long":
		a.short = false
	case arg == "-h" || arg == "--help":
		return usageError(statusUsage)
	case !strings.HasPrefix(arg, "-"):
		return fmt.Errorf("mgit status does not take paths: %q\n%w", arg, usageError(statusUsage))
	case !a.modeOption(arg):
		return fmt.Errorf("unknown option %q\n%w", arg, usageError(statusUsage))
	}
	return nil
}

// modeOption reads -u or --ignored, and reports whether arg is one of them.
func (a *statusArgs) modeOption(arg string) bool {
	switch {
	case arg == "-u" || arg == "--untracked-files":
		a.untrackedArg = "all"
	case strings.HasPrefix(arg, "-u"):
		a.untrackedArg = arg[len("-u"):]
	case strings.HasPrefix(arg, "--untracked-files="):
		a.untrackedArg = arg[len("--untracked-files="):]
	case arg == "--no-untracked-files":
		a.untrackedArg = "normal"
	case arg == "--ignored":
		a.ignoredArg = "traditional"
	case strings.HasPrefix(arg, "--ignored="):
		a.ignoredArg = arg[len("--ignored="):]
	case arg == "--no-ignored":
		a.ignoredArg = "no"
	default:
		return false
	}
	return true
}

// setModes reads the values of -u and --ignored, which must be spelled
// exactly as Git spells them. Since Git 2.45, -u also takes a yes-or-no
// value, the way a config file says it: -ufalse is -uno, -utrue (or -u1)
// is -unormal.
func (a *statusArgs) setModes() error {
	mode := a.untrackedArg
	if yes, ok := config.ParseBool(mode); ok {
		mode = "no"
		if yes {
			mode = "normal"
		}
	}
	switch mode {
	case "no":
		a.opts.Untracked = status.NoUntracked
	case "normal":
		a.opts.Untracked = status.NormalUntracked
	case "all":
		a.opts.Untracked = status.AllUntracked
	default:
		return fmt.Errorf("invalid untracked files mode '%s'", a.untrackedArg)
	}
	switch a.ignoredArg {
	case "no":
		a.opts.Ignored = untracked.HideIgnored
	case "traditional":
		a.opts.Ignored = untracked.ShowIgnored
	case "matching":
		a.opts.Ignored = untracked.MatchIgnored
	default:
		return fmt.Errorf("invalid ignored mode '%s'", a.ignoredArg)
	}
	if a.opts.Ignored == untracked.MatchIgnored && a.opts.Untracked == status.NoUntracked {
		return errors.New("unsupported combination of ignored and untracked-files arguments")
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
	for _, p := range res.Ignored {
		out.printf("!! %s\n", quote.PathWithSpaces(p))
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

func printLongStatus(r *repo.Repo, out *output, res *status.Result, opts status.Options) {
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
	printSection(out, "Changes to be committed:", "these will go into the next commit", staged)
	printSection(out, "Changes not staged for commit:", `use "mgit add <file>..." to stage them`, unstaged)
	printSection(out, "Untracked files:", `use "mgit add <file>..." to start tracking them`, quotePaths(res.Untracked))
	printSection(out, "Ignored files:", `use "mgit add -f <file>..." to add them anyway`, quotePaths(res.Ignored))
	hidden := opts.Untracked == status.NoUntracked
	switch {
	case hidden && len(staged) > 0:
		out.printf("\nUntracked files not listed (use -u option to show untracked files)\n")
	case len(staged)+len(unstaged)+len(res.Untracked) > 0:
	case hidden:
		out.printf("\nnothing to commit (use -u to show untracked files)\n")
	default:
		out.printf("\nnothing to commit, working tree clean\n")
	}
}

// quotePaths quotes each path the way the long status format shows it.
func quotePaths(paths []string) []string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = quote.Path(p)
	}
	return quoted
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
