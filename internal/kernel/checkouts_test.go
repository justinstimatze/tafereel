package kernel

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// codeRepo is a code checkout with main and a side branch: on main a
// commit adding file, and on side one more, not merged.
func codeRepo(t *testing.T, file string) (dir, onMain, offMain string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, file), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", file)
	git("commit", "-q", "-m", "base")
	onMain = git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "side")
	git("commit", "-q", "--allow-empty", "-m", "work")
	offMain = git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	return dir, onMain, offMain
}

// A fleet whose work spans repositories gives several checkouts: a commit
// is accepted, judged on main and has its pinned paths resolved in the
// checkout that has it, and refused only when none has it.
func TestACommitIsCheckedInWhicheverCheckoutHasIt(t *testing.T) {
	a, aMain, _ := codeRepo(t, "a.go")
	b, bMain, bSide := codeRepo(t, "b.go")
	roots := a + string(filepath.ListSeparator) + b

	ev := func(oid string) Event { return Event{Kind: KindEvidence, Task: "t", Text: "ran", Ref: "commit:" + oid} }
	if _, err := CheckEvidenceRef(ev(bMain), roots, "", nil); err != nil {
		t.Fatalf("a commit only the second checkout has was refused: %v", err)
	}
	if _, err := CheckEvidenceRef(ev(strings.Repeat("ab", 20)), roots, "", nil); err == nil {
		t.Fatal("a commit in neither checkout was accepted")
	}

	task := func(oids ...string) *Task {
		tk := &Task{ID: "t"}
		for _, o := range oids {
			tk.Evidence = append(tk.Evidence, Entry{Ref: "commit:" + o})
		}
		return tk
	}
	if branch, off, _ := OffMain(task(aMain, bMain), roots, nil); branch == "" || len(off) > 0 {
		t.Fatalf("commits on the main of each checkout read as off main: %q %v", branch, off)
	}
	if _, off, _ := OffMain(task(aMain, bSide), roots, nil); len(off) != 1 || off[0] != bSide {
		t.Fatalf("a commit off the second checkout's main is not named: %v", off)
	}

	if !PathAt(roots, bMain, "b.go") {
		t.Fatal("a path pinned to the second checkout's commit did not resolve")
	}
	if PathAt(roots, aMain, "b.go") {
		t.Fatal("a path resolved in a commit that does not have it")
	}
	if why := CheckPath(roots, "scope", "b.go"); why != "" {
		t.Fatalf("a scope path in the second checkout was refused: %s", why)
	}
	if why := CheckPath(roots, "scope", "c.go"); why == "" {
		t.Fatal("a scope path in neither checkout passed")
	}
}

// A commit cited as evidence is often pushed but not yet fetched into the
// checkout the gate reads. The check fetches that checkout's origin once on
// a miss and looks again, so the evidence passes; a commit already there
// never fetches, and one the remote lacks either is refused as before.
func TestEvidenceCitingACommitOnlyTheRemoteHasFetchesItAndPasses(t *testing.T) {
	src, here, _ := codeRepo(t, "a.go")
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	bare := t.TempDir() + "/r.git"
	run(src, "clone", "-q", "--bare", src, bare)
	code := t.TempDir() + "/code"
	run(src, "clone", "-q", bare, code)
	// Another agent pushes a commit the code checkout has not fetched.
	run(src, "remote", "add", "r", bare)
	run(src, "commit", "-q", "--allow-empty", "-m", "pushed elsewhere")
	pushed := run(src, "rev-parse", "HEAD")
	run(src, "push", "-q", "r", "main")

	ev := func(oid string) Event { return Event{Kind: KindEvidence, Task: "t", Text: "ran", Ref: "commit:" + oid} }
	n := fetches.Load()
	if _, err := CheckEvidenceRef(ev(here), code, "", nil); err != nil || fetches.Load() != n {
		t.Fatalf("a commit the checkout has: err %v, fetches %d, want nil and none", err, fetches.Load()-n)
	}
	if _, err := CheckEvidenceRef(ev(pushed), code, "", nil); err != nil {
		t.Fatalf("a commit only the remote had was refused: %v", err)
	}
	if fetches.Load() != n+1 {
		t.Fatalf("fetched %d times for one miss, want 1", fetches.Load()-n)
	}
	missing := strings.Repeat("ab", 20)
	_, err := CheckEvidenceRef(ev(missing), code, "", nil)
	if !errors.Is(err, ErrBadRef) || !strings.Contains(err.Error(), "commit "+missing+" is not in the checkout at "+code) {
		t.Fatalf("a commit nobody has: %v, want the usual refusal", err)
	}
	if fetches.Load() != n+2 {
		t.Fatalf("fetched %d times for two misses, want 2", fetches.Load()-n)
	}
}

