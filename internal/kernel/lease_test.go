package kernel

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Of any number of agents claiming one ready task at once, exactly one wins,
// and the server ends with one lease and no ready marker.
func TestClaimRaceHasExactlyOneWinner(t *testing.T) {
	for trial := 0; trial < 10; trial++ {
		r := newRepo(t)
		planner := newSigner("planner")
		agents := make([]Signer, 20)
		all := []Signer{planner}
		for i := range agents {
			agents[i] = newSigner(fmt.Sprintf("w%02d", i))
			all = append(all, agents[i])
		}
		keys := keysOf(all...)
		if err := r.MakeReady(keysOf(planner), planner, "t1", "o1", 5, 100); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		start := make(chan struct{})
		for _, a := range agents {
			wg.Add(1)
			go func(a Signer) {
				defer wg.Done()
				<-start
				if _, err := r.Claim(a, "t1", 300, 101, keys); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				} else if !errors.Is(err, ErrNotReady) {
					t.Errorf("unexpected error: %v", err)
				}
			}(a)
		}
		close(start)
		wg.Wait()
		if wins != 1 {
			t.Fatalf("trial %d: %d winners", trial, wins)
		}
		if r.resolve(ReadyPrefix+"t1") != "" || r.resolve(ClaimPrefix+"t1") == "" {
			t.Fatalf("trial %d: refs inconsistent after race", trial)
		}
	}
}

// A renewal and a reap of the same lease cannot both succeed.
func TestRenewAndReapCannotBothWin(t *testing.T) {
	outcomes := map[string]int{}
	for trial := 0; trial < 20; trial++ {
		r := newRepo(t)
		p, h, x := newSigner("planner"), newSigner("holder"), newSigner("reaper")
		keys := keysOf(p, h, x)
		r.MakeReady(keysOf(p), p, "t1", "", 0, 100)
		if _, err := r.Claim(h, "t1", 10, 100, keys); err != nil {
			t.Fatal(err)
		}
		var renewErr, reapErr error
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-start; _, renewErr = r.Renew(h, "t1", 10, 111, keys) }()
		go func() { defer wg.Done(); <-start; reapErr = r.Reap(x, "t1", 111, keys) }()
		close(start)
		wg.Wait()
		if (renewErr == nil) == (reapErr == nil) {
			t.Fatalf("trial %d: renew=%v reap=%v", trial, renewErr, reapErr)
		}
		outcomes[fmt.Sprintf("renew-won=%v", renewErr == nil)]++
	}
	t.Logf("outcomes: %v", outcomes)
}

// A holder that stops renewing loses its lease at the TTL; nobody can reap it
// earlier; anyone can reap it after; and what the old holder writes under the
// old fence afterwards never lands, while what it wrote in time does.
func TestExpiredLeaseIsReapedAndOldHolderIsFencedWithItsTaskShowingWhy(t *testing.T) {
	r := newRepo(t)
	p, a, b := newSigner("planner"), newSigner("alice"), newSigner("bob")
	keys := keysOf(p, a, b)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 90)
	r.MakeReady(keysOf(p), p, "t1", "", 0, 100)
	la, err := r.Claim(a, "t1", 60, 100, keys)
	if err != nil || la.Epoch != 1 {
		t.Fatalf("claim: %v epoch %d", err, la.Epoch)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "alice in time", Fence: 1}, 120)
	if err := r.Reap(b, "t1", 150, keys); !errors.Is(err, ErrNotExpired) {
		t.Fatalf("reap before expiry: %v", err)
	}
	if err := r.Reap(b, "t1", 161, keys); err != nil {
		t.Fatalf("reap after expiry: %v", err)
	}
	lb, err := r.Claim(b, "t1", 60, 162, keys)
	if err != nil || lb.Epoch != 2 {
		t.Fatalf("reclaim: %v epoch %d", err, lb.Epoch)
	}
	if f, err := r.Fences(keys); err != nil || f["t1"][1].EndedBy != "reap" || f["t1"][1].End != 161 || f["t1"][2].EndedBy != "" {
		t.Fatalf("history says the reaped tenure ended how? %+v %v", f["t1"], err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "alice after reap", Fence: 1}, 170)
	mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "t1", Text: "bob forging epoch 1", Fence: 1}, 171)
	mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "t1", Text: "bob in time", Fence: 2}, 172)

	if _, err := r.Renew(a, "t1", 60, 173, keys); !errors.Is(err, ErrNotHolder) {
		t.Fatalf("old holder renew: %v", err)
	}
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, e := range st.Tasks["t1"].Evidence {
		texts = append(texts, e.Text)
	}
	if fmt.Sprint(texts) != "[alice in time bob in time]" {
		t.Fatalf("evidence = %v", texts)
	}
	if len(st.Orphans) != 2 {
		t.Fatalf("want 2 fenced events, got %+v", st.Orphans)
	}
	// The task keeps its fenced events with the reason, for its log.
	f := st.Tasks["t1"].Fenced
	if len(f) != 2 || f[0].By != "alice" || f[0].Text != "evidence: fenced: epoch 1 ended before this was written" ||
		f[1].By != "bob" || f[1].Text != `evidence: fenced: epoch 1 was held by "alice"` {
		t.Fatalf("task's fenced events: %+v", f)
	}
}

