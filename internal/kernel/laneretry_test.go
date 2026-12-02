package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Two sessions writing as one agent through one clone race on the lane ref;
// the loser builds its event again on the winning tip, so none is lost.
func TestConcurrentAppendsByOneSignerInOneCloneAllLand(t *testing.T) {
	r := newRepo(t)
	s := newSigner("w@p")
	const writers, each = 6, 6
	var wg sync.WaitGroup
	errs := make(chan error, writers*each)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if _, err := r.Append(s, 0, Event{V: 1, Kind: KindComment, Task: "t1", Text: fmt.Sprintf("w%d e%d", w, i)}, 0); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if evs, _ := read(t, r, keysOf(s)); len(evs) != writers*each {
		t.Fatalf("%d of %d events landed", len(evs), writers*each)
	}
}

// A writer holding the lane's lock has not moved it yet; an append waits the
// lock out instead of failing.
func TestAnAppendWaitsOutALockAnotherWriterHoldsBriefly(t *testing.T) {
	r := newRepo(t)
	s := newSigner("w@p")
	mustAppend(t, r, s, Event{Kind: KindComment, Task: "t1", Text: "first"}, 0)
	lock := filepath.Join(r.Dir, LaneRef(s.Agent, 0)+".lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(300 * time.Millisecond); os.Remove(lock) }()
	if _, err := r.Append(s, 0, Event{V: 1, Kind: KindComment, Task: "t1", Text: "second"}, 0); err != nil {
		t.Fatal(err)
	}
}

// A failure that is not a moved ref (here a lock a crashed process left) is
// returned once git's wait for the lock spends the budget, not retried.
func TestAnAppendThatFailsWithoutTheLaneMovingIsNotRetried(t *testing.T) {
	was := laneRetryFor
	laneRetryFor = 200 * time.Millisecond
	t.Cleanup(func() { laneRetryFor = was })
	r := newRepo(t)
	s := newSigner("w@p")
	mustAppend(t, r, s, Event{Kind: KindComment, Task: "t1", Text: "first"}, 0)
	lock := filepath.Join(r.Dir, LaneRef(s.Agent, 0)+".lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	before, start := RefMoves(), time.Now()
	if _, err := r.Append(s, 0, Event{V: 1, Kind: KindComment, Task: "t1", Text: "second"}, 0); err == nil {
		t.Fatal("an append past a held lock landed")
	}
	if took := time.Since(start); took > laneRetryFor+time.Second {
		t.Fatalf("an append past a crashed lock took %s, past its %s budget", took, laneRetryFor)
	}
	if n := RefMoves() - before; n != 1 {
		t.Fatalf("%d update-ref attempts, want 1", n)
	}
}
