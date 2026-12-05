// Package ignore applies Git's worktree exclusion rules to untracked paths.
package ignore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/MITRAKER/mini-git/internal/bounded"
	"github.com/MITRAKER/mini-git/internal/config"
	"github.com/MITRAKER/mini-git/internal/repo"
)

const maxIgnoreFile = 100 << 20 // Git's limit for an ignore file

// Checker caches ignore rules and directory decisions for one command.
type Checker struct {
	r           *repo.Repo
	ignoreCase  bool
	global      []rule
	folders     map[string][]rule
	ignoredDirs map[string]bool
}

// Load reads global and repository exclusions. Per-directory .gitignore
// files are loaded as needed in order from the root to the path's parent.
func Load(r *repo.Repo) (*Checker, error) {
	cfg, err := config.Load(r.GitDir)
	if err != nil {
		return nil, err
	}
	c := &Checker{r: r, folders: map[string][]rule{}, ignoredDirs: map[string]bool{}}
	switch strings.ToLower(cfg.Value("core.ignorecase")) {
	case "true", "yes", "on", "1":
		c.ignoreCase = true
	}
	for _, file := range []string{personalFile(cfg), filepath.Join(r.GitDir, "info", "exclude")} {
		rules, err := c.read(file)
		if err != nil {
			return nil, err
		}
		c.global = append(c.global, rules...)
	}
	return c, nil
}

func personalFile(cfg *config.Config) string {
	if filename, configured := cfg.Get("core.excludesfile"); configured {
		if name, ok := strings.CutPrefix(filename, "~/"); ok {
			if home, err := os.UserHomeDir(); err == nil {
				return filepath.Join(home, filepath.FromSlash(name))
			}
			return ""
		}
		return filename
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "git", "ignore")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "git", "ignore")
	}
	return ""
}

func (c *Checker) read(filename string) ([]rule, error) {
	if filename == "" {
		return nil, nil
	}
	fi, err := os.Stat(filename)
	switch {
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission):
		return nil, nil
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		return nil, nil
	}
	data, err := bounded.ReadFile(filename, maxIgnoreFile)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseRules(string(data), c.ignoreCase), nil
}

func (c *Checker) folderRules(dir string) ([]rule, error) {
	if rules, loaded := c.folders[dir]; loaded {
		return rules, nil
	}
	file := repo.JoinPath(dir, ".gitignore")
	fi, err := c.r.Lstat(file)
	switch {
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission):
		c.folders[dir] = nil
		return nil, nil
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		c.folders[dir] = nil // Git does not follow worktree .gitignore symlinks
		return nil, nil
	}
	rules, err := c.read(c.r.AbsPath(file))
	if err == nil {
		c.folders[dir] = rules
	}
	return rules, err
}

// Ignored reports whether the path is excluded. A directory excluded by its
// parent's rules cannot be reopened by a rule for one of its children.
// Callers still check the index because ignore rules never untrack files.
func (c *Checker) Ignored(name string, isDir bool) (bool, error) {
	parts := strings.Split(name, "/")
	dir := ""
	for i, part := range parts {
		child := repo.JoinPath(dir, part)
		directory := isDir || i < len(parts)-1
		ignored, known := c.ignoredDirs[child]
		if !directory || !known {
			var err error
			ignored, err = c.match(parts[:i+1], directory)
			if err != nil {
				return false, err
			}
			if directory {
				c.ignoredDirs[child] = ignored
			}
		}
		if ignored {
			return true, nil
		}
		dir = child
	}
	return false, nil
}

func (c *Checker) match(parts []string, dir bool) (bool, error) {
	base, parent := parts[len(parts)-1], ""
	ignored := decide(c.global, strings.Join(parts, "/"), base, dir, false)
	for i, part := range parts {
		rules, err := c.folderRules(parent)
		if err != nil {
			return false, err
		}
		if len(rules) != 0 {
			ignored = decide(rules, strings.Join(parts[i:], "/"), base, dir, ignored)
		}
		parent = repo.JoinPath(parent, part)
	}
	return ignored, nil
}

func decide(rules []rule, rel, base string, dir, ignored bool) bool {
	for _, r := range rules {
		name := base
		if r.anchored {
			name = rel
		}
		if (!r.onlyDir || dir) && r.pattern.MatchString(name) {
			ignored = !r.negated
		}
	}
	return ignored
}