func TestReleaseWithoutHandoffIsRefused(t *testing.T) {
	r := newRepo(t)
	p, a := newSigner("planner"), newSigner("alice")
	keys := keysOf(p, a)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 90)
	r.MakeReady(keysOf(p), p, "t1", "", 0, 100)
	r.Claim(a, "t1", 60, 100, keys)
	if err := r.Release(a, "t1", "  ", 110, keys); !errors.Is(err, ErrNoHandoff) {
		t.Fatalf("release without handoff: %v", err)
	}
	if err := r.Release(a, "t1", "got as far as X; Y is the blocker", 111, keys); err != nil {
		t.Fatal(err)
	}
	if r.resolve(ReadyPrefix+"t1") == "" {
		t.Fatal("task not ready again after release")
	}
	st, _, _ := NewReader(r, keys).Read()
	if h := st.Tasks["t1"].Handoffs; len(h) != 1 || h[0].By != "alice" {
		t.Fatalf("handoff not recorded: %+v", h)
	}
}

func TestClaimNextTakesHighestPriorityThenOldest(t *testing.T) {
	r := newRepo(t)
	p, a := newSigner("planner"), newSigner("alice")
	keys := keysOf(p, a)
	r.MakeReady(keysOf(p), p, "low", "o1", 1, 100)
	r.MakeReady(keysOf(p), p, "high-new", "o1", 9, 110)
	r.MakeReady(keysOf(p), p, "high-old", "o1", 9, 105)
	r.MakeReady(keysOf(p), p, "other", "o2", 99, 100)
	var got []string
	for i := 0; i < 3; i++ {
		l, err := r.ClaimNext(a, nil, Pick{Objective: "o1"}, 60, 120, keys)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, l.Task)
	}
	if fmt.Sprint(got) != "[high-old high-new low]" {
		t.Fatalf("order = %v", got)
	}
	if _, err := r.ClaimNext(a, nil, Pick{Objective: "o1"}, 60, 120, keys); !errors.Is(err, ErrNotReady) {
		t.Fatalf("empty queue: %v", err)
	}
}

// Queueing many tasks is one transaction: when one of them is already ready
// none is queued, so an import's batch is one push to the remote. So is
// withdrawing them.
func TestQueueingManyTasksIsAllOrNone(t *testing.T) {
	r := newRepo(t)
	p, alice := newSigner("planner"), newSigner("alice")
	r.MakeReady(keysOf(p), p, "t2", "o1", 1, 100)
	batch := []Lease{{Task: "t1", Objective: "o1"}, {Task: "t2", Objective: "o1"}, {Task: "t3", Objective: "o1", Priority: 4}}
	if err := r.MakeReadyAll(keysOf(p), p, batch, 101); err == nil {
		t.Fatal("queued a batch holding a task already ready")
	}
	if q, _ := r.Queued(); len(q) != 1 {
		t.Fatalf("a failed batch queued part of itself: %v", q)
	}
	if err := r.MakeReadyAll(keysOf(p), p, []Lease{batch[0], batch[2]}, 102); err != nil {
		t.Fatal(err)
	}
	if q, _ := r.Queued(); len(q) != 3 {
		t.Fatalf("queued = %v", q)
	}
	if l, err := r.ClaimNext(alice, nil, Pick{Objective: "o1"}, 60, 103, keysOf(p, alice)); err != nil || l.Task != "t3" {
		t.Fatalf("priority not carried: %+v %v", l, err)
	}
	// Withdrawing is all or none too: a claimed task in the batch fails it
	// whole.
	if err := r.UnreadyAll(keysOf(p), p, []string{"t1", "t3"}, 104); err == nil {
		t.Fatal("withdrew a batch holding a claimed task")
	}
	if err := r.UnreadyAll(keysOf(p), p, []string{"t1", "t2"}, 105); err != nil {
		t.Fatal(err)
	}
	if q, _ := r.Queued(); len(q) != 0 {
		t.Fatalf("queued after withdrawing: %v", q)
	}
}

