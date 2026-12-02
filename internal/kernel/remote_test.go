package kernel

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// clones makes a bare remote and n clones of it, each configured with the
// remote as origin the way `git clone` leaves it.
func clones(t *testing.T, n int) (string, []Repo) {
	t.Helper()
	root := t.TempDir()
	origin := root + "/origin.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", origin).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	rs := make([]Repo, n)
	for i := range rs {
		dir := fmt.Sprintf("%s/c%02d", root, i)
		if out, err := exec.Command("git", "clone", "-q", "--bare", origin, dir).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		// A bare clone has no remote by default config; give it origin.
		exec.Command("git", "-C", dir, "remote", "remove", "origin").Run()
		if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", origin).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		rs[i] = OpenRepo(dir)
		if rs[i].LocalOnly() {
			t.Fatal("a clone with origin opened local-only")
		}
	}
	return origin, rs
}

// Twenty agents on twenty separate clones race for one task: exactly one
// wins, and every clone agrees on who after a sync.
func TestClaimRaceAcrossClonesHasOneWinner(t *testing.T) {
	for trial := 0; trial < 5; trial++ {
		_, rs := clones(t, 20)
		planner := newSigner("planner")
		agents := make([]Signer, len(rs))
		all := []Signer{planner}
		for i := range agents {
			agents[i] = newSigner(fmt.Sprintf("w%02d", i))
			all = append(all, agents[i])
		}
		keys := keysOf(all...)
		if err := rs[0].MakeReady(keysOf(planner), planner, "t1", "o1", 5, 100); err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			if _, err := r.Sync(); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var winners []string
		start := make(chan struct{})
		for i, a := range agents {
			wg.Add(1)
			go func(r Repo, a Signer) {
				defer wg.Done()
				<-start
				if _, err := r.Claim(a, "t1", 300, 101, keys); err == nil {
					mu.Lock()
					winners = append(winners, a.Agent)
					mu.Unlock()
				} else if !errors.Is(err, ErrNotReady) {
					t.Errorf("%s: %v", a.Agent, err)
				}
			}(rs[i], a)
		}
		close(start)
		wg.Wait()
		if len(winners) != 1 {
			t.Fatalf("trial %d: winners %v", trial, winners)
		}
		for i, r := range rs {
			if _, err := r.Sync(); err != nil {
				t.Fatal(err)
			}
			l, err := r.current("t1", keys)
			if err != nil || l.Holder != winners[0] || r.resolve(ReadyPrefix+"t1") != "" {
				t.Fatalf("trial %d: clone %d sees holder %q (%v), want %s", trial, i, l.Holder, err, winners[0])
			}
		}
	}
}

