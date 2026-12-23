package kernel

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tearPushes makes the remote half-apply the first n pushes, through git's
// own code. A ref whose file names no object is what a scan sees when a
// concurrent push deletes a ref under it: receive-pack's connectivity check
// then fails every command that brings an object, and git commits the rest of
// the "atomic" transaction, the deletes, without them.
func tearPushes(t *testing.T, origin string, n int) *int {
	t.Helper()
	oldNet, oldBack := pushNet, pushBackoff
	t.Cleanup(func() { pushNet, pushBackoff = oldNet, oldBack })
	pushBackoff = []time.Duration{0, 0, 0}
	ghost := filepath.Join(origin, ReadyPrefix, "ghost")
	calls := 0
	pushNet = func(r Repo, args ...string) (string, error) {
		calls++
		if calls > n {
			return oldNet(r, args...)
		}
		if err := os.MkdirAll(filepath.Dir(ghost), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ghost, []byte(zeroOID+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(ghost)
		out, err := oldNet(r, args...)
		if err == nil {
			t.Skip("this git does not fail a push on a broken ref (GIT_REF_PARANOIA off)")
		}
		return out, err
	}
	return &calls
}

// remoteRefs is what a clone made now would see.
func remoteRefs(t *testing.T, r Repo) map[string]string {
	t.Helper()
	tips, err := r.remoteTips()
	if err != nil {
		t.Fatal(err)
	}
	return tips
}

// A claim whose push the host half-applied, deleting the ready marker and
// refusing the claim, is finished by the retry: the task is never left
// neither ready nor claimed.
func TestAClaimTheHostHalfAppliedIsFinished(t *testing.T) {
	origin, rs := clones(t, 2)
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := rs[0].MakeReady(keys, planner, "t1", "o1", 5, 100); err != nil {
		t.Fatal(err)
	}
	calls := tearPushes(t, origin, 1)
	l, err := rs[0].Claim(w, "t1", 300, 101, keys)
	got := remoteRefs(t, rs[0])
	if err != nil {
		t.Fatalf("claim: %v; the remote is left with %v", err, got)
	}
	if got[ClaimPrefix+"t1"] != l.OID || got[HeadPrefix+"t1"] != l.OID || got[ReadyPrefix+"t1"] != "" || *calls != 2 {
		t.Fatalf("after %d pushes the remote has %v, want the claim and head at %s", *calls, got, l.OID)
	}
	for i, r := range rs {
		if _, err := r.Sync(); err != nil {
			t.Fatalf("clone %d: %v", i, err)
		}
		if cur, err := r.current("t1", keys); err != nil || cur.OID != l.OID || r.resolve(ReadyPrefix+"t1") != "" {
			t.Fatalf("clone %d holds %+v (%v)", i, cur, err)
		}
	}
}

// Another clone that moves the task between the halves wins whole: the retry
// is still conditioned on the head, so it reads as a lost race.
func TestAHalfAppliedClaimAnotherCloneOvertookIsLost(t *testing.T) {
	origin, rs := clones(t, 2)
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := rs[0].MakeReady(keys, planner, "t1", "o1", 5, 100); err != nil {
		t.Fatal(err)
	}
	real := pushNet
	calls := tearPushes(t, origin, 1)
	tear := pushNet
	pushNet = func(r Repo, args ...string) (string, error) {
		out, err := tear(r, args...)
		if *calls == 1 {
			pushNet = real
			// This clone never saw the task ready, so it can ready it now.
			if _, err := rs[1].Sync(); err != nil {
				t.Fatal(err)
			}
			if err := rs[1].MakeReady(keys, planner, "t1", "o1", 5, 102); err != nil {
				t.Fatal(err)
			}
		}
		return out, err
	}
	if _, err := rs[0].Claim(w, "t1", 300, 101, keys); err != ErrNotReady {
		t.Fatalf("claim overtaken between its halves: %v, want not ready", err)
	}
	got := remoteRefs(t, rs[0])
	if got[ReadyPrefix+"t1"] == "" || got[ReadyPrefix+"t1"] != got[HeadPrefix+"t1"] || got[ClaimPrefix+"t1"] != "" {
		t.Fatalf("the remote has %v, want the task ready and unclaimed", got)
	}
}

// A lane event that landed while the claim was refused whole tears nothing,
// so the failure is the host's refusal and safe to retry.
func TestALaneThatLandedAloneIsNotATornTask(t *testing.T) {
	_, rs := clones(t, 1)
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := rs[0].MakeReady(keys, planner, "t1", "o1", 5, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := rs[0].Append(w, 0, Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "x"}, 101); err != nil {
		t.Fatal(err)
	}
	real, oldBack := pushNet, pushBackoff
	t.Cleanup(func() { pushNet, pushBackoff = real, oldBack })
	pushBackoff = []time.Duration{0}
	pushNet = func(r Repo, args ...string) (string, error) {
		out := ""
		for _, a := range args {
			if _, ref, ok := strings.Cut(a, ":"); ok && !strings.HasPrefix(a, "--") {
				if strings.HasPrefix(ref, LanePrefix) {
					out += "*\t" + a + "\t[new reference]\n"
				} else {
					out += "!\t" + a + "\t[remote rejected] (missing necessary objects)\n"
				}
			}
		}
		return out, errors.New("exit status 1")
	}
	if _, err := rs[0].Claim(w, "t1", 300, 102, keys); !errors.Is(err, ErrPushFailed) || errors.Is(err, ErrTorn) {
		t.Fatalf("a claim refused whole beside a landed lane: %v, want the host's refusal", err)
	}
}

// The same when the head landed and the claim did not: the head stays a
// condition of the retry, so a claim is never created beside a newer marker.
func TestAClaimWhoseHeadLandedAloneAndWasOvertakenIsLost(t *testing.T) {
	_, rs := clones(t, 2)
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	if err := rs[0].MakeReady(keys, planner, "t1", "o1", 5, 100); err != nil {
		t.Fatal(err)
	}
	real, oldBack := pushNet, pushBackoff
	t.Cleanup(func() { pushNet, pushBackoff = real, oldBack })
	pushBackoff = []time.Duration{0, 0, 0}
	pushNet = func(r Repo, args ...string) (string, error) {
		pushNet = real
		var part []string
		for _, a := range args {
			if !strings.Contains(a, ClaimPrefix) {
				part = append(part, a)
			}
		}
		out, err := real(r, part...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rs[1].Sync(); err != nil {
			t.Fatal(err)
		}
		if err := rs[1].MakeReady(keys, planner, "t1", "o1", 5, 102); err != nil {
			t.Fatal(err)
		}
		return out + "!\tx:" + ClaimPrefix + "t1\t[remote rejected] (missing necessary objects)\n", errors.New("exit status 1")
	}
	if _, err := rs[0].Claim(w, "t1", 300, 101, keys); err != ErrNotReady {
		t.Fatalf("claim overtaken between its halves: %v, want not ready", err)
	}
	if got := remoteRefs(t, rs[0]); got[ClaimPrefix+"t1"] != "" || got[ReadyPrefix+"t1"] != got[HeadPrefix+"t1"] {
		t.Fatalf("the remote has %v, want the task ready and unclaimed", got)
	}
}

// Torn names, from any clone, each task a half-applied push left on no
// queue, and its command puts the marker back where the head says.
func TestTornFindsALostTaskAndItsCommandRestoresIt(t *testing.T) {
	origin, rs := clones(t, 2)
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	for _, task := range []string{"claimed", "lost", "ready"} {
		if err := rs[0].MakeReady(keys, planner, task, "o1", 5, 100); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rs[0].Claim(w, "claimed", 300, 101, keys); err != nil {
		t.Fatal(err)
	}
	if torn, err := rs[0].Torn(keys); err != nil || len(torn) != 0 {
		t.Fatalf("a whole store: %v %v", torn, err)
	}
	real := pushNet
	tearPushes(t, origin, 1)
	pushBackoff = []time.Duration{0} // the process gives up before a retry
	if _, err := rs[0].Claim(w, "lost", 300, 101, keys); err == nil || !strings.Contains(err.Error(), "tafereel torn") {
		t.Fatalf("a claim left half-applied: %v, want it to name tafereel torn", err)
	}
	pushNet = real
	_, _ = rs[0].Sync() // keeps its own ready marker, and says so
	if _, err := rs[1].Sync(); err != nil {
		t.Fatal(err)
	}
	for i, r := range rs {
		torn, err := r.Torn(keys)
		if err != nil || len(torn) != 1 || torn[0].Task != "lost" || !torn[0].Lost || torn[0].State != "ready" {
			t.Fatalf("clone %d: %+v %v, want only the lost task", i, torn, err)
		}
	}
	if torn, err := rs[1].Torn(keysOf(w)); err != nil || len(torn) != 1 || torn[0].Repair != "" || !strings.HasPrefix(torn[0].State, "unreadable") {
		t.Fatalf("a head no key vouches for: %+v %v, want it named with no repair", torn, err)
	}
	torn, _ := rs[1].Torn(keys)
	runRepair(t, torn[0])
	for i, r := range rs {
		if _, err := r.Sync(); err != nil {
			t.Fatalf("clone %d after the repair: %v", i, err)
		}
		if torn, err := r.Torn(keys); err != nil || len(torn) != 0 {
			t.Fatalf("clone %d after the repair: %v %v", i, torn, err)
		}
	}
	if _, err := rs[1].Claim(w, "lost", 300, 200, keys); err != nil {
		t.Fatalf("claim after the repair: %v", err)
	}
	// Run once the task has moved on, the command is refused.
	before := remoteRefs(t, rs[1])
	if out, err := exec.Command("sh", "-c", torn[0].Repair).CombinedOutput(); err == nil {
		t.Fatalf("a stale repair was accepted: %s", out)
	}
	if got := remoteRefs(t, rs[1]); !maps.Equal(got, before) {
		t.Fatalf("a stale repair moved %v to %v", before, got)
	}
}

// The other two places the push can tear: the claim landed and the head did
// not, or the head landed and the claim did not. Each is found and repaired
// to the newest marker; only the second hides the task.
func TestTornFindsAClaimOrAHeadThatLandedAlone(t *testing.T) {
	for _, landed := range []string{ClaimPrefix, HeadPrefix} {
		_, rs := clones(t, 2)
		planner, w := newSigner("planner"), newSigner("w1")
		keys := keysOf(planner, w)
		if err := rs[0].MakeReady(keys, planner, "t1", "o1", 5, 100); err != nil {
			t.Fatal(err)
		}
		ready := rs[0].resolve(ReadyPrefix + "t1")
		m, err := rs[0].marker(w, ready, Lease{Task: "t1", Holder: "w1", Epoch: 1, Expires: 400, State: "claimed"}, 101)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := rs[0].net("push", "origin", ":"+ReadyPrefix+"t1", m+":"+landed+"t1"); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		if _, err := rs[1].Sync(); err != nil {
			t.Fatal(err)
		}
		torn, err := rs[1].Torn(keys)
		if err != nil || len(torn) != 1 || torn[0].State != "claimed" || torn[0].Lost != (landed == HeadPrefix) {
			t.Fatalf("%s landed alone: %+v %v", landed, torn, err)
		}
		runRepair(t, torn[0])
		got := remoteRefs(t, rs[1])
		if got[ClaimPrefix+"t1"] != m || got[HeadPrefix+"t1"] != m {
			t.Fatalf("%s landed alone, repaired to %v, want both at %s", landed, got, m)
		}
	}
}

func runRepair(t *testing.T, torn Torn) {
	t.Helper()
	if out, err := exec.Command("sh", "-c", torn.Repair).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", torn.Repair, err, out)
	}
}