// A marker signed by someone without a key on record is not offered as work.
func TestUnverifiableReadyMarkerIsNotOffered(t *testing.T) {
	r := newRepo(t)
	stranger, a := newSigner("stranger"), newSigner("alice")
	r.MakeReady(keysOf(stranger), stranger, "t1", "", 9, 100)
	if _, err := r.ClaimNext(a, nil, Pick{}, 60, 101, keysOf(a)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("claimed a marker nobody could verify: %v", err)
	}
}

// The reader reads nothing when nothing moved, only new commits when a lane
// grew, and folds to the same bytes as a full read.
func TestReaderIsIncrementalAndMatchesFullRead(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("alice"), newSigner("bob")
	keys := keysOf(a, b)
	f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v0"}}, 1)
	base := f
	for i := 0; i < 50; i++ {
		base = mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: fmt.Sprint(i), Base: base}, int64(2+i))
	}
	rd := NewReader(r, keys)
	if _, _, err := rd.Read(); err != nil {
		t.Fatal(err)
	}
	if rd.CommitsRead != 51 {
		t.Fatalf("first read: %d commits", rd.CommitsRead)
	}
	moved, _ := rd.Pulse()
	if moved {
		t.Fatal("pulse reports movement with nothing written")
	}
	rd.Read()
	if rd.CommitsRead != 51 {
		t.Fatalf("unchanged read read %d more commits", rd.CommitsRead-51)
	}
	mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "t1", Text: "e"}, 100)
	if moved, _ := rd.Pulse(); !moved {
		t.Fatal("pulse missed a new event")
	}
	st, _, _ := rd.Read()
	if rd.CommitsRead != 52 {
		t.Fatalf("incremental read read %d commits, want 1", rd.CommitsRead-51)
	}
	full, _, _ := NewReader(r, keys).Read()
	if !bytes.Equal(st.JSON(), full.JSON()) {
		t.Fatal("incremental fold differs from full fold")
	}
}

// TestIncrementalReadCost10k measures an incremental read on a 10,000-event lane.
// It is slow to set up, so it runs only with TAFEREEL_BIG=1.
func TestIncrementalReadCost10k(t *testing.T) {
	if os.Getenv("TAFEREEL_BIG") == "" {
		t.Skip("set TAFEREEL_BIG=1 to run")
	}
	r := newRepo(t)
	a := newSigner("alice")
	keys := keysOf(a)
	f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v0"}}, 1)
	base := f
	for i := 1; i < 10000; i++ {
		base = mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: fmt.Sprint(i), Base: base}, int64(1+i))
	}
	t0 := time.Now()
	rd := NewReader(r, keys)
	if _, _, err := rd.Read(); err != nil {
		t.Fatal(err)
	}
	full := time.Since(t0)
	t1 := time.Now()
	moved, _ := rd.Pulse()
	pulse := time.Since(t1)
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "one more"}, 20000)
	t2 := time.Now()
	st, _, _ := rd.Read()
	inc := time.Since(t2)
	fresh, _, _ := NewReader(r, keys).Read()
	if !bytes.Equal(st.JSON(), fresh.JSON()) {
		t.Fatal("incremental differs from full")
	}
	t.Logf("10k events: full read+fold %s; pulse (unchanged=%v) %s; incremental after 1 event %s (%.1f%% of full)",
		full.Round(time.Millisecond), !moved, pulse.Round(time.Microsecond), inc.Round(time.Millisecond), 100*inc.Seconds()/full.Seconds())
}