// What one clone writes, another sees after a sync: lane events, the ready
// marker, and a release that deletes the claim.
func TestCloneSeesWhatAnotherPushed(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if _, err := a.Append(planner, 0, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := a.MakeReady(keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if b.resolve(LaneRef("planner", 0)) == "" || b.resolve(ReadyPrefix+"t1") == "" {
		t.Fatal("clone b did not receive a's lane and ready marker")
	}
	if _, err := b.Claim(w, "t1", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	if err := b.Release(w, "t1", "handing back", 102, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if a.resolve(ClaimPrefix+"t1") != "" || a.resolve(ReadyPrefix+"t1") == "" {
		t.Fatal("clone a still sees the released claim, or no ready marker")
	}
}

// A write from a clone that has not seen the latest state is refused as a
// move, so it can sync and retry; a remote that cannot be reached is an
// error of its own, never a lost race.
func TestStaleWriteIsMovedAndUnreachableIsNot(t *testing.T) {
	origin, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	p := newSigner("planner")
	keys := keysOf(p)
	if err := a.MakeReady(keys, p, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	// b has not synced, so it believes t1 has no ready marker. (Its write
	// differs from a's: an identical one is the same commit, a no-op push.)
	if err := b.MakeReady(keys, p, "t1", "", 1, 100); !errors.Is(err, ErrMoved) {
		t.Fatalf("stale MakeReady: %v, want ErrMoved", err)
	}
	// b syncs, so it sees t1 ready, then loses the remote before claiming.
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	w := newSigner("w1")
	gone := Repo{Dir: b.Dir, Remote: origin + "-missing"}
	_, err := gone.Claim(w, "t1", 300, 101, keysOf(p, w))
	if err == nil || errors.Is(err, ErrNotReady) || errors.Is(err, ErrMoved) {
		t.Fatalf("unreachable remote read as a lost race: %v", err)
	}
	if _, err := gone.Sync(); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("sync with no remote: %v", err)
	}
}

// Refs written before the clone had a remote survive the first sync and are
// named; a ref deleted on the remote after a sync saw it is deleted here.
func TestSyncKeepsUnpublishedRefsAndNamesThem(t *testing.T) {
	_, rs := clones(t, 1)
	r := rs[0]
	local := Repo{Dir: r.Dir}
	p := newSigner("planner")
	if err := local.MakeReady(keysOf(p), p, "old", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	only, err := r.Sync()
	if err != nil || strings.Join(only, " ") != HeadPrefix+"old "+ReadyPrefix+"old" {
		t.Fatalf("first sync: %v %v", only, err)
	}
	if r.resolve(ReadyPrefix+"old") == "" {
		t.Fatal("first sync dropped a ref the remote never had")
	}
}

// A verifier on a clone that has not seen a claim cannot mark the task done.
// Here the verifier's clone saw the task filed but never made ready, so its
// done touches no ref the claim touched: only the task's head, which the
// ready and the claim both moved, refuses it.
func TestDoneFromAStaleCloneLosesToAClaim(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w, v := newSigner("planner"), newSigner("w1"), newSigner("v1")
	keys := keysOf(planner, w, v)
	if _, err := a.Append(planner, 0, Event{V: 1, Kind: KindFile, Task: "t1",
		Sections: map[string]string{"spec": "s", "done-when": "- [x] shipped · pr:12"}}, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := b.MakeReady(keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Claim(w, "t1", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(a, keys).Read() // a has not synced: t1 looks unclaimed
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Verify(v, "t1", st, 102, keys); !errors.Is(err, ErrMoved) {
		t.Fatalf("stale verify: %v, want ErrMoved", err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if a.resolve(DonePrefix+"t1") != "" || a.resolve(ClaimPrefix+"t1") == "" {
		t.Fatal("done landed under a live claim")
	}
}

// A planner on a clone that has not seen a claim cannot put the task back in
// the ready queue under it: the ready ref is absent on the remote too (the
// claim deleted it), so only the head refuses the second ready.
func TestReadyFromAStaleCloneLosesToAClaim(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := b.MakeReady(keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Claim(w, "t1", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	if err := a.MakeReady(keys, planner, "t1", "", 3, 102); !errors.Is(err, ErrMoved) {
		t.Fatalf("stale ready under a claim: %v, want ErrMoved", err)
	}
}

// The claim race against a real remote, skipped unless TAFEREEL_TEST_REMOTE names
// one (e.g. a private GitHub repository). Task ids carry a per-run prefix so
// runs never collide, and every ref the test pushed is deleted at the end.
func TestClaimRaceOnRealRemote(t *testing.T) {
	url := os.Getenv("TAFEREEL_TEST_REMOTE")
	if url == "" {
		t.Skip("TAFEREEL_TEST_REMOTE not set")
	}
	n, trials := 20, 5
	root := t.TempDir()
	rs := make([]Repo, n)
	for i := range rs {
		dir := fmt.Sprintf("%s/c%02d", root, i)
		for _, args := range [][]string{{"init", "-q", "--bare", dir}, {"-C", dir, "remote", "add", "origin", url}} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		rs[i] = OpenRepo(dir)
	}
	run := fmt.Sprintf("race-%d", time.Now().UnixNano())
	var pushed []string
	defer func() {
		if len(pushed) == 0 {
			return
		}
		args := []string{"push", "--quiet", "origin"}
		for _, ref := range pushed {
			args = append(args, ":"+ref)
		}
		if out, err := rs[0].net(args...); err != nil {
			t.Logf("cleanup (refs already gone are fine): %v %s", err, out)
		}
	}()
	planner := newSigner("planner")
	agents := make([]Signer, n)
	all := []Signer{planner}
	for i := range agents {
		agents[i] = newSigner(fmt.Sprintf("w%02d", i))
		all = append(all, agents[i])
	}
	keys := keysOf(all...)
	var syncs []time.Duration
	for trial := 0; trial < trials; trial++ {
		task := fmt.Sprintf("%s-%d", run, trial)
		if err := rs[0].MakeReady(keys, planner, task, "", 0, 100); err != nil {
			t.Fatal(err)
		}
		pushed = append(pushed, HeadPrefix+task, ClaimPrefix+task)
		for _, r := range rs {
			t0 := time.Now()
			if _, err := r.Sync(); err != nil {
				t.Fatal(err)
			}
			syncs = append(syncs, time.Since(t0))
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var winners []string
		var won Lease
		start := make(chan struct{})
		for i, a := range agents {
			wg.Add(1)
			go func(r Repo, a Signer) {
				defer wg.Done()
				<-start
				if l, err := r.Claim(a, task, 300, 101, keys); err == nil {
					mu.Lock()
					won = l
					winners = append(winners, a.Agent)
					mu.Unlock()
				} else if !errors.Is(err, ErrNotReady) {
					t.Errorf("%s: a loss not read as one: %v", a.Agent, err)
				}
			}(rs[i], a)
		}
		t0 := time.Now()
		close(start)
		wg.Wait()
		t.Logf("trial %d: winners %v in %v", trial, winners, time.Since(t0))
		if len(winners) != 1 {
			t.Fatalf("trial %d: %d winners", trial, len(winners))
		}
		// What the clients believe is not enough: the remote's refs must be
		// the winner's, or an atomic push applied part of a loser's update.
		tips, err := rs[0].remoteTips()
		if err != nil {
			t.Fatal(err)
		}
		if tips[ClaimPrefix+task] != won.OID || tips[HeadPrefix+task] != won.OID || tips[ReadyPrefix+task] != "" {
			t.Fatalf("trial %d: remote claim %s head %s ready %q, winner's lease %s",
				trial, tips[ClaimPrefix+task], tips[HeadPrefix+task], tips[ReadyPrefix+task], won.OID)
		}
	}
	sort.Slice(syncs, func(i, j int) bool { return syncs[i] < syncs[j] })
	t.Logf("sync p50 %v p95 %v over %d", syncs[len(syncs)/2], syncs[len(syncs)*95/100], len(syncs))
}

// A refusal reads as a lost race only from the reason git or the host gives,
// in the forms each was seen to give, never from a ref name: a task whose id
// contains "stale-info" is still classified by its reason.
func TestLostRaceReadsReasonsNotRefNames(t *testing.T) {
	hosted := "!\tabc:refs/tafereel/head/t1\t[remote rejected] (cannot lock ref 'refs/tafereel/head/t1': is at " +
		strings.Repeat("a", 40) + " but expected " + strings.Repeat("b", 40) + ")"
	cases := []struct {
		porcelain string
		moved     bool
	}{
		{hosted, true},
		{"!\tabc:refs/tafereel/ready/t1\t[rejected] (stale info)", true},
		{"!\tabc:refs/tafereel/claims/t1\t[remote rejected] (atomic transaction failed)", true},
		{"!\tabc:refs/tafereel/claims/stale-info\t[remote rejected] (permission denied)", false},
		{"!\tabc:refs/tafereel/claims/t1\t[remote rejected] (cannot lock ref 'refs/tafereel/claims/t1': unable to create lock)", false},
		{hosted + "\n!\tabc:refs/tafereel/claims/t1\t[remote rejected] (pre-receive hook declined)", false},
		{"!\t:refs/tafereel/ready/t1\t[remote rejected] (cannot lock ref 'refs/tafereel/ready/t1': unable to resolve reference 'refs/tafereel/ready/t1')\n" +
			"!\tabc:refs/tafereel/claims/t1\t[remote rejected] (missing necessary objects)", true},
		{"!\tabc:refs/tafereel/claims/t1\t[remote rejected] (missing necessary objects)", false},
		{"!\t(delete):refs/tafereel/claims/t1\t[rejected] (atomic push failed)\n" +
			"!\tabc:refs/tafereel/lanes/a/0\t[rejected] (stale info)", true},
		{"!\tabc:refs/tafereel/claims/t1\t[rejected] (atomic push failed)", false},
		{"*\tabc:refs/tafereel/claims/t1\t[new reference]", false},
		{"!\tabc:refs/tafereel/claims/a(stale info)\t[remote rejected] (permission denied)", false},
	}
	for _, tc := range cases {
		if got := lostRace(tc.porcelain); got != tc.moved {
			t.Errorf("lostRace(%q) = %v, want %v", tc.porcelain, got, tc.moved)
		}
	}
}

// A ref this clone pushed and another clone later deleted is deleted here at
// the next sync: the push recorded it in the mirror, so the sync knows the
// remote had it and does not mistake it for one never published.
func TestSyncDropsWhatAnotherCloneDeleted(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := a.MakeReady(keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Claim(w, "t1", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	only, err := a.Sync()
	if err != nil || len(only) != 0 {
		t.Fatalf("sync: %v %v", only, err)
	}
	if a.resolve(ReadyPrefix+"t1") != "" || a.resolve(ClaimPrefix+"t1") == "" {
		t.Fatal("clone a kept the ready marker b's claim deleted")
	}
}

// A sync whose local update fails, because another process on the clone
// holds a ref's lock, has already dropped the ready marker from the mirror.
// The next sync still deletes it, since the marker is in the remote's history
// for the task, and does not name it as never published.
func TestSyncDropsADeletedMarkerAfterASyncThatFailedLocally(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := a.MakeReady(keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Claim(w, "t1", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	lock, err := a.git("", "rev-parse", "--git-path", ClaimPrefix+"t1.lock")
	if err != nil {
		t.Fatal(err)
	}
	lock = strings.TrimSpace(lock)
	if !filepath.IsAbs(lock) {
		lock = filepath.Join(a.Dir, lock)
	}
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if a.resolve(ReadyPrefix+"t1") == "" {
		t.Fatal("the locked sync applied its update; the test no longer reaches the failure")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	only, err := a.Sync()
	if err != nil || len(only) != 0 {
		t.Fatalf("sync after the failed one: only %v, err %v", only, err)
	}
	if a.resolve(ReadyPrefix+"t1") != "" || a.resolve(ClaimPrefix+"t1") == "" {
		t.Fatal("clone a kept the ready marker b's claim deleted")
	}
}

// fakeHost makes the host refuse the first pushes the way GitHub did under
// load, running real pushes after; land makes a refused push land anyway.
func fakeHost(t *testing.T, refusals int, reason string, land bool) *int {
	t.Helper()
	oldNet, oldBack := pushNet, pushBackoff
	t.Cleanup(func() { pushNet, pushBackoff = oldNet, oldBack })
	pushBackoff = []time.Duration{0, 0, 0, 0, 0}
	calls := 0
	pushNet = func(r Repo, args ...string) (string, error) {
		calls++
		if calls > refusals {
			return r.net(args...)
		}
		if land {
			if _, err := r.net(args...); err != nil {
				t.Fatalf("landing push: %v", err)
			}
		}
		return "To origin\n!\tx:refs/tafereel/lanes/a\t[remote rejected] (" + reason + ")\nDone\n", errors.New("exit status 1")
	}
	return &calls
}

// A push the host refuses for its own reasons is retried until it lands.
func TestPushRetriesWhenTheHostRefuses(t *testing.T) {
	_, rs := clones(t, 1)
	calls := fakeHost(t, 2, "failed", false)
	oldJ := jitter
	t.Cleanup(func() { jitter = oldJ })
	waits := 0
	jitter = func(d time.Duration) time.Duration { waits++; return 0 }
	if _, err := rs[0].Append(newSigner("a"), 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "x"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := rs[0].Flush(); err != nil {
		t.Fatalf("flush after two host refusals: %v", err)
	}
	if *calls != 3 || waits != 2 {
		t.Fatalf("%d attempts and %d jittered waits, want 3 and 2", *calls, waits)
	}
}

// A push the host applied but reported as failed is not mistaken, on retry,
// for a lost race.
func TestPushThatLandedDespiteAFailureIsNotALostRace(t *testing.T) {
	_, rs := clones(t, 1)
	planner := newSigner("planner")
	fakeHost(t, 1, "Internal Server Error", true)
	if err := rs[0].MakeReady(keysOf(planner), planner, "t1", "o1", 5, 100); err != nil {
		t.Fatalf("make ready that landed on the first attempt: %v", err)
	}
}

// A refusal that is not the host's, such as a hook declining, is not retried,
// and attempts stop at the backoff schedule's length.
func TestPushGivesUpOnRefusalsThatAreNotTheHosts(t *testing.T) {
	_, rs := clones(t, 1)
	if _, err := rs[0].Append(newSigner("a"), 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "x"}, 1); err != nil {
		t.Fatal(err)
	}
	calls := fakeHost(t, 99, "pre-receive hook declined", false)
	if err := rs[0].Flush(); err == nil || *calls != 1 {
		t.Fatalf("hook refusal: err %v after %d attempts", err, *calls)
	}
	calls = fakeHost(t, 99, "failed", false)
	if err := rs[0].Flush(); err == nil || *calls != len(pushBackoff) {
		t.Fatalf("endless host refusal: err %v after %d attempts", err, *calls)
	}
}

// A busy host waits four times longer than one failed push, and every wait
// is spread so a refused fleet does not retry in step.
func TestBackoffWaitsLongerOnABusyHostAndIsSpread(t *testing.T) {
	old, oldJ := pushBackoff, jitter
	t.Cleanup(func() { pushBackoff, jitter = old, oldJ })
	pushBackoff = []time.Duration{time.Second, 0}
	if got := backoffFor(pushBackoff, 0, "remote: repository is too busy"); got < 2*time.Second || got >= 6*time.Second {
		t.Fatalf("busy host waited %v, want 2s to 6s", got)
	}
	if got := backoffFor(pushBackoff, 0, "error: RPC failed; HTTP 429 curl 22"); got < 2*time.Second {
		t.Fatalf("429 waited %v", got)
	}
	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		got := backoffFor(pushBackoff, 0, "[remote rejected] (failed)")
		if got < 500*time.Millisecond || got >= 1500*time.Millisecond {
			t.Fatalf("failed push waited %v, want 0.5s to 1.5s", got)
		}
		seen[got] = true
	}
	if len(seen) < 10 {
		t.Fatalf("waits are not spread: %d distinct of 50", len(seen))
	}
}

// Lane events wait on the clone and go up together: five appends make no
// request, one flush makes one push, and another clone then sees all five.
func TestLaneEventsGoUpTogetherInOneFlush(t *testing.T) {
	_, rs := clones(t, 2)
	a := newSigner("a")
	calls := 0
	old := pushNet
	t.Cleanup(func() { pushNet = old })
	pushNet = func(r Repo, args ...string) (string, error) { calls++; return r.net(args...) }
	for i := 0; i < 5; i++ {
		if _, err := rs[0].Append(a, 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: fmt.Sprint(i)}, int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 0 || !rs[0].Pending() {
		t.Fatalf("appends pushed %d times; pending %v", calls, rs[0].Pending())
	}
	if err := rs[0].Flush(); err != nil || calls != 1 || rs[0].Pending() {
		t.Fatalf("flush: %v after %d pushes; pending %v", err, calls, rs[0].Pending())
	}
	if err := rs[0].Flush(); err != nil || calls != 1 {
		t.Fatalf("an idle flush made a request: %v, %d pushes", err, calls)
	}
	if _, err := rs[1].Sync(); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(rs[1], keysOf(a)).Read()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(st.Orphans); got != 5 { // handoffs on an unfiled task: all five arrived
		t.Fatalf("other clone holds %d of 5 events", got)
	}
}

// A sync whose flush fails never drops this clone's unpushed events, and a
// transition carries them to the remote in its own push.
func TestUnpushedEventsSurviveASyncAndRideWithATransition(t *testing.T) {
	origin, rs := clones(t, 1)
	planner := newSigner("planner")
	if _, err := rs[0].Append(planner, 0, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] x"}}, 1); err != nil {
		t.Fatal(err)
	}
	lane := LaneRef("planner", 0)
	tip := rs[0].resolve(lane)
	calls := fakeHost(t, 99, "pre-receive hook declined", false)
	if _, err := rs[0].Sync(); err == nil {
		t.Fatal("sync hid a failed flush")
	}
	if rs[0].resolve(lane) != tip {
		t.Fatal("a failed flush dropped this clone's events")
	}
	*calls = 99 // the host accepts from here
	if err := rs[0].MakeReady(keysOf(planner), planner, "t1", "o1", 5, 100); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("git", "-C", origin, "rev-parse", lane).Output()
	if strings.TrimSpace(string(out)) != tip {
		t.Fatalf("the transition did not carry the pending lane: remote has %q", out)
	}
}

// A write that lands between a sync's flush and its fetch is still on the
// clone afterwards: the fetch never rolls a lane back to the remote's older
// tip.
func TestSyncNeverRollsBackAWriteMadeDuringIt(t *testing.T) {
	_, rs := clones(t, 1)
	a := newSigner("a")
	if _, err := rs[0].Append(a, 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "first"}, 1); err != nil {
		t.Fatal(err)
	}
	old := pushNet
	t.Cleanup(func() { pushNet = old })
	var late string
	pushNet = func(r Repo, args ...string) (string, error) {
		out, err := r.net(args...)
		if late == "" { // another write lands just after the flush's push
			late, _ = rs[0].Append(a, 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "late"}, 2)
		}
		return out, err
	}
	if _, err := rs[0].Sync(); err != nil {
		t.Fatal(err)
	}
	if got := rs[0].resolve(LaneRef("a", 0)); late == "" || got != late {
		t.Fatalf("the late write was rolled back: lane at %s, late write %s", got, late)
	}
	if !rs[0].Pending() {
		t.Fatal("the late write is not pending for the next flush")
	}
}

// The sync gap doubles with every sync that brings nothing, failed ones
// included, up to its maximum, and drops back once one brings something.
func TestSyncGapStretchesWhileQuietAndResetsOnNews(t *testing.T) {
	_, rs := clones(t, 2)
	var gaps []time.Duration
	for i := 0; i < 6; i++ {
		if _, err := rs[0].Sync(); err != nil {
			t.Fatal(err)
		}
		gaps = append(gaps, rs[0].NextSyncGap())
	}
	want := []time.Duration{4, 8, 16, 30, 30, 30}
	for i, w := range want {
		if gaps[i] != w*time.Second {
			t.Fatalf("gaps %v, want %v seconds", gaps, want)
		}
	}
	if _, err := rs[1].Append(newSigner("b"), 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "news"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := rs[1].Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[0].Sync(); err != nil {
		t.Fatal(err)
	}
	if g := rs[0].NextSyncGap(); g != 2*time.Second {
		t.Fatalf("after news the gap is %v, want 2s", g)
	}
	down := rs[0]
	down.Remote = t.TempDir() + "/gone.git"
	before := down.LastSync().Quiet
	down.Sync()
	if down.LastSync().Quiet != before+1 {
		t.Fatal("a failed sync did not stretch the gap")
	}
}

// Rates come from the clone's git config in the one call OpenRepo already
// makes; a value that does not parse keeps the default and is named.
func TestRatesComeFromTheClonesGitConfig(t *testing.T) {
	_, rs := clones(t, 1)
	set := func(k, v string) {
		if out, err := exec.Command("git", "-C", rs[0].Dir, "config", k, v).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	set("tafereel.flushAfter", "500ms")
	set("tafereel.syncGap", "1s")
	set("tafereel.syncGapMax", "nonsense")
	set("tafereel.backoff", "0,0")
	r := OpenRepo(rs[0].Dir)
	if r.FlushDelay() != 500*time.Millisecond || r.NextSyncGap() != time.Second || r.Remote == "" {
		t.Fatalf("flush %v, gap %v, remote %q", r.FlushDelay(), r.NextSyncGap(), r.Remote)
	}
	if len(r.Rates.Bad) != 1 || !strings.Contains(strings.ToLower(r.Rates.Bad[0]), "syncgapmax") {
		t.Fatalf("bad settings named: %v", r.Rates.Bad)
	}
	if _, err := r.Append(newSigner("a"), 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "x"}, 1); err != nil {
		t.Fatal(err)
	}
	calls := fakeHost(t, 99, "failed", false)
	if err := r.Flush(); err == nil || *calls != 2 {
		t.Fatalf("configured backoff of two attempts: err %v after %d", err, *calls)
	}
}

// No setting can make a clone lean on the host harder than the bounds: a
// zero flush, a zero backoff, a sync gap too short or a quiet gap too long
// are each held to the bound and named.
func TestRatesAreHeldToBoundsThatProtectTheHost(t *testing.T) {
	rt := parseRates(strings.Join([]string{
		"tafereel.flushafter 0s",
		"tafereel.syncgap 1ms",
		"tafereel.syncgapmax 2h",
		"tafereel.backoff 0,50ms,1s",
	}, "\n"))
	if rt.FlushAfter != MinFlushAfter || rt.SyncGap != MinSyncGap || rt.SyncGapMax != MaxSyncGapMax {
		t.Fatalf("flush %v, gap %v, max %v", rt.FlushAfter, rt.SyncGap, rt.SyncGapMax)
	}
	want := []time.Duration{MinBackoffStep, MinBackoffStep, time.Second}
	for i, w := range want {
		if rt.Backoff[i] != w {
			t.Fatalf("backoff %v, want %v", rt.Backoff, want)
		}
	}
	if len(rt.Clamped) != 4 {
		t.Fatalf("clamped settings named: %v", rt.Clamped)
	}
	if ok := parseRates("tafereel.flushafter 5s\ntafereel.syncgapmax 45s"); len(ok.Clamped) != 0 {
		t.Fatalf("values within the bounds were clamped: %v", ok.Clamped)
	}
}

// A self-hosted operator lifts the bounds with tafereel.unbounded, and any
// value that parses then stands as set.
func TestUnboundedLetsASelfHostedClonePickAnyRate(t *testing.T) {
	rt := parseRates("tafereel.flushafter 0s\ntafereel.backoff 0,0\ntafereel.syncgapmax 2h\ntafereel.unbounded true")
	if rt.FlushAfter != 0 || rt.Backoff[0] != 0 || rt.SyncGapMax != 2*time.Hour || len(rt.Clamped) != 0 {
		t.Fatalf("unbounded clone was clamped: %+v", rt)
	}
	if bad := parseRates("tafereel.unbounded true\ntafereel.flushafter -1s"); len(bad.Bad) != 1 {
		t.Fatalf("a negative value passed on an unbounded clone: %+v", bad)
	}
}

// A managed clone needs only the workspace's URL: the first open creates it,
// a sync brings in what other clones pushed, writes reach the remote, and a
// second open finds the same clone.
func TestManagedCloneNeedsOnlyTheURL(t *testing.T) {
	origin, rs := clones(t, 1)
	a := newSigner("a")
	if _, err := rs[0].Append(a, 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "from a checkout"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := rs[0].Flush(); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	m, err := OpenManaged(origin, cache, "")
	if err != nil {
		t.Fatal(err)
	}
	if m.LocalOnly() {
		t.Fatal("the managed clone has no remote")
	}
	if _, err := m.Sync(); err != nil {
		t.Fatal(err)
	}
	if got, want := m.resolve(LaneRef("a", 0)), rs[0].resolve(LaneRef("a", 0)); got == "" || got != want {
		t.Fatalf("managed clone lane %q, origin's %q", got, want)
	}
	if _, err := m.Append(newSigner("desk"), 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "from the chat"}, 2); err != nil {
		t.Fatal(err)
	}
	if err := m.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[0].Sync(); err != nil {
		t.Fatal(err)
	}
	if rs[0].resolve(LaneRef("desk", 0)) == "" {
		t.Fatal("the managed clone's write never reached the checkout")
	}
	again, err := OpenManaged(origin, cache, "")
	if err != nil || again.Dir != m.Dir {
		t.Fatalf("second open: %v, dir %q vs %q", err, again.Dir, m.Dir)
	}
	if _, err := OpenManaged(origin+"-other", cache, ""); err != nil {
		t.Fatal(err)
	}
}

// A token reaches git as an HTTPS auth header for github.com, in the
// network call's environment alone: it is never in the clone's config on
// disk, and a remote on another host or over plain http never gets it.
func TestTokenAuthenticatesNetworkCallsWithoutTouchingConfig(t *testing.T) {
	origin, _ := clones(t, 1)
	m, err := OpenManaged(origin, t.TempDir(), "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.net("config", "--get-urlmatch", "http.extraHeader", "https://github.com/o/r.git")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:s3cret")); strings.TrimSpace(out) != want {
		t.Fatalf("header %q", out)
	}
	for _, other := range []string{"https://evil.example/o/r.git", "http://github.com/o/r.git", "https://github.com.evil.example/o/r.git"} {
		if out, _ := m.net("config", "--get-urlmatch", "http.extraHeader", other); strings.TrimSpace(out) != "" {
			t.Errorf("%s gets the token: %q", other, out)
		}
	}
	if cfg, _ := os.ReadFile(filepath.Join(m.Dir, "config")); strings.Contains(string(cfg), "s3cret") || strings.Contains(string(cfg), base64.StdEncoding.EncodeToString([]byte("x-access-token:s3cret"))) {
		t.Fatal("the token was written to the clone's config")
	}
	if local, _ := m.git("", "config", "--get-urlmatch", "http.extraHeader", "https://github.com/o/r.git"); strings.TrimSpace(local) != "" {
		t.Fatal("the token leaked into plumbing calls")
	}
}

// A flush of the holder's own lane that lands while its release is being
// pushed is not a lost claim: the release goes through and the handoff
// reaches the remote. A lane the remote holds that this clone's does not
// descend from is never written over: that release still loses.
func TestAReleaseRacingItsOwnFlushIsNotALostClaim(t *testing.T) {
	origin, rs := clones(t, 2)
	planner, w := newSigner("planner"), newSigner("w")
	keys := keysOf(planner, w)
	if _, err := rs[0].Append(planner, 0, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] x"}}, 90); err != nil {
		t.Fatal(err)
	}
	if err := rs[0].MakeReady(keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[0].Claim(w, "t1", 600, 110, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[0].Append(w, 0, Event{V: 1, Kind: KindStatus, Task: "t1", Status: "Merged"}, 120); err != nil {
		t.Fatal(err)
	}
	// The flush the status write scheduled lands first, as another process
	// would: the lane is on the remote, and this clone has not yet noted it.
	if out, err := exec.Command("git", "-C", rs[0].Dir, "push", "-q", origin, "refs/tafereel/lanes/*:refs/tafereel/lanes/*").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := rs[0].Release(w, "t1", "merged; nothing left", 130, keys); err != nil {
		t.Fatalf("a release racing its own flush: %v", err)
	}
	if _, err := rs[1].Sync(); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(rs[1], keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if l, err := rs[1].LeaseOf("t1", keys); err != nil || l == nil || l.State != "ready" || len(st.Tasks["t1"].Handoffs) != 1 {
		t.Fatalf("after the release the remote holds %+v (%v), %d handoffs", l, err, len(st.Tasks["t1"].Handoffs))
	}

	// The same agent writes on another clone; this clone's lane no longer
	// descends from the remote's, and its release is refused, not forced.
	if _, err := rs[0].Claim(w, "t1", 600, 140, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[1].Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[1].Append(w, 0, Event{V: 1, Kind: KindComment, Task: "t1", Text: "from the other clone"}, 150); err != nil {
		t.Fatal(err)
	}
	if err := rs[1].Flush(); err != nil {
		t.Fatal(err)
	}
	if err := rs[0].Release(w, "t1", "done here", 160, keys); !errors.Is(err, ErrLost) {
		t.Fatalf("a release over a lane it does not descend from: %v", err)
	}
}

// Two agents reading through one clone sync at once. Their fetches collide on
// the mirror refs, which is another sync doing the same work, never an
// unreachable origin; afterwards the clone matches origin.
func TestConcurrentSyncsInOneCloneAreNotAnOutage(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner := newSigner("planner")
	keys := keysOf(planner)
	for round := 0; round < 6; round++ {
		for i := 0; i < 8; i++ {
			task := fmt.Sprintf("t%d-%d", round, i)
			if _, err := a.Append(planner, 0, Event{V: 1, Kind: KindFile, Task: task, Sections: map[string]string{"spec": "s"}}, 0); err != nil {
				t.Fatal(err)
			}
			if err := a.MakeReady(keys, planner, task, "", 0, int64(100+round*10+i)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := a.Sync(); err != nil {
			t.Fatal(err)
		}
		errs := make([]error, 6)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Add(1)
			go func() { defer wg.Done(); _, errs[i] = b.Sync() }()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d: a concurrent sync failed: %v", round, err)
			}
		}
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	ta, _, _ := a.Tips("refs/tafereel/")
	tb, _, _ := b.Tips("refs/tafereel/")
	if !reflect.DeepEqual(ta, tb) {
		t.Fatalf("clone b does not match origin after concurrent syncs: %d refs vs %d", len(tb), len(ta))
	}
}

// tafereel runs no git maintenance, so a sync packs what it moved: a clone
// whose refs stayed loose files read them all on every for-each-ref.
func TestASyncThatMovedRefsLeavesNoneLoose(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner := newSigner("planner")
	keys := keysOf(planner)
	for i, id := range []string{"t1", "t2", "t3"} {
		if err := a.MakeReady(keys, planner, id, "", 0, int64(100+i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if b.resolve(ReadyPrefix+"t3") == "" {
		t.Fatal("the sync did not bring a's refs")
	}
	dir, err := b.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	var loose []string
	filepath.WalkDir(filepath.Join(dir, "refs", "tafereel"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			loose = append(loose, p)
		}
		return nil
	})
	if len(loose) > 0 {
		t.Fatalf("%d refs left loose after the sync, first %s", len(loose), loose[0])
	}
}

// Two clones writing as one agent fork its lane. Sync keeps this clone's
// events and names the fork instead of taking the remote's lane over them.
func TestASyncNeverDropsEventsFromALaneAnotherCloneForked(t *testing.T) {
	_, rs := clones(t, 2)
	s := newSigner("w@p")
	mustAppend(t, rs[0], s, Event{Kind: KindComment, Task: "t1", Text: "from a"}, 0)
	if _, err := rs[0].Sync(); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, rs[1], s, Event{Kind: KindComment, Task: "t1", Text: "from b"}, 0)
	_, err := rs[1].Sync()
	if !errors.Is(err, ErrForked) || !strings.Contains(err.Error(), LaneRef("w@p", 0)) {
		t.Fatalf("sync of a forked lane: %v", err)
	}
	evs, _ := read(t, rs[1], keysOf(s))
	if len(evs) != 1 || evs[0].Event.Text != "from b" {
		t.Fatalf("clone b holds %+v, want its own event", evs)
	}
}

// A release whose push the host applied but answered as failed, every time,
// is reported ok when tried again, not lost to itself; a release that truly
// lost to another agent's reap is still lost.
func TestARetriedReleaseThatHadLandedIsOkAndOneAReapBeatIsLost(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w, reaper := newSigner("planner"), newSigner("w1"), newSigner("r1")
	keys := keysOf(planner, w, reaper)
	for _, task := range []string{"t1", "t2"} {
		if err := a.MakeReady(keys, planner, task, "", 0, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Claim(w, task, 300, 101, keys); err != nil {
			t.Fatal(err)
		}
	}
	real, oldBack := pushNet, pushBackoff
	t.Cleanup(func() { pushNet, pushBackoff = real, oldBack })
	pushBackoff = []time.Duration{0, 0, 0}
	landed := false
	pushNet = func(r Repo, args ...string) (string, error) { // the first push lands; every answer says it failed
		if !landed {
			landed = true
			if _, err := real(r, args...); err != nil {
				t.Fatalf("landing push: %v", err)
			}
		}
		return "To origin\n!\tx:refs/tafereel/claims/t1\t[remote rejected] (failed)\nDone\n", errors.New("exit status 1")
	}
	if err := a.Release(w, "t1", "done; nothing left", 200, keys); !errors.Is(err, ErrPushFailed) {
		t.Fatalf("the first release: %v, want a push failure", err)
	}
	pushNet = real
	if err := a.ReleaseNoted(w, "t1", 210, keys); err != nil {
		t.Fatalf("a release retried after its push had landed: %v", err)
	}

	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := b.Reap(reaper, "t2", 500, keys); err != nil {
		t.Fatal(err)
	}
	if err := a.ReleaseNoted(w, "t2", 510, keys); !errors.Is(err, ErrLost) {
		t.Fatalf("a release a reap beat: %v, want lost", err)
	}
}

// A managed clone opens only an address git cannot read as an option and
// that never travels in clear text: https, ssh, or a local path.
func TestAManagedCloneRefusesAnAddressGitCouldReadAsAnOption(t *testing.T) {
	for _, url := range []string{"--upload-pack=touch x", "-c", "-oProxyCommand=x@h:p", "http://github.com/o/r.git", "git://github.com/o/r.git", "ext::sh -c x", "relative/dir", "https://github.com/o/r.git\n-x"} {
		if err := checkCloneURL(url); err == nil {
			t.Errorf("%q accepted", url)
		}
		if _, err := OpenManaged(url, t.TempDir(), ""); err == nil {
			t.Errorf("%q opened", url)
		}
	}
	for _, url := range []string{"https://github.com/o/r.git", "ssh://git@github.com/o/r.git", "git@github.com:o/r.git", t.TempDir()} {
		if err := checkCloneURL(url); err != nil {
			t.Errorf("%q: %v", url, err)
		}
	}
}