// A pull request squash-merged lands its branch commits as one new commit,
// so the branch commit a worker cited is not an ancestor of main though its
// work is. It counts as on main; a branch commit main never took, or took
// and then reverted, does not.
func TestABranchCommitASquashMergeLandedCountsAsOnMain(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", name)
	}
	git("init", "-q", "-b", "main")
	write("a.go", "a\n")
	git("commit", "-q", "-m", "base")
	git("checkout", "-q", "-b", "pr")
	write("b.go", "b\n")
	git("commit", "-q", "-m", "first")
	cited := git("rev-parse", "HEAD")
	write("c.go", "c\n")
	git("commit", "-q", "-m", "second")
	git("checkout", "-q", "-b", "other", "main")
	write("d.go", "d\n")
	git("commit", "-q", "-m", "never merged")
	never := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	write("e.go", "e\n")
	git("commit", "-q", "-m", "main moved on")
	git("merge", "-q", "--squash", "pr")
	git("commit", "-q", "-m", "the pull request, squashed")

	task := func(oid string) *Task {
		return &Task{ID: "t", Evidence: []Entry{{Ref: "commit:" + oid}}}
	}
	if _, off, _ := OffMain(task(cited), dir, nil); len(off) > 0 {
		t.Fatalf("a branch commit a squash merge landed reads as off main: %v", off)
	}
	if _, off, _ := OffMain(task(never), dir, nil); len(off) != 1 {
		t.Fatalf("a branch commit main never took reads as on main: %v", off)
	}
	git("rm", "-q", "b.go")
	git("commit", "-q", "-m", "revert the first commit's file")
	if _, off, _ := OffMain(task(cited), dir, nil); len(off) != 1 {
		t.Fatalf("a branch commit main reverted reads as on main: %v", off)
	}
}