// Listing leases and folding every task's lease history cost a few git
// processes however many tasks there are: one batch per chain depth, not
// three processes per task. And the batched walk keeps every epoch: a task
// claimed, released and claimed again fences both tenures.
func TestLeaseReadsCostAFewProcessesWhateverTheTaskCount(t *testing.T) {
	r := newRepo(t)
	planner, w1, w2 := newSigner("planner"), newSigner("w1"), newSigner("w2")
	keys := keysOf(planner, w1, w2)
	for i := 0; i < 40; i++ {
		id := fmt.Sprintf("t%02d", i)
		if _, err := r.Append(planner, 0, Event{V: 1, Kind: KindFile, Task: id, Sections: map[string]string{"spec": "s"}}, int64(10+i)); err != nil {
			t.Fatal(err)
		}
		if err := r.MakeReady(keys, planner, id, "", 0, 100); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Claim(w1, "t00", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(w1, "t00", "back", 102, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w2, "t00", 300, 103, keys); err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	ls, err := r.List(ReadyPrefix, keys)
	if err != nil || len(ls) != 39 {
		t.Fatalf("ready: %d, %v", len(ls), err)
	}
	f, err := r.Fences(keys)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(trace)
	if n := strings.Count(string(b), "trace: built-in: git"); n > 12 {
		t.Fatalf("%d git processes for 40 tasks", n)
	}
	h := f["t00"]
	if len(h) != 2 || h[1].Holder != "w1" || h[1].End != 102 || h[2].Holder != "w2" || h[2].End != 0 {
		t.Fatalf("t00 tenures: %+v", h)
	}
	if len(f) != 40 {
		t.Fatalf("fences for %d tasks, want 40", len(f))
	}
}

// A task withdrawn from the queue keeps no ready or claim ref, and the work
// done under its leases still lands: lease history is read from the head,
// which a withdrawal moves and never deletes. Queued again, its new marker
// chains to that head, so the history stays and the next claim takes a new
// epoch. A write after the lease ended stays fenced.
func TestWorkUnderALeaseSurvivesTheTasksWithdrawal(t *testing.T) {
	r := newRepo(t)
	p, a := newSigner("planner"), newSigner("alice")
	keys := keysOf(p, a)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 90)
	if err := r.MakeReady(keys, p, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(a, "t1", 60, 100, keys); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "alice in time", Fence: 1}, 120)
	if err := r.Release(a, "t1", "back", 130, keys); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "alice after release", Fence: 1}, 131)
	if err := r.UnreadyAll(keys, p, []string{"t1"}, 140); err != nil {
		t.Fatal(err)
	}
	if r.resolve(ReadyPrefix+"t1") != "" || r.resolve(ClaimPrefix+"t1") != "" {
		t.Fatal("the withdrawal left a marker; this test needs none")
	}
	h, err := r.History("t1", keys)
	if err != nil || h[1].Holder != "alice" || h[1].End != 130 {
		t.Fatalf("history after withdrawal: %+v %v", h, err)
	}
	// Queued again, it keeps that history, and the next claim is a new epoch.
	if err := r.MakeReady(keys, p, "t1", "", 0, 150); err != nil {
		t.Fatal(err)
	}
	if h, err := r.History("t1", keys); err != nil || h[1].Holder != "alice" {
		t.Fatalf("history after queueing again: %+v %v", h, err)
	}
	b := newSigner("bob")
	keys = keysOf(p, a, b)
	if l, err := r.Claim(b, "t1", 60, 160, keys); err != nil || l.Epoch != 2 {
		t.Fatalf("the claim after queueing again: epoch %d, %v", l.Epoch, err)
	}
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, e := range st.Tasks["t1"].Evidence {
		texts = append(texts, e.Text)
	}
	if fmt.Sprint(texts) != "[alice in time]" || len(st.Orphans) != 1 {
		t.Fatalf("evidence = %v, orphans %+v", texts, st.Orphans)
	}
}

// A head ref that anyone with push access could write, pointing at a commit
// no key signed, ends that task's lease history there and nothing else: the
// workspace still reads, and every other task keeps its leases.
func TestAnUnsignedHeadRefLeavesTheRestOfTheWorkspaceReadable(t *testing.T) {
	r := newRepo(t)
	p, a := newSigner("planner"), newSigner("alice")
	keys := keysOf(p, a)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 90)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "v1"}}, 91)
	r.MakeReady(keysOf(p), p, "t1", "", 0, 100)
	if _, err := r.Claim(a, "t1", 60, 101, keys); err != nil {
		t.Fatal(err)
	}
	tree, err := r.git("", "mktree")
	if err != nil {
		t.Fatal(err)
	}
	forged, err := r.git("tree "+strings.TrimSpace(tree)+"\nauthor x <x> 1 +0000\ncommitter x <x> 1 +0000\n\nready\n", "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.git("", "update-ref", HeadPrefix+"t2", strings.TrimSpace(forged)); err != nil {
		t.Fatal(err)
	}
	f, err := r.Fences(keys)
	if err != nil {
		t.Fatalf("one unsigned head stopped the lease history: %v", err)
	}
	if f["t1"][1].Holder != "alice" || len(f["t2"]) != 0 {
		t.Fatalf("histories: %+v", f)
	}
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatalf("one unsigned head stopped the read: %v", err)
	}
	if st.Tasks["t1"] == nil || st.Tasks["t2"] == nil {
		t.Fatalf("tasks after the forged head: %v", st.Tasks)
	}
}
