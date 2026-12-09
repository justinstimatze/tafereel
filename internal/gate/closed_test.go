package gate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// closedWhileHeld files and queues a task for a to claim, then has b close
// it while a still holds it.
func closedWhileHeld(t *testing.T) (ga, gb Gate, a, b kernel.Signer, now int64) {
	t.Helper()
	ga, gb, a, b = twoClones(t)
	now = time.Now().Unix()
	if _, err := ga.Append(a, file("stale", "")); err != nil {
		t.Fatal(err)
	}
	if err := ga.Ready(a, "stale", "", 2, now); err != nil {
		t.Fatal(err)
	}
	if _, err := ga.Claim(a, "stale", 600, now); err != nil {
		t.Fatal(err)
	}
	if _, err := gb.Repo.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := gb.Repo.Close(b, "stale", "wontdo", "obsolete", gb.Auth, now); err != nil {
		t.Fatal(err)
	}
	if err := gb.Repo.Flush(); err != nil { // a close with no marker to withdraw moves no ref
		t.Fatal(err)
	}
	if _, err := ga.Repo.Sync(); err != nil {
		t.Fatal(err)
	}
	return ga, gb, a, b, now
}

// A task closed while its holder worked is not queued again when the
// holder gives it back: next passes it by and a claim by name is refused,
// naming the close.
func TestATaskClosedWhileHeldIsNotQueuedWhenGivenBack(t *testing.T) {
	ga, gb, a, b, now := closedWhileHeld(t)
	if err := ga.ReleaseWhy(a, "stale", "closed under me", "wrong-task", now); err != nil {
		t.Fatal(err)
	}
	if l, err := ga.Repo.LeaseOf("stale", ga.Auth); err != nil || l != nil {
		t.Fatalf("the release left the task queued: %+v %v", l, err)
	}
	if _, err := gb.Repo.Sync(); err != nil {
		t.Fatal(err)
	}
	if l, err := gb.Next(b, kernel.Pick{}, 600, now+1); err == nil {
		t.Fatalf("next claimed a closed task: %+v", l)
	}
	if _, err := gb.Claim(b, "stale", 600, now+1); err == nil || !strings.Contains(err.Error(), "closed as wontdo") {
		t.Fatalf("a claim by name of a closed task: %v", err)
	}
}

// A ready marker left on a closed task by a release that did not take it
// off (an older binary, or a reap) is refused to a claim by name, and
// withdrawn by the next agent's next, which claims nothing and counts
// nothing for it.
func TestNextWithdrawsTheReadyMarkerOfAClosedTask(t *testing.T) {
	ga, gb, a, b, now := closedWhileHeld(t)
	if err := ga.Repo.Release(a, "stale", "closed under me", now, ga.Auth); err != nil {
		t.Fatal(err)
	}
	if _, err := gb.Repo.Sync(); err != nil {
		t.Fatal(err)
	}
	if l, err := gb.Repo.LeaseOf("stale", gb.Auth); err != nil || l == nil || l.State != "ready" {
		t.Fatalf("the kernel release did not leave the marker this test needs: %+v %v", l, err)
	}
	if _, err := gb.Claim(b, "stale", 600, now+1); err == nil || !strings.Contains(err.Error(), "closed as wontdo") {
		t.Fatalf("a claim by name of a closed task still on the queue: %v", err)
	}
	l, err := gb.Next(b, kernel.Pick{}, 600, now+1)
	if err == nil {
		t.Fatalf("next claimed a closed task: %+v", l)
	}
	if !errors.Is(err, kernel.ErrNotReady) || strings.Contains(err.Error(), "of 1 ready") {
		t.Fatalf("next counted the closed task as ready work: %v", err)
	}
	if l, err := gb.Repo.LeaseOf("stale", gb.Auth); err != nil || l != nil {
		t.Fatalf("next left the closed task's marker: %+v %v", l, err)
	}
}
