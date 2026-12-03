package kernel

import (
	"errors"
	"strings"
	"testing"
)

// WriteReadme makes main hold README.md alone on the remote, replaces it
// while it is alone, leaves it be when asked only if absent, and refuses a
// main branch that holds anything else.
func TestTheReadmeBranchHoldsOnlyTafereelsReadmeAndNeverOverwritesOtherWork(t *testing.T) {
	origin := newRepo(t)
	r, err := OpenManaged(origin.Dir, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	s := newSigner("ana")
	tipOf := func() string {
		return strings.TrimSpace(mustGit(origin.git("", "rev-parse", "-q", "--verify", ReadmeBranch)))
	}
	files := func(oid string) string {
		return strings.TrimSpace(mustGit(origin.git("", "ls-tree", "--name-only", oid)))
	}

	first, err := r.WriteReadme(s, "one\n", true, 100)
	if err != nil || first == "" || tipOf() != first || files(first) != "README.md" {
		t.Fatalf("created: %q %v; origin main %q", first, err, tipOf())
	}
	if again, err := r.WriteReadme(s, "one\n", false, 200); err != nil || again != first {
		t.Fatalf("unchanged text made a commit: %q %v", again, err)
	}
	if skip, err := r.WriteReadme(s, "two\n", true, 200); err != nil || skip != "" || tipOf() != first {
		t.Fatalf("only-if-absent moved an existing main: %q %v", skip, err)
	}
	second, err := r.WriteReadme(s, "two\n", false, 300)
	if err != nil || tipOf() != second || strings.TrimSpace(mustGit(origin.git("", "rev-parse", second+"^"))) != first {
		t.Fatalf("replace: %q %v", second, err)
	}
	// Someone adds a file of their own to main.
	blob := strings.TrimSpace(mustGit(origin.git("x\n", "hash-object", "-w", "--stdin")))
	readme := strings.TrimSpace(mustGit(origin.git("", "rev-parse", second+":README.md")))
	tree := strings.TrimSpace(mustGit(origin.git("100644 blob "+readme+"\tREADME.md\n100644 blob "+blob+"\tcode.go\n", "mktree")))
	theirs := strings.TrimSpace(mustGit(origin.git("", "-c", "user.name=x", "-c", "user.email=x@example.com", "commit-tree", tree, "-p", second, "-m", "code")))
	mustGit(origin.git("", "update-ref", ReadmeBranch, theirs))
	if _, err := r.WriteReadme(s, "three\n", false, 400); !errors.Is(err, ErrNotReadmeOnly) || tipOf() != theirs {
		t.Fatalf("overwrote a main branch holding more: %v; tip %s", err, tipOf())
	}
}

func mustGit(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}