// A squash merge still counts once main has edited the same lines since,
// when merging the old branch commit would no longer be a no-op: a main
// commit carries the branch's change by patch id. A branch commit main
// never took does not count, and neither does one whose work main took and
// then reverted, edited over afterwards or not.
func TestASquashLandedCommitStaysOnMainAfterMainEditsTheSameLines(t *testing.T) {
	repo := func(t *testing.T, revert bool) (dir, head, never string) {
		dir = t.TempDir()
		git := func(args ...string) string {
			t.Helper()
			out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		write := func(body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "doc.md"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			git("add", "doc.md")
		}
		git("init", "-q", "-b", "main")
		write("title\n")
		git("commit", "-q", "-m", "base")
		git("checkout", "-q", "-b", "pr")
		write("title\none\n")
		git("commit", "-q", "-m", "first")
		write("title\none\ntwo\n")
		git("commit", "-q", "-m", "second")
		head = git("rev-parse", "HEAD")
		git("checkout", "-q", "-b", "other", "main")
		write("title\nnever\n")
		git("commit", "-q", "-m", "never merged")
		never = git("rev-parse", "HEAD")
		git("checkout", "-q", "main")
		git("merge", "-q", "--squash", "pr")
		git("commit", "-q", "-m", "the pull request, squashed")
		if revert {
			git("revert", "--no-edit", "HEAD")
			write("title\nsomething else\n")
		} else {
			write("title\nONE\ntwo, edited\n")
		}
		git("commit", "-q", "-m", "main edits the same lines")
		return dir, head, never
	}
	task := func(oid string) *Task {
		return &Task{ID: "t", Evidence: []Entry{{Ref: "commit:" + oid}}}
	}
	dir, head, never := repo(t, false)
	if _, off, _ := OffMain(task(head), dir, nil); len(off) > 0 {
		t.Fatalf("a squash-merged commit main edited over reads as off main: %v", off)
	}
	if _, off, _ := OffMain(task(never), dir, nil); len(off) != 1 {
		t.Fatalf("a commit main never took reads as on main: %v", off)
	}
	dir, head, _ = repo(t, true)
	if _, off, _ := OffMain(task(head), dir, nil); len(off) != 1 {
		t.Fatalf("a squash-merged commit main reverted reads as on main: %v", off)
	}
}

// Evidence citing a commit a history rewrite removed (one no checkout has)
// stops counting once a done-when ticked after it cites a commit of its
// own, and is named as gone, so the task verifies from the rewritten
// repository alone. Evidence written after that done-when, a done-when
// citing no commit or citing the lost commit itself, and a commit still in
// the checkout but off main (unmerged work) all still count as off.
func TestEvidenceCitingRewrittenHistoryStopsCountingOnceTheDoneWhenRestatesItsProof(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "the squash")
	squash := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "side")
	git("commit", "-q", "--allow-empty", "-m", "never merged")
	unmerged := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	lost := "1234567890abcdef1234567890abcdef12345678" // only the old history had it

	task := func(evidence string, evidenceAt int64, doneWhen string) *Task {
		return &Task{ID: "t", Status: "Verify",
			Evidence: []Entry{{Ref: "commit:" + evidence, At: evidenceAt}},
			Sections: map[string]*Section{"done-when": {Current: Version{At: 200, Text: doneWhen}}}}
	}
	cites := func(oid string) string { return "- [x] it ships · commit:" + oid }
	for _, c := range []struct {
		name      string
		t         *Task
		off, gone int
	}{
		{"older evidence, done-when restates the proof", task(lost, 100, cites(squash)), 0, 1},
		{"evidence written after the done-when", task(lost, 300, cites(squash)), 1, 0},
		{"a done-when citing no commit", task(lost, 100, "- [x] it ships · url:https://example.com/run"), 1, 0},
		{"a done-when citing the lost commit", task(lost, 100, cites(lost)), 1, 0},
		{"unmerged work still in the checkout", task(unmerged, 100, cites(squash)), 1, 0},
	} {
		_, off, gone := OffMain(c.t, dir, nil)
		if len(off) != c.off || len(gone) != c.gone {
			t.Errorf("%s: off %v, gone %v; want %d off, %d gone", c.name, off, gone, c.off, c.gone)
		}
		st := &State{Tasks: map[string]*Task{"t": c.t}}
		if waits := len(WaitingOnMain(st, dir)) > 0; waits != (c.off > 0) {
			t.Errorf("%s: waiting on main %v, want %v", c.name, waits, c.off > 0)
		}
	}
}

// A checkout can hold another repository's commits without having merged
// them, after fetching that history. A commit counts as on main when any
// checkout that has it reaches it from its default branch, whichever
// checkout comes first; one off main in every checkout that has it is
// still off, and not missing.
func TestACommitOnMainInOneCheckoutIsNotOffForAnotherThatOnlyFetchedIt(t *testing.T) {
	a, _, _ := codeRepo(t, "a.go")
	b, bMain, bSide := codeRepo(t, "b.go")
	if out, err := exec.Command("git", "-C", a, "fetch", "-q", b, "+refs/heads/*:refs/remotes/b/*").CombinedOutput(); err != nil {
		t.Fatalf("fetch: %v %s", err, out)
	}
	roots := a + string(filepath.ListSeparator) + b
	tk := &Task{ID: "t", Evidence: []Entry{{Ref: "commit:" + bMain}, {Ref: "commit:" + bSide}}}
	branch, off, missing := offBranch(roots, []string{bMain, bSide})
	if branch == "" || off[bMain] {
		t.Fatalf("a commit on the second checkout's main reads as off because the first fetched it: %q %v", branch, off)
	}
	if !off[bSide] || missing[bSide] {
		t.Fatalf("a commit off main in both checkouts: off %v missing %v", off, missing)
	}
	if _, offs, _ := OffMain(tk, roots, nil); len(offs) != 1 || offs[0] != bSide {
		t.Fatalf("OffMain names %v, want only the side commit", offs)
	}
}
