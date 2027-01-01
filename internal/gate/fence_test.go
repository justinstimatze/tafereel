package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// A task's work changes only under its live lease. A worker patches,
// cites evidence, hands off or moves status only while it holds the task,
// and its write carries that lease's epoch even when it sent none; a write
// fenced by an ended lease is refused, and a holder whose lease ran out
// is told to renew it. While one agent holds a task, nobody
// else, planner included, changes its work. Comments and fields stay free,
// and a planner writes freely on a task nobody holds.
func TestATasksWorkChangesOnlyUnderItsLiveLease(t *testing.T) {
	g, signers, clock := fenceGate(t)
	w, w2, p := signers["w@casey"], signers["w2@casey"], signers["p@casey"]
	write := func(s kernel.Signer, e kernel.Event) (Written, error) {
		e.Task = "t1"
		return g.Append(s, e)
	}
	patch := func(text string) kernel.Event {
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		return kernel.Event{Kind: kernel.KindPatch, Section: "spec", Base: st.Tasks["t1"].Sections["spec"].Current.ID, Text: text}
	}
	if _, err := g.Append(p, file("t1", "")); err != nil {
		t.Fatal(err)
	}

	// Nobody holds t1.
	if _, err := write(w, patch("a worker's edit")); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("a worker patched a task it does not hold: %v", err)
	}
	if _, err := write(w, kernel.Event{Kind: kernel.KindComment, Text: "is this still wanted?"}); err != nil {
		t.Fatalf("a worker's comment before claiming: %v", err)
	}
	if _, err := write(w, kernel.Event{Kind: kernel.KindFields, Set: map[string]string{"priority": "high"}}); err != nil {
		t.Fatalf("a worker's fields before claiming: %v", err)
	}
	if _, err := write(p, patch("the planner's edit")); err != nil {
		t.Fatalf("a planner patching a task nobody holds: %v", err)
	}

	// w holds t1.
	if err := g.Ready(p, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	l, err := g.Claim(w, "t1", 600, 20)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := write(w, kernel.Event{Kind: kernel.KindEvidence, Text: "ran it"}); err != nil || got.Fence != l.Epoch {
		t.Fatalf("the holder's unfenced evidence: fence %d, want %d: %v", got.Fence, l.Epoch, err)
	}
	if _, err := write(w, kernel.Event{Kind: kernel.KindEvidence, Text: "ran it again", Fence: l.Epoch + 5}); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("a write fenced by an epoch that is not the live one: %v", err)
	}
	if _, err := write(p, patch("under the holder's feet")); !errors.Is(err, kernel.ErrNotHolder) {
		t.Fatalf("a planner patched a task another agent holds: %v", err)
	}
	if _, err := write(w2, kernel.Event{Kind: kernel.KindHandoff, Text: "not mine"}); !errors.Is(err, kernel.ErrNotHolder) {
		t.Fatalf("a handoff on a task another agent holds: %v", err)
	}
	if _, err := write(p, kernel.Event{Kind: kernel.KindComment, Text: "fyi the spec moved"}); err != nil {
		t.Fatalf("a planner's comment on a held task: %v", err)
	}

	// w's lease ran out.
	*clock = l.Expires + 1
	// Its lease ran out but nobody reaped it: the holder is told to renew,
	// a call its menu still offers, not to claim.
	_, err = write(w, kernel.Event{Kind: kernel.KindHandoff, Text: "late", Fence: l.Epoch})
	if !errors.Is(err, kernel.ErrLeaseRanOut) || !strings.Contains(Next(err, func(v string) string { return v }), "renew") {
		t.Fatalf("the holder's write after its lease ran out: %v", err)
	}
	stale := patch("fenced by the ended lease")
	stale.Fence = l.Epoch
	if _, err := write(p, stale); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("a planner's write fenced by an ended lease: %v", err)
	}
	if _, err := write(p, patch("after the lease")); err != nil {
		t.Fatalf("a planner patching a task whose lease ended: %v", err)
	}
}

// fenceGate is a gate over a fresh workspace whose policy has two workers
// and a planner, and the clock its checks read.
func fenceGate(t *testing.T) (Gate, map[string]kernel.Signer, *int64) {
	return fenceGateOn(t, "")
}

