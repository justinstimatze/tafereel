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
