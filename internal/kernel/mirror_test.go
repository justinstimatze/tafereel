package kernel

import (
	"errors"
	"strings"
	"testing"
)

// mirrorOf points mirrors at a test's own directory and every repository's
// mirror URL at dir, a local repository standing in for GitHub.
func mirrorOf(t *testing.T, dir string) {
	t.Helper()
	url, root := mirrorURL, mirrorRoot
	cache := t.TempDir()
	mirrorURL = func(string) string { return dir }
	mirrorRoot = func() string { return cache }
	t.Cleanup(func() { mirrorURL, mirrorRoot = url, root })
}

func citing(refs ...string) *Task {
	tk := &Task{ID: "t"}
	for _, r := range refs {
		tk.Evidence = append(tk.Evidence, Entry{Ref: "commit:" + r})
	}
	return tk
}

// A commit cited as <owner>/<repo>@<sha> is looked for in that repository,
// fetched into its mirror, with no code checkout given: there it passes,
// and a commit the repository lacks is refused naming the repository.
func TestACommitCitedInAnotherRepositoryIsCheckedThere(t *testing.T) {
	remote, onMain, _ := codeRepo(t, "app.go")
	mirrorOf(t, remote)
	repos := []string{"acme/app"}
	ev := func(ref string) Event {
		return Event{V: 1, Kind: KindEvidence, Task: "t", Text: "ran", Ref: "commit:" + ref}
	}

	if err := ev("acme/app@" + onMain).Validate(); err != nil {
		t.Fatalf("an event citing a commit by repository is malformed: %v", err)
	}
	if note, err := CheckEvidenceRef(ev("acme/app@"+onMain[:12]), "", "o", repos); err != nil || note != "" {
		t.Fatalf("a commit the cited repository has: note %q, err %v", note, err)
	}
	_, err := CheckEvidenceRef(ev("acme/app@"+strings.Repeat("ab", 20)), "", "o", repos)
	if !errors.Is(err, ErrBadRef) || !strings.Contains(err.Error(), "acme/app") {
		t.Fatalf("a commit the cited repository lacks: want ErrBadRef naming acme/app, got %v", err)
	}
}

// Verify and landed judge such a commit by its own repository's default
// branch, never by the code checkout's main: merged there it is on main,
// on a side branch there it is off, whatever the checkout holds.
func TestACommitInAnotherRepositoryIsOnMainOnlyWhenItsDefaultBranchReachesIt(t *testing.T) {
	remote, onMain, onSide := codeRepo(t, "app.go")
	mirrorOf(t, remote)
	here, _, _ := codeRepo(t, "other.go") // a checkout that has neither commit
	repos := []string{"acme/app"}

	branch, off, _ := OffMain(citing("acme/app@"+onMain), here, repos)
	if branch == "" || len(off) > 0 {
		t.Fatalf("a commit on the cited repository's main: branch %q, off %v", branch, off)
	}
	branch, off, _ = OffMain(citing("acme/app@"+onSide), "", repos)
	if branch == "" || len(off) != 1 || off[0] != "acme/app@"+onSide {
		t.Fatalf("a commit on a side branch of the cited repository: branch %q, off %v", branch, off)
	}
}

// Only a repository the task's objective lists may be cited: anything else
// is refused at evidence, naming the repository, the objective and the bare
// commit:<sha> an agent whose checkout has the commit may cite instead, and is
// off main at verify, so an agent cannot prove work with a commit on the
// main branch of a repository it controls.
func TestACommitInARepositoryTheObjectiveDoesNotListIsRefused(t *testing.T) {
	remote, onMain, _ := codeRepo(t, "app.go")
	mirrorOf(t, remote)
	ev := Event{Kind: KindEvidence, Task: "t", Text: "ran", Ref: "commit:mallory/app@" + onMain}

	_, err := CheckEvidenceRef(ev, "", "ship-it", []string{"acme/app"})
	if !errors.Is(err, ErrBadRef) || !strings.Contains(err.Error(), "mallory/app") || !strings.Contains(err.Error(), "ship-it") {
		t.Fatalf("want ErrBadRef naming mallory/app and ship-it, got %v", err)
	}
	if !strings.Contains(err.Error(), "cite it bare as commit:"+onMain) {
		t.Fatalf("the refusal does not name the bare form an agent with a checkout can cite: %v", err)
	}
	if _, off, _ := OffMain(citing("mallory/app@"+onMain), "", []string{"acme/app"}); len(off) != 1 {
		t.Fatalf("an unlisted repository's commit at verify: off %v", off)
	}
	for _, repos := range [][]string{{"acme/app", "ACME/app"}, {"acme"}, {"../app"}} {
		if err := (Objective{V: 1, Title: "x", Repos: repos}).Validate(); err == nil {
			t.Errorf("objective repos %v accepted", repos)
		}
	}
}