// fenceGateOn is fenceGate on a clone whose store is the remote at remote,
// or local-only when remote is "".
func fenceGateOn(t *testing.T, remote string) (Gate, map[string]kernel.Signer, *int64) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	r.Remote = remote
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	root := pk.Public().(ed25519.PublicKey)
	agents := map[string]kernel.Delegation{}
	signers := map[string]kernel.Signer{}
	for name, role := range map[string]string{"w@casey": kernel.RoleWorker, "w2@casey": kernel.RoleWorker, "p@casey": kernel.RolePlanner} {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		agents[name] = kernel.Delegation{Key: sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)), Roles: []string{role}}
		signers[name] = kernel.Signer{Agent: name, Key: k}
	}
	_, mk, _ := ed25519.GenerateKey(rand.Reader)
	agents["me@casey"] = kernel.Delegation{Key: sshsig.AuthorizedKey(mk.Public().(ed25519.PublicKey)), Personal: true}
	signers["me@casey"] = kernel.Signer{Agent: "me@casey", Key: mk}
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": sshsig.AuthorizedKey(root)}, Agents: agents}
	if _, err := r.WritePolicy(kernel.Signer{Agent: "casey", Key: pk}, doc, []ed25519.PublicKey{root}, 1); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	clock := new(int64)
	*clock = 50
	g := Gate{Repo: r, Auth: pol, Now: func() int64 { return *clock }, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	return g, signers, clock
}

// Proof often arrives after the work is handed back: a walk once it
// merged, a check on the deploy. The agent that held the task last may
// still cite evidence on it with no lease, and it lands; nobody else may,
// and the last holder still changes nothing else without claiming.
func TestTheLastHolderCitesEvidenceAfterReleasing(t *testing.T) {
	g, signers, _ := fenceGate(t)
	w, w2, p := signers["w@casey"], signers["w2@casey"], signers["p@casey"]
	if _, err := g.Append(p, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	ev := func(s kernel.Signer, text string) error {
		_, err := g.Append(s, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: text})
		return err
	}
	if err := ev(w, "before ever holding it"); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("evidence from an agent that never held the task: %v", err)
	}
	if err := g.Ready(p, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w, "t1", 600, 20); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w, "t1", "merged; walk pending", 30); err != nil {
		t.Fatal(err)
	}
	if err := ev(w, "walked it on preview"); err != nil {
		t.Fatalf("the last holder's evidence after release: %v", err)
	}
	if err := ev(w2, "not mine to prove"); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("evidence from another worker on a released task: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if ev := st.Tasks["t1"].Evidence; len(ev) != 1 || ev[0].Text != "walked it on preview" {
		t.Fatalf("evidence landed: %+v, orphans %+v", ev, st.Orphans)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindHandoff, Task: "t1", Text: "one more thing"}); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("the last holder's handoff after release: %v", err)
	}
	// w2 takes it next: now w2 is the last holder, and w is not.
	if _, err := g.Claim(w2, "t1", 600, 40); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w2, "t1", "fixed the follow-up", 50); err != nil {
		t.Fatal(err)
	}
	if err := ev(w, "an earlier holder's proof"); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("evidence from an earlier holder: %v", err)
	}
	if err := ev(w2, "walked the follow-up"); err != nil {
		t.Fatalf("the new last holder's evidence: %v", err)
	}
}

// Evidence often comes after the lease does: the lease ran out while the
// check ran, and nobody reaped it. The holder is still the task's last
// holder, so its evidence lands, fenced or not, as it would after a
// release; its patch is still refused and told to renew, and nobody
// else's evidence lands.
func TestTheLastHolderAddsEvidenceAfterItsLeaseRanOut(t *testing.T) {
	g, signers, clock := fenceGate(t)
	w, w2, p := signers["w@casey"], signers["w2@casey"], signers["p@casey"]
	if _, err := g.Append(p, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(p, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	l, err := g.Claim(w, "t1", 600, 20)
	if err != nil {
		t.Fatal(err)
	}
	*clock = l.Expires + 3600
	for _, fence := range []int{l.Epoch, 0} {
		if _, err := g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "checked it", Fence: fence}); err != nil {
			t.Fatalf("the holder's evidence (fence %d) after its lease ran out: %v", fence, err)
		}
	}
	if _, err := g.Append(w2, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "not mine"}); !errors.Is(err, kernel.ErrNotClaimed) {
		t.Fatalf("another worker's evidence on an expired lease: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	spec := st.Tasks["t1"].Sections["spec"].Current.ID
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "spec", Base: spec, Text: "late edit", Fence: l.Epoch}); !errors.Is(err, kernel.ErrLeaseRanOut) {
		t.Fatalf("the holder's patch after its lease ran out: %v", err)
	}
	if ev := st.Tasks["t1"].Evidence; len(ev) != 2 {
		t.Fatalf("evidence landed: %+v, fenced %+v", ev, st.Tasks["t1"].Fenced)
	}
}

