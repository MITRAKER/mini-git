# mini-git

[![CI](https://github.com/MITRAKER/mini-git/actions/workflows/ci.yml/badge.svg)](https://github.com/MITRAKER/mini-git/actions/workflows/ci.yml)
[![CodeQL](https://github.com/MITRAKER/mini-git/actions/workflows/codeql.yml/badge.svg)](https://github.com/MITRAKER/mini-git/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/MITRAKER/mini-git/badge)](https://scorecard.dev/viewer/?uri=github.com/MITRAKER/mini-git)
[![Go Report Card](https://goreportcard.com/badge/github.com/MITRAKER/mini-git)](https://goreportcard.com/report/github.com/MITRAKER/mini-git)
[![Go Reference](https://pkg.go.dev/badge/github.com/MITRAKER/mini-git.svg)](https://pkg.go.dev/github.com/MITRAKER/mini-git)
[![Go version](https://img.shields.io/github/go-mod/go-version/MITRAKER/mini-git)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A small version of Git written from scratch in Go, to learn how Git works
inside: content-addressable storage, the index, trees, commits, refs,
diffs and ignore rules.

mgit reads and writes **the same on-disk format as Git**, so the real `git`
can read a repository made by mgit, and mgit can read one made by Git. The test
suite uses that to check every result against Git itself.

> **Learning?** Start with [LEARNING.md](LEARNING.md): one lesson per step,
> explaining how and why each part was built, with exercises.

> **Why it's built this way:** [the story behind the build](#the-story-behind-the-build)
> covers the thinking, the tools I chose and the ones I passed on, and what I learned.

## Status

| Step | Commands | State |
|------|----------|-------|
| 1. Object store | `init`, `hash-object`, `cat-file` | done |
| 2. Index | `add`, `status`, `ls-files` | done |
| 3. History | `commit`, `log`, `rev-parse`, `write-tree`, `commit-tree` | done |
| Engineering | CI/CD, linters, security scanning, NASA/JPL coding rules | done |
| 4. Branches | `branch`, `checkout` | done |
| 5. Diff | `diff` | done |
| 6a. Ignoring files | `.gitignore`, `status --ignored`, `add -f`, `check-ignore` | done |
| 6b. Tags | `tag` | done |
| 6c. Merge | `merge` | done |

## Quick start

```sh
make build            # or: go build -o mgit ./cmd/mgit

mkdir demo && cd demo
../mgit init
echo "hello world" > hello.txt
../mgit add hello.txt
../mgit status
../mgit commit -m "First commit"     # uses user.name and user.email from git config
../mgit log
../mgit rev-parse HEAD^{tree}
echo "hello again" >> hello.txt
../mgit diff                         # what changed, as git diff shows it
../mgit checkout -b topic            # a new branch, and switch to it
../mgit branch
echo "*.log" > .gitignore && touch debug.log
../mgit status --short --ignored     # debug.log is listed as ignored
../mgit check-ignore -v debug.log    # and here is the rule that hides it
git log               # real Git understands the repository too
```

## Step 6 walkthrough

[Watch the terminal recording](docs/step-6-demo.mp4). The demo stages files
with ignore rules, combines two branches, rejects an overlapping edit, and
reads an annotated mgit tag with Git.

- `mgit merge <revision>` fast-forwards when possible or creates a two-parent
  commit from a single common base. `--ff-only` requires a fast-forward.
  `--no-ff` forces a merge commit when the branches are related. Supply `-m`
  before the revision to set its message.
- `mgit status` and `mgit add` apply nested `.gitignore` files, `.git/info/exclude`,
  and Git's global excludes. Rules can include negation and `**`. Previously
  tracked files stay tracked. `mgit status --ignored` lists what the rules hide,
  `mgit add -f` adds it anyway, and `mgit check-ignore -v` names the rule.
- `mgit tag [<name> [<object>]]` lists or creates lightweight tags. Use
  `mgit tag -a -m "Release notes" v1.0` for an annotated tag and
  `mgit tag -d v1.0` to delete it.

The merge engine combines straightforward path changes and non-overlapping
text edits. Overlapping edits, binary conflicts, and file/directory collisions
are reported before changing the index or working tree. Rename detection,
custom merge drivers, signed tags, recursive merge bases, and a Git-style
conflict resolution session are outside this implementation.

## Layout

```
cmd/mgit/           command-line entry point, one file per group of commands
internal/object/    objects: hashing, zlib storage, trees, commits, pack indexes
internal/repo/      finding/creating repositories, HEAD, refs and packed-refs
internal/index/     the staging area in Git's binary index format
internal/status/    comparing HEAD, the index and the working tree
internal/untracked/ finding untracked and ignored files, as Git's folder walk does
internal/ignore/    reading .gitignore files and deciding which pattern applies
internal/wildmatch/ matching paths against wildcards, as Git's wildmatch does
internal/history/   index -> trees -> commits, identity, walking history
internal/revision/  names like HEAD~2, main, v1.0^{} and HEAD:path
internal/checkout/  switching the files and the index from one commit to another
internal/merge/     finding a common ancestor and combining two snapshots
internal/diff/      comparing two texts line by line, as Git's xdiff does
internal/patch/     finding the files that differ, and printing them as patches
internal/attr/      reading .gitattributes, to refuse what mgit cannot follow yet
internal/config/    reading .gitconfig files
internal/lockfile/  safe file updates with <file>.lock
internal/bounded/   reading files and input with a size limit
e2e/                end-to-end tests that compare mgit with real git
docs/               the coding standard (NASA/JPL "Power of Ten", in Go)
.github/            CI/CD workflows, Dependabot, issue and pull request templates
Makefile            build, test, lint, coverage and release tasks (make help)
```

## Engineering

mini-git is built like production software, and
[lesson 4](LEARNING.md#lesson-4-professional-engineering) explains every
piece:

- **Git is the test oracle.** The end-to-end tests run mgit and the real git
  on the same repositories and compare the results, down to identical commit
  hashes.
- **Every pull request runs CI:** the tests with the race detector on Linux
  and macOS with the two supported Go releases, about 40 linters with zero
  warnings allowed, a test-coverage minimum of 80% (unit and end-to-end tests
  together), govulncheck, and a cross-compile for six platforms. CodeQL,
  dependency review and OpenSSF Scorecard scan for security problems.
- **NASA/JPL coding rules.** The code follows a Go version of the "Power of
  Ten" rules for safety-critical code: no recursion, a fixed limit on every
  loop and every read, short functions, every error checked. See
  [docs/CODING_STANDARD.md](docs/CODING_STANDARD.md).
- **Automated releases.** Pushing a version tag builds binaries for Linux,
  macOS and Windows with SHA-256 checksums and publishes a GitHub Release with
  the notes from the [changelog](CHANGELOG.md).

## Development

```sh
make test     # unit tests, and end-to-end tests against real git
make check    # everything CI runs: format, vet, lint, race, coverage, govulncheck
make help     # every task
```

The end-to-end tests need `git` installed. See [CONTRIBUTING.md](CONTRIBUTING.md)
for the workflow, [SECURITY.md](SECURITY.md) to report a vulnerability, and
[CHANGELOG.md](CHANGELOG.md) for what changed. mini-git is released under the
[MIT License](LICENSE).

## The story behind the build

### Why I built it

I used Git every day as a list of commands, and when something went wrong I
was guessing. Underneath, Git is two simple ideas: a key-value store where the
key is the hash of the value, and a few small files that point at objects. I
built mgit to replace guessing with understanding, from the object store up
to diff and merge.

### How I thought about it

**The one decision everything rests on: the same on-disk format as Git.** I
could have invented a simpler format. Writing exactly what Git writes costs
more care (binary formats, exact byte layouts), but it buys something better:
the real `git` becomes the answer key. The end-to-end tests run mgit and Git
on the same repositories and compare everything, down to identical commit
hashes. When mgit and Git disagree, Git is right, unless I decided otherwise
on purpose and wrote down why.

I built it bottom to top, the way Git itself is layered: objects, then the
index and `status`, then commits and history, then a pause to put the
engineering standards in place, then branches and checkout, diff, ignore
rules, tags and merge. Each step has a lesson in [LEARNING.md](LEARNING.md).

### The tools I chose, and the ones I didn't

| Need | I chose | I passed on | Why |
|---|---|---|---|
| Language | Go, standard library only | Third-party modules | Every dependency is code you run without having read it. mgit has none outside Go's standard library, so there is nothing to audit but my own code |
| Correctness | Differential testing against real Git ("twins": the same repository built twice, one command run by each tool) | Writing expected outputs by hand | Hand-written expectations encode my own misunderstandings. Git's output can't |
| Writing files | Temp file plus atomic rename, and Git's `<file>.lock` protocol | Writing in place | A crash halfway through must never leave a broken object with a valid-looking name |
| Diff | Myers' algorithm, plus Git's heuristics around it (sliding, indent heuristic, cost limits) | | To print byte-for-byte the patches Git prints, I had to do what Git's xdiff does, not just something correct |
| Code standard | NASA/JPL "Power of Ten", in Go: no recursion, a fixed limit on every loop and every read, every error checked ([docs/CODING_STANDARD.md](docs/CODING_STANDARD.md)) | Style guides alone | A repository is untrusted input. A bounded read stops a zlib bomb; no recursion stops a loop of symbolic refs from hanging |
| CI | About 40 linters with zero warnings, the race detector on Linux and macOS, an 80% coverage floor, govulncheck, CodeQL, OpenSSF Scorecard, six-platform cross-compile | | Each tool catches a different kind of mistake, and all of them run on every pull request |

### Trade-offs I accepted

- **mgit differs from Git on purpose in a few places**, and each one is a
  decision with a test. It keeps no reflog. It refuses to delete a branch
  that HEAD points to through a link, where Git leaves HEAD dangling. It
  refuses a checkout that would silently drop staged work, where Git deletes
  it. It finds every problem before changing any file, where Git can stop
  halfway.
- **No packed objects, no network.** mgit reads Git's pack indexes so its
  short hashes match Git's, but it says so and stops when an object is only
  in a pack, and it has no fetch or push. Leaving those out keeps the core
  ideas readable.

### What I learned

- **Strict rules find real bugs.** Turning on the checks in lesson 4 found
  six bugs in code that already passed its tests, including a zlib bomb, lost
  output reported as success, the wrong exit status for usage errors (Git
  uses 129 and scripts rely on it) and a malformed tree that `hash-object`
  would happily store.
- **Fuzzers and random tests see what I don't.** The diff engine is compared
  with `git diff --no-index` on thousands of generated texts, each generator
  aimed at a rare path, and a fuzzer found a bug there. Then a review by
  reviewers who hadn't written the code read Git's source part by part and found
  fifteen more problems.
- **Edge cases are the job.** A folder that becomes a file, a link where a
  folder was, a branch in another worktree: Git handles each one, so mgit has
  to decide what to do about each one too.

### Skills this project shows

**Hard skills:** Go, file formats and binary parsing (objects, trees, the
index, packed refs), content-addressable storage, SHA-1 and zlib, crash-safe
file updates, the Myers diff algorithm, wildcard matching as Git does it,
differential and fuzz testing, CI/CD with GitHub Actions, golangci-lint,
govulncheck, CodeQL, OpenSSF Scorecard, and automated multi-platform releases.

**Soft skills:** curiosity that goes below the surface of a daily tool,
patience with edge cases, documenting every deliberate difference instead of
hiding it, and teaching: LEARNING.md is written so a reader could rebuild
each step.

I built this with Claude Code as a pair programmer. I set the direction, made
the design calls, reviewed every change and held it to the checks above.
