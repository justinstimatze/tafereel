package gate

import (
	"errors"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Readying a task already on the queue says so with its priority, never
// "moved since read", whose brief-and-retry loops. A claim lost to another
// clone's claim, refused while this clone still shows the task ready, names
// the holder.
func TestReadyOnAReadyTaskAndALostClaimNameTheRealCause(t *testing.T) {
	ga, gb, a, b := twoClones(t)
	if _, err := ga.Append(a, file("audit", "")); err != nil {
		t.Fatal(err)
	}
	if err := ga.Ready(a, "audit", "", 2, 20); err != nil {
		t.Fatal(err)
	}
	err := ga.Ready(a, "audit", "", 3, 21)
	if err == nil || errors.Is(err, kernel.ErrMoved) || !strings.Contains(err.Error(), "already ready at priority 2") {
		t.Fatalf("ready on a ready task: %v", err)
	}
	if _, err := gb.Repo.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := ga.Claim(a, "audit", 600, 30); err != nil {
		t.Fatal(err)
	}
	_, err = gb.Claim(b, "audit", 600, 31)
	if !errors.Is(err, kernel.ErrNotReady) || !strings.Contains(err.Error(), "claimed by a@justin") {
		t.Fatalf("a claim lost to another clone: %v", err)
	}
}

// A patch over an existing section without its base is kept only as
// contested, so its result says so, naming the current version and its
// author; a patch on the current base gets no such note.
func TestABlindPatchSaysItLandsContestedNamingTheCurrentVersion(t *testing.T) {
	g, s := batchFixture(t)
	if _, err := g.Append(s, file("plan", "")); err != nil {
		t.Fatal(err)
	}
	first, err := g.Append(s, kernel.Event{Kind: kernel.KindPatch, Task: "plan", Section: "plan", Text: "first plan"})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Join(first.Notes, "\n"); strings.Contains(n, "contested") {
		t.Fatalf("a new section's patch: %s", n)
	}
	onBase, err := g.Append(s, kernel.Event{Kind: kernel.KindPatch, Task: "plan", Section: "plan", Base: first.ID, Text: "second plan"})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Join(onBase.Notes, "\n"); strings.Contains(n, "contested") {
		t.Fatalf("a patch on the current base: %s", n)
	}
	blind, err := g.Append(s, kernel.Event{Kind: kernel.KindPatch, Task: "plan", Section: "plan", Text: "a rival plan"})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Join(blind.Notes, "\n"); !strings.Contains(n, "lands contested: plan is at version "+onBase.ID+" by plan") {
		t.Fatalf("a blind patch: %q", n)
	}
}

// An agent's own release, its handoff and the lease it hands back, is not
// reported to it as missed on its next write.
func TestAnAgentsOwnReleaseIsNotReportedAsMissed(t *testing.T) {
	ga, _, a, _ := twoClones(t)
	if _, err := ga.Append(a, file("audit", "")); err != nil {
		t.Fatal(err)
	}
	if err := ga.Ready(a, "audit", "", 2, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := ga.Missed("audit"); err != nil { // the first read, as a brief records it
		t.Fatal(err)
	}
	if _, err := ga.Claim(a, "audit", 600, 30); err != nil {
		t.Fatal(err)
	}
	if err := ga.Release(a, "audit", "tried the obvious fix; it does not hold", 40); err != nil {
		t.Fatal(err)
	}
	if missed, err := ga.Missed("audit"); err != nil || missed != "" {
		t.Fatalf("own release reported as missed: %v\n%s", err, missed)
	}
}