// A worker releasing a task its claim moved into work gets no error, and
// the task goes back to where it was: the undo is written under the lease,
// before the lease is handed back, since a worker writes no status after.
func TestAWorkersReleaseUndoesItsClaimsMoveWithoutAnError(t *testing.T) {
	g, signers, clock := fenceGate(t)
	*clock = 20
	w, p := signers["w@casey"], signers["p@casey"]
	if _, err := g.Append(p, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(p, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	l, err := g.Claim(w, "t1", 600, 20)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := g.Claimed(w, l, 20)
	if err != nil || moved == "" {
		t.Fatalf("the claim moved it to %q: %v", moved, err)
	}
	*clock = 30
	if err := g.Release(w, "t1", "not mine after all", 30); err != nil {
		t.Fatalf("release: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if tk := st.Tasks["t1"]; tk.Status == moved || len(st.Orphans) != 0 {
		t.Fatalf("status %q after release (claim moved it to %q), orphans %+v", tk.Status, moved, st.Orphans)
	}
	if err := g.Release(w, "t1", "again", 40); err == nil {
		t.Fatal("a second release of a task not held succeeded")
	}
}

// A worker that finishes the work, every done-when line ticked and cited,
// and releases it leaves the task where the claim moved it: the work waits
// for a check, and going back to an open status would offer it to be built
// again.
func TestAReleaseOfFinishedWorkKeepsItsStatus(t *testing.T) {
	g, signers, clock := fenceGate(t)
	*clock = 20
	w, p := signers["w@casey"], signers["p@casey"]
	if _, err := g.Append(p, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(p, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	l, err := g.Claim(w, "t1", 600, 20)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := g.Claimed(w, l, 20)
	if err != nil || moved == "" {
		t.Fatalf("the claim moved it to %q: %v", moved, err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	base := st.Tasks["t1"].Sections["done-when"].Current.ID
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: base, Text: "- [x] it works · run:ci-1", Fence: l.Epoch}); err != nil {
		t.Fatal(err)
	}
	*clock = 30
	if err := g.Release(w, "t1", "done; ready for a check", 30); err != nil {
		t.Fatalf("release: %v", err)
	}
	if st, err = g.Read(); err != nil {
		t.Fatal(err)
	}
	if tk := st.Tasks["t1"]; tk.Status != moved {
		t.Fatalf("status %q after releasing finished work, want %q where the claim moved it", tk.Status, moved)
	}
}

// A write the fold would drop for want of a role is refused when it is
// made, naming the roles that may, never written to vanish: a worker
// resolves no contest, while it may file what it finds.
func TestAWriteNoRoleAllowsIsRefusedNotDroppedLater(t *testing.T) {
	g, signers, _ := fenceGate(t)
	if _, err := g.Append(signers["w@casey"], kernel.Event{Kind: kernel.KindResolve, Task: "t9", Section: "spec", Winner: "x"}); !errors.Is(err, kernel.ErrRole) || !strings.Contains(err.Error(), "judge") {
		t.Fatalf("a worker's resolve: %v", err)
	}
	if _, err := g.Append(signers["w@casey"], file("t9", "")); err != nil {
		t.Fatalf("a worker's filing: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t9"] == nil || len(st.Orphans) != 0 {
		t.Fatalf("task %v, orphans %+v", st.Tasks["t9"], st.Orphans)
	}
}

// An agent's filing that says nearly what an open task says is refused,
// naming that task, while it is still only a question: here a duplicate
// of a ticket filed minutes earlier. Filed again naming that
// task as related, it goes through. A closed task, a title sharing only a
// few words, and the import's batch (which brings what Linear already
// holds, duplicates included) are never stopped.
func TestAFilingLikeAnOpenTaskIsRefusedUntilItNamesItRelated(t *testing.T) {
	g, signers, _ := fenceGate(t)
	w, p := signers["w@casey"], signers["p@casey"]
	spec := func(title string) map[string]string {
		return map[string]string{"spec": title + "\n\nmore", "done-when": "- [ ] x"}
	}
	ticket := "The nightly publish checks the exported tree in a job with no push key, and only a separate job holding the key pushes"
	mine := "The public snapshot publish runs the exported-tree check in a job that does not hold the nightly push key"
	if _, err := g.Append(p, kernel.Event{Kind: kernel.KindFile, Task: "lin-101", Sections: spec(ticket)}); err != nil {
		t.Fatal(err)
	}
	_, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "publish-check", Sections: spec(mine)})
	if !errors.Is(err, kernel.ErrBadFiling) || !strings.Contains(err.Error(), "lin-101") || !strings.Contains(err.Error(), "related") {
		t.Fatalf("a duplicate filing: %v", err)
	}
	related := spec(mine)
	related["related"] = "lin-101"
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "publish-check", Sections: related}); err != nil {
		t.Fatalf("filed again naming it related: %v", err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "short", Sections: spec("The publish job key")}); err != nil {
		t.Fatalf("a title sharing three words: %v", err)
	}
	for _, id := range []string{"lin-101", "publish-check"} {
		if err := g.Repo.Close(p, id, "wontdo", "moved", g.Auth, 60); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "publish-check-2", Sections: spec(mine)}); err != nil {
		t.Fatalf("like a closed task only, it was refused: %v", err)
	}
	if _, _, err := g.AppendBatch(p, []kernel.Event{{V: 1, Kind: kernel.KindFile, Task: "lin-dup", Sections: spec(ticket)}}, 70); err != nil {
		t.Fatalf("the import's batch: %v", err)
	}
}

// A holder whose lease ran out and was never reaped hands the task back
// with one release, its claim's status move undone, without renewing a dead
// lease first. Once someone reaped it, the release is refused.
func TestAReleaseOnTheHoldersOwnLapsedLeaseHandsTheTaskBack(t *testing.T) {
	g, signers, clock := fenceGate(t)
	*clock = 20
	w, w2, p := signers["w@casey"], signers["w2@casey"], signers["p@casey"]
	for _, id := range []string{"t1", "t2", "t3"} {
		if _, err := g.Append(p, file(id, "")); err != nil {
			t.Fatal(err)
		}
		if err := g.Ready(p, id, "", 0, 10); err != nil {
			t.Fatal(err)
		}
	}
	l, err := g.Claim(w, "t1", 600, 20)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := g.Claimed(w, l, 20)
	if err != nil || moved == "" {
		t.Fatalf("the claim moved it to %q: %v", moved, err)
	}
	*clock = l.Expires + 3600
	if err := g.Release(w, "t1", "could not reach the store while it ran out", *clock); err != nil {
		t.Fatalf("release on the holder's own lapsed lease: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if tk := st.Tasks["t1"]; tk.Status == moved || len(tk.Handoffs) != 1 {
		t.Fatalf("status %q (claim moved it to %q), handoffs %+v", tk.Status, moved, tk.Handoffs)
	}
	if lease, err := g.Repo.LeaseOf("t1", g.Auth); err != nil || lease == nil || lease.State != "ready" {
		t.Fatalf("t1 after the release: %+v, %v", lease, err)
	}
	if got, err := g.Append(w, kernel.Event{Kind: kernel.KindComment, Task: "t1", Text: "for the next holder"}); err != nil || len(got.Missed) != 0 {
		t.Fatalf("its own lapsed release reported as missed: %+v, %v", got.Missed, err)
	}

	// A claim that moved no status: the renew alone is the agent's own news.
	l3, err := g.Claim(w, "t3", 600, *clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Missed("t3"); err != nil { // the agent reads it
		t.Fatal(err)
	}
	*clock = l3.Expires + 1
	if err := g.Release(w, "t3", "ran out with no status moved", *clock); err != nil {
		t.Fatalf("release on a lapsed lease with no status move: %v", err)
	}
	if got, err := g.Append(w, kernel.Event{Kind: kernel.KindComment, Task: "t3", Text: "for the next holder"}); err != nil || len(got.Missed) != 0 {
		t.Fatalf("its own lapsed release with no status move reported as missed: %+v, %v", got.Missed, err)
	}

	l2, err := g.Claim(w, "t2", 600, *clock)
	if err != nil {
		t.Fatal(err)
	}
	*clock = l2.Expires + 1
	if err := g.Repo.Reap(w2, "t2", *clock, g.Auth); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w, "t2", "too late", *clock); err == nil {
		t.Fatal("a release after another agent reaped the lease succeeded")
	}
}

// A holder's leased write on its own task extends a lease with less than
// half its length left, by that length, so an agent that keeps working
// keeps its task without a renew call. A write with more than half left
// moves nothing, a handoff never renews (its release moves the lease), and
// a write on another task never renews this one. A lease that lapsed and
// was reaped is not brought back by its old holder's write.
func TestAHoldersWriteOnItsTaskExtendsALeaseThatIsPastHalfItsLength(t *testing.T) {
	g, signers, clock := fenceGate(t)
	w, w2, p := signers["w@casey"], signers["w2@casey"], signers["p@casey"]
	for _, task := range []string{"t1", "t2"} {
		if _, err := g.Append(p, file(task, "")); err != nil {
			t.Fatal(err)
		}
		if err := g.Ready(p, task, "", 0, 10); err != nil {
			t.Fatal(err)
		}
	}
	expires := func(task string) int64 {
		l, err := g.Repo.LeaseOf(task, g.Auth)
		if err != nil || l == nil {
			t.Fatalf("lease of %s: %v", task, err)
		}
		return l.Expires
	}
	evidence := func(s kernel.Signer, task, text string) error {
		_, err := g.Append(s, kernel.Event{Kind: kernel.KindEvidence, Task: task, Text: text})
		return err
	}
	*clock = 100
	if _, err := g.Claim(w, "t1", 600, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w2, "t2", 600, 100); err != nil {
		t.Fatal(err)
	}
	*clock = 300 // 400 s of 600 left
	if err := evidence(w, "t1", "early"); err != nil || expires("t1") != 700 {
		t.Fatalf("a write with more than half the lease left moved it to %d: %v", expires("t1"), err)
	}
	*clock = 500 // 200 s left
	if err := evidence(w2, "t2", "on another task"); err != nil || expires("t1") != 700 || expires("t2") != 1100 {
		t.Fatalf("a write on t2 moved t1's lease to %d (t2's to %d): %v", expires("t1"), expires("t2"), err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindHandoff, Task: "t1", Text: "a note"}); err != nil || expires("t1") != 700 {
		t.Fatalf("a handoff moved the lease to %d: %v", expires("t1"), err)
	}
	if err := evidence(w, "t1", "late"); err != nil || expires("t1") != 1100 {
		t.Fatalf("a write with under half the lease left: expires %d, want 1100: %v", expires("t1"), err)
	}
	// t2's lease lapses and is reaped; w2's late write does not revive it.
	*clock = 1200
	if err := g.Repo.Reap(w, "t2", *clock, g.Auth); err != nil {
		t.Fatal(err)
	}
	evidence(w2, "t2", "after the reap")
	if l, _ := g.Repo.LeaseOf("t2", g.Auth); l == nil || l.State == "claimed" {
		t.Fatalf("a reaped lease came back: %+v", l)
	}
}

// A host sometimes refuses a release's push past the push's own backoff
// (an Internal Server Error that outlasts it). The gate waits and retries
// that release once, handing the task back under the handoff it already
// wrote, so the note is not written twice.
func TestAReleaseTheHostRefusedIsRetriedWithoutASecondHandoff(t *testing.T) {
	old := releaseRetry
	releaseRetry = 0
	t.Cleanup(func() { releaseRetry = old })
	remote := t.TempDir() + "/r.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	g, signers, clock := fenceGateOn(t, remote)
	w, p := signers["w@casey"], signers["p@casey"]
	if _, err := g.Append(p, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(p, "t1", "", 0, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w, "t1", 600, 70); err != nil {
		t.Fatal(err)
	}
	// The host declines the next push once, as a hook it runs for its own
	// reasons; a declined hook is neither a lost race nor one the push's
	// own backoff retries.
	marker := t.TempDir() + "/declined"
	hook := remote + "/hooks/pre-receive"
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n[ -e "+marker+" ] && exit 0\ntouch "+marker+"\necho 'declined: try again later' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	*clock = 100
	if err := g.Release(w, "t1", "done: what is left is nothing", 100); err != nil {
		t.Fatalf("a release the host refused once: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the host never refused a push: the test proved nothing")
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(st.Tasks["t1"].Handoffs); n != 1 {
		t.Fatalf("%d handoffs after the retried release, want 1", n)
	}
	if l, err := g.Repo.LeaseOf("t1", g.Auth); err != nil || l == nil || l.State == "claimed" {
		t.Fatalf("the task was not handed back: %+v %v", l, err)
	}

	// Anything else is not retried: w no longer holds t1, and the refusal
	// comes at once.
	releaseRetry = 2 * time.Second
	start := time.Now()
	if err := g.Release(w, "t1", "done: what is left is nothing", 110); err == nil || errors.Is(err, kernel.ErrPushFailed) {
		t.Fatalf("releasing a task w no longer holds: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("a refusal that is no host failure waited %v for a retry", d)
	}
}
