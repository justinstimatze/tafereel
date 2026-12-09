package gate

import (
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// An unknown stall reason, or a reason with no note of its own to carry it
// (even when an earlier handoff would let a plain release through), is
// refused before anything is written: the claim's status is not undone and
// the lease stays held. That a good reason is kept is shown through the MCP
// server and the CLI.
func TestABadReleaseReasonIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	ga, a := machineGate(t)  // a workflow, so the claim moved a status a release would undo
	now := time.Now().Unix() // the filing is stamped on the real clock, and a lane never goes back
	if _, err := ga.Append(a, file("audit", "")); err != nil {
		t.Fatal(err)
	}
	if err := ga.Ready(a, "audit", "", 2, now); err != nil {
		t.Fatal(err)
	}
	l, err := ga.Claim(a, "audit", 600, now)
	if err != nil {
		t.Fatal(err)
	}
	if to, err := ga.Claimed(a, l, now); err != nil || to != "In Progress" {
		t.Fatalf("the claim moved no status: %q %v", to, err)
	}
	if _, err := ga.Repo.Append(a, 0, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: "audit", Text: "an earlier note", Fence: l.Epoch}, now); err != nil {
		t.Fatal(err)
	}
	tips, err := ga.Repo.LaneTips(a.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if err := ga.ReleaseWhy(a, "audit", "stuck", "bored", now); err == nil || !strings.Contains(err.Error(), "needs-person") {
		t.Fatalf("an unknown reason: %v", err)
	}
	if err := ga.ReleaseWhy(a, "audit", "", "needs-person", now); err == nil {
		t.Fatal("a reason with no note of its own was taken")
	}
	if after, _ := ga.Repo.LaneTips(a.Agent); strings.Join(after, " ") != strings.Join(tips, " ") {
		t.Fatal("a refused release wrote to the lane")
	}
	if l, err := ga.Repo.LeaseOf("audit", ga.Auth); err != nil || l == nil || l.State != "claimed" {
		t.Fatalf("a refused release gave the lease up: %v %v", l, err)
	}
}

// A reason needs a note of its own: with only an earlier handoff on the
// task, a release that gives a reason and no note is refused, where a plain
// one would hand the task back under that earlier note and drop the reason.
func TestAReasonWithNoNoteOfItsOwnIsRefused(t *testing.T) {
	ga, _, a, _ := twoClones(t)
	now := time.Now().Unix()
	if _, err := ga.Append(a, file("audit", "")); err != nil {
		t.Fatal(err)
	}
	if err := ga.Ready(a, "audit", "", 2, now); err != nil {
		t.Fatal(err)
	}
	l, err := ga.Claim(a, "audit", 600, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ga.Repo.Append(a, 0, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: "audit", Text: "an earlier note", Fence: l.Epoch}, now); err != nil {
		t.Fatal(err)
	}
	if err := ga.ReleaseWhy(a, "audit", "", "needs-person", now); err == nil {
		t.Fatal("a reason with no note of its own was taken")
	}
	if l, err := ga.Repo.LeaseOf("audit", ga.Auth); err != nil || l == nil || l.State != "claimed" {
		t.Fatalf("a refused release gave the lease up: %v %v", l, err)
	}
}

// A task given back to wait on someone (needs-person, needs-access or
// needs-review) is refused by name as next passes it over: to the agent that
// released it and to every other, through the releaser's own notes, until
// someone else adds to it. Then it may be taken again.
func TestAClaimByNameMeetsTheWallNextPassesOver(t *testing.T) {
	ga, _, a, b := twoClones(t)
	now := time.Now().Unix()
	if _, err := ga.Append(a, file("ask", "")); err != nil {
		t.Fatal(err)
	}
	if err := ga.Ready(a, "ask", "", 2, now); err != nil {
		t.Fatal(err)
	}
	if _, err := ga.Claim(a, "ask", 600, now); err != nil {
		t.Fatal(err)
	}
	if err := ga.ReleaseWhy(a, "ask", "waits on the mayor's review", "needs-review", now); err != nil {
		t.Fatal(err)
	}
	for _, who := range []kernel.Signer{a, b} {
		if _, err := ga.Claim(who, "ask", 600, now+1); err == nil || !strings.Contains(err.Error(), "needs-review") || !strings.Contains(err.Error(), "nobody else") {
			t.Fatalf("%s took a task waiting on a review: %v", who.Agent, err)
		}
	}
	note := func(who kernel.Signer, text string, at int64) {
		t.Helper()
		if _, err := ga.Repo.Append(who, 0, kernel.Event{V: 1, Kind: kernel.KindComment, Task: "ask", Text: text}, at); err != nil {
			t.Fatal(err)
		}
	}
	note(a, "still waiting", now+2)
	if _, err := ga.Claim(b, "ask", 600, now+3); err == nil {
		t.Fatal("the releaser's own note brought the task back")
	}
	note(b, "reviewed: go ahead", now+4)
	if _, err := ga.Claim(a, "ask", 600, now+5); err != nil {
		t.Fatalf("after someone else answered: %v", err)
	}
}
