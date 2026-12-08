package kernel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// A commit citation names its repository as commit:<owner>/<repo>@<sha>
// when the commit is in a repository tafereel has no checkout of. Such a
// commit is checked in a mirror: a bare clone of the repository's commits
// alone (no trees or blobs), kept under the user's cache and fetched only on
// an evidence write or a verify, never on the hook or an in-line read. Only
// a repository the task's objective lists in its repos may be cited, so an
// agent cannot prove work with a commit on the main branch of a repository
// it controls.

// repoRe is an <owner>/<repo> name as GitHub spells one.
var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// MaxRepos caps the repositories one objective may list.
const MaxRepos = 20

// checkRepoName says what is wrong with an <owner>/<repo> name; "" when
// nothing is.
func checkRepoName(r string) string {
	owner, name, _ := strings.Cut(r, "/")
	if !repoRe.MatchString(r) || owner == "." || owner == ".." || name == "." || name == ".." {
		return fmt.Sprintf("repository %q is not <owner>/<repo>", r)
	}
	return ""
}

// CommitRepo splits a commit citation's value: "<owner>/<repo>@<sha>" into
// the repository and the sha, a bare "<sha>" into "" and the sha.
func CommitRepo(v string) (repo, oid string) {
	if r, o, ok := strings.Cut(v, "@"); ok && strings.Contains(r, "/") {
		return r, o
	}
	return "", v
}

// mirrorURL is where a repository's mirror fetches from; a test points it
// at a local repository.
var mirrorURL = func(repo string) string { return "https://github.com/" + repo + ".git" }

// mirrorRoot is the directory mirrors are kept in; a test points it at its
// own.
var mirrorRoot = func() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "tafereel", "mirrors")
}

// mirrorDir is where repo's mirror is kept.
func mirrorDir(repo string) string {
	return filepath.Join(mirrorRoot(), filepath.FromSlash(repo)+".git")
}

// fetchMirror brings repo's mirror up to date, making it first if there is
// none: its branches, as origin's remote-tracking refs, and origin's HEAD.
// Like fetchOrigin it keeps the user's global config for credentials, with
// hooks off, and is bounded by fetchCap.
func fetchMirror(repo string) (string, error) {
	if why := checkRepoName(repo); why != "" {
		return "", errors.New(why)
	}
	dir := mirrorDir(repo)
	run := func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), fetchCap)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		for _, args := range [][]string{
			{"init", "--bare", "--quiet"},
			{"remote", "add", "origin", mirrorURL(repo)},
			{"config", "remote.origin.promisor", "true"},
			{"config", "remote.origin.partialclonefilter", "tree:0"},
		} {
			if err := run(args...); err != nil {
				os.RemoveAll(dir)
				return "", err
			}
		}
	}
	fetches.Add(1)
	if err := run("fetch", "--quiet", "--no-tags", "--no-auto-maintenance", "--filter=tree:0", "origin"); err != nil {
		return "", fmt.Errorf("repository %s unreachable: %w", repo, err)
	}
	if err := run("remote", "set-head", "origin", "--auto"); err != nil {
		return "", fmt.Errorf("repository %s has no default branch: %w", repo, err)
	}
	return dir, nil
}

// checkRepoCommit checks a commit cited in repo, which objective lists or
// not: refused when it does not, or when the mirror, fetched, lacks it.
func checkRepoCommit(repo, oid, objective string, repos []string) error {
	if !listed(repos, repo) {
		return fmt.Errorf("%w: commit %s is in %s, which objective %q does not list among its repos; cite it bare as commit:%s if your code checkout has it, or a person or their planner adds the repository with tafereel objective -repos", ErrBadRef, oid, repo, objective, oid)
	}
	dir, err := fetchMirror(repo)
	if err != nil {
		return fmt.Errorf("%w: commit %s not checked: %v", ErrBadRef, oid, err)
	}
	if _, err := (Repo{Dir: dir}).git("", "cat-file", "-e", oid+"^{commit}"); err != nil {
		return fmt.Errorf("%w: commit %s is not in %s, even after fetching it", ErrBadRef, oid, repo)
	}
	return nil
}

// listed says repos names repo, without case, as GitHub matches names.
func listed(repos []string, repo string) bool {
	for _, r := range repos {
		if strings.EqualFold(r, repo) {
			return true
		}
	}
	return false
}

// offInRepos says which of cited, each "<owner>/<repo>@<sha>", the default
// branch of its repository does not reach, fetching each listed
// repository's mirror once; a commit in a repository repos does not list is
// off, and so is one its mirror lacks (missing too). checked says some
// mirror's default branch was read.
func offInRepos(cited []string, repos []string) (checked bool, off, missing map[string]bool) {
	off, missing = map[string]bool{}, map[string]bool{}
	byRepo := map[string][]string{}
	var order []string
	for _, c := range cited {
		repo, oid := CommitRepo(c)
		if !listed(repos, repo) {
			off[c] = true
			continue
		}
		if _, ok := byRepo[repo]; !ok {
			order = append(order, repo)
		}
		byRepo[repo] = append(byRepo[repo], oid)
	}
	for _, repo := range order {
		oids := byRepo[repo]
		dir, err := fetchMirror(repo)
		var branch string
		var found, offHere map[string]bool
		if err == nil {
			branch, found, offHere = offBranchIn(dir, oids)
		}
		if branch != "" {
			checked = true
		}
		for _, oid := range oids {
			c := repo + "@" + oid
			switch {
			case branch == "" || !found[oid]:
				off[c], missing[c] = true, branch != ""
			case offHere[oid]:
				off[c] = true
			}
		}
	}
	return checked, off, missing
}
