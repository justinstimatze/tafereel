package kernel

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ReadmeBranch is the branch a workspace shows people who open its
// repository: it holds README.md alone, a pointer for whoever was sent the
// link. The work lives under refs/tafereel/, which a normal clone and a
// git host's page never show.
const ReadmeBranch = "refs/heads/main"

// ErrNotReadmeOnly is a main branch that holds more than README.md: the
// repository is not tafereel's alone, so its branch is left as it is.
var ErrNotReadmeOnly = errors.New("the main branch holds more than README.md")

// RemoteURL is the address of the remote this clone pushes to, or "" for a
// local-only repository.
func (r Repo) RemoteURL() string {
	if r.LocalOnly() {
		return ""
	}
	u, err := r.git("", "config", "--get", "remote."+r.Remote+".url")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u)
}

// readmeTip is main's tip where it is the store: the remote's, fetched so
// its tree can be read, or this repository's own when it is local-only.
func (r Repo) readmeTip() (string, error) {
	if r.LocalOnly() {
		return r.resolve(ReadmeBranch), nil
	}
	out, err := r.net("ls-remote", r.Remote, ReadmeBranch)
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return "", nil
	}
	if _, err := r.net("fetch", "-q", "--no-tags", r.Remote, ReadmeBranch); err != nil {
		return "", err
	}
	return f[0], nil
}

// WriteReadme puts text as README.md, alone, on the workspace's main branch,
// in a commit signed by s. It creates the branch when there is none,
// replaces the file when the branch holds it alone, and refuses
// (ErrNotReadmeOnly) when the branch holds anything else. When onlyIfAbsent,
// an existing branch is left alone and "" is returned. The move is leased on
// the tip it read, so a branch someone moved meanwhile is never overwritten.
// It returns the new tip, or the current one when the text is unchanged.
func (r Repo) WriteReadme(s Signer, text string, onlyIfAbsent bool, now int64) (string, error) {
	old, err := r.readmeTip()
	if err != nil {
		return "", fmt.Errorf("readme: read the main branch: %w", err)
	}
	if old != "" {
		if onlyIfAbsent {
			return "", nil
		}
		names, err := r.git("", "ls-tree", "--name-only", old)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(names) != "README.md" {
			return "", fmt.Errorf("readme: %w; tafereel writes a README only to a branch of its own", ErrNotReadmeOnly)
		}
	}
	blob, err := r.git(text, "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tREADME.md\n", "mktree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	if old != "" {
		if cur, err := r.git("", "rev-parse", old+"^{tree}"); err == nil && strings.TrimSpace(cur) == tree {
			return old, nil
		}
	}
	if now == 0 {
		now = time.Now().Unix()
	}
	oid, err := r.signedCommit(s, tree, old, "tafereel readme\n", now)
	if err != nil {
		return "", err
	}
	prev := old
	if prev == "" {
		prev = zeroOID
	}
	if err := r.transact("update " + ReadmeBranch + " " + oid + " " + prev); err != nil {
		return "", fmt.Errorf("readme: the main branch moved while writing: %w", err)
	}
	return oid, nil
}

// HasPolicy reports whether the workspace has a policy yet: false until its
// first grant.
func (r Repo) HasPolicy() bool { return r.resolve(PolicyRef) != "" }
