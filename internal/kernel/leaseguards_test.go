package kernel

import (
	"strings"
	"testing"
)

// Each task holds one forged lease move that a single check on the read
// catches: the others it might trip are kept true, so removing that one
// check lets the move into the lease history. Each is dropped and named, and
// the honest history around it stands.
func TestEachForgedLeaseMoveIsDroppedByItsOwnCheck(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}, "w2@justin": {RoleWorker}, "w3@justin": {RoleWorker}})
	p, r, A := f.policy(t), f.r, f.agents
	// w3's delegation ends at 150: it claims before, renews after.
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	d := doc.Agents["w3@justin"]
	d.Expires = 150
	doc.Agents["w3@justin"] = d
	if _, err := r.WritePolicy(f.people["justin"], doc, f.roots, 12); err != nil {
		t.Fatal(err)
	}
	p = f.policy(t)
	tasks := []string{"renew", "release", "task", "revoked", "queued", "reuse"}
	for _, task := range tasks {
		mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: task, Sections: map[string]string{"spec": "s"}}, 100)
		if task == "queued" {
			continue
		}
		if err := r.MakeReady(p, A["plan@justin"], task, "", 0, 101); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(task string) Lease {
		t.Helper()
		by := A["w@justin"]
		if task == "revoked" {
			by = A["w3@justin"]
		}
		l, err := r.Claim(by, task, 600, 102, p)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	// renew: w2, a worker, renews w's lease as its own.
	l := claim("renew")
	forge(t, r, A["w2@justin"], l.OID, Lease{Task: "renew", State: "claimed", Holder: "w2@justin", Epoch: 1, Expires: 5000}, 103,
		map[string]string{ClaimPrefix + "renew": "marker"})
	// release: w2 releases w's lease.
	l = claim("release")
	forge(t, r, A["w2@justin"], l.OID, Lease{Task: "release", State: "ready", EndedBy: "release", Epoch: 1}, 103,
		map[string]string{ClaimPrefix + "release": "", ReadyPrefix + "release": "marker"})
	// task: w claims this task with a marker that names another; forge
	// would move the named task's head, so move this one's by hand.
	m, err := r.marker(A["w@justin"], r.resolve(ReadyPrefix+"task"), Lease{Task: "renew", State: "claimed", Holder: "w@justin", Epoch: 1, Expires: 900}, 102)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]string{{"update-ref", "-d", ReadyPrefix + "task"}, {"update-ref", ClaimPrefix + "task", m}, {"update-ref", HeadPrefix + "task", m}} {
		if _, err := r.git("", c...); err != nil {
			t.Fatal(err)
		}
	}
	// revoked: w3 holds the lease and renews it after its delegation ended.
	l = claim("revoked")
	// queued: the planner queues a fresh task at epoch 5.
	forge(t, r, A["plan@justin"], r.headOf("queued"), Lease{Task: "queued", State: "ready", Epoch: 5}, 101,
		map[string]string{ReadyPrefix + "queued": "marker"})
	// reuse: w's epoch 1 is released; a reissued ready marker at epoch 0 is
	// dropped, and w2's claim after it would hold epoch 1 again.
	l = claim("reuse")
	if err := r.Release(A["w@justin"], "reuse", "done for now", 103, p); err != nil {
		t.Fatal(err)
	}
	bad := forge(t, r, A["plan@justin"], r.resolve(ReadyPrefix+"reuse"), Lease{Task: "reuse", State: "ready", Epoch: 0}, 104,
		map[string]string{ReadyPrefix + "reuse": "marker"})
	forge(t, r, A["w2@justin"], bad, Lease{Task: "reuse", State: "claimed", Holder: "w2@justin", Epoch: 1, Expires: 900}, 105,
		map[string]string{ReadyPrefix + "reuse": "", ClaimPrefix + "reuse": "marker"})

	revoked := r.resolve(ClaimPrefix + "revoked")
	forge(t, r, A["w3@justin"], revoked, Lease{Task: "revoked", State: "claimed", Holder: "w3@justin", Epoch: 1, Expires: 5000}, 160,
		map[string]string{ClaimPrefix + "revoked": "marker"})

	fences, err := r.Fences(p)
	if err != nil {
		t.Fatal(err)
	}
	for task, holder := range map[string]string{"renew": "w@justin", "release": "w@justin", "revoked": "w3@justin"} {
		if h := fences[task][1]; h.Holder != holder || h.End != 0 {
			t.Errorf("%s: the holder's lease after the forged move: %+v", task, fences[task])
		}
	}
	if len(fences["task"]) != 0 || len(fences["queued"]) != 0 || fences["reuse"][1].Holder != "w@justin" || fences["reuse"][2].Holder != "" {
		t.Errorf("lease history kept a forged move: task %+v, queued %+v, reuse %+v", fences["task"], fences["queued"], fences["reuse"])
	}
	st, _, err := NewReader(r, p).Read()
	if err != nil {
		t.Fatal(err)
	}
	for task, want := range map[string][]string{
		"renew":   {"a renewal by w2@justin of a lease it does not hold"},
		"release": {"a release by w2@justin of w@justin's lease"},
		"task":    {`names task "renew"`},
		"revoked": {"a renewal by w3@justin of a lease it does not hold"},
		"queued":  {"queued at epoch 5 where the last lease was 0"},
		"reuse":   {"a reissued ready marker by plan@justin", "a claim at epoch 1 after a ready marker at 0, with epoch 1 already held"},
	} {
		got := droppedFor(st, task)
		joined := strings.Join(got, "\n")
		for _, w := range want {
			if !strings.Contains(joined, w) {
				t.Errorf("%s: dropped %q, want %q named", task, joined, w)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: %d markers dropped, want %d: %q", task, len(got), len(want), joined)
		}
	}
}
