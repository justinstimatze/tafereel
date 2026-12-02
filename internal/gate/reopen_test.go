package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A re-check of a Done task by an agent that did not verify it may reopen
// it with a reason: Done no longer counts, the reason is kept, the miss is
// charged to the verifier in stats, and verify refuses again until evidence
// of the fix is recorded after the reopen. Only a Done task is reopened,
// never by its own verifier. The audit sample draws Done tasks the auditor
// never verified or held, the same ones for the same seed.
func TestAFailedRecheckReopensADoneTaskAndCountsAgainstItsVerifier(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, ak, _ := ed25519.GenerateKey(rand.Reader)
	person := kernel.Signer{Agent: "justin", Key: pk}
	w := kernel.Signer{Agent: "w1@justin", Key: wk}
	a := kernel.Signer{Agent: "audit@justin", Key: ak}
	root := pk.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			w.Agent: {Key: sshsig.AuthorizedKey(wk.Public().(ed25519.PublicKey)), Roles: []string{kernel.RolePlanner, kernel.RoleWorker, kernel.RoleVerifier}},
			a.Agent: {Key: sshsig.AuthorizedKey(ak.Public().(ed25519.PublicKey)), Roles: []string{kernel.RoleAuditor}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	read := func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }
	clock := time.Now().Unix()
	g := Gate{Repo: r, Auth: pol, Store: store, Read: read, Now: func() int64 { clock++; return clock }}
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	reopen := func(by kernel.Signer, task, why string) error {
		_, err := g.Append(by, kernel.Event{Kind: kernel.KindReopen, Task: task, Text: why})
		return err
	}
	verify := func(task string) error {
		t.Helper()
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
		_, err := g.Verify(w, task, clock+1, false)
		return err
	}
	start := clock
	for _, task := range []string{"t1", "t2", "t3"} {
		must(g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · fact:seen"}}))
		must(nil, g.Ready(w, task, "", 1, clock))
		must(r.Claim(w, task, 3600, time.Now().Unix(), pol))
		must(g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: task, Text: "checked", Ref: "run:first"}))
	}
	must(nil, verify("t1"))
	must(nil, verify("t2"))

	if err := reopen(a, "t3", "short"); err == nil || !strings.Contains(err.Error(), "not Done") {
		t.Fatalf("reopened a task that is not Done: %v", err)
	}
	if err := reopen(w, "t1", "short"); err == nil || !strings.Contains(err.Error(), "verified t1 itself") {
		t.Fatalf("a verifier reopened its own verdict: %v", err)
	}
	if err := reopen(a, "t1", ""); err == nil {
		t.Fatal("reopened with no reason")
	}
	if _, err := g.Append(a, kernel.Event{Kind: kernel.KindReopen, Task: "t1", Text: "short", Of: "someone@else"}); err == nil || !strings.Contains(err.Error(), "not someone@else") {
		t.Fatalf("a reopen charged a verifier who did not verify: %v", err)
	}
	if err := reopen(a, "t1", "the page still 500s for a guest"); err != nil {
		t.Fatalf("reopen by an auditor: %v", err)
	}
	st, err := read()
	if err != nil {
		t.Fatal(err)
	}
	t1 := st.Tasks["t1"]
	if t1.Done != nil || !strings.Contains(t1.NotDone, "the page still 500s for a guest") || st.Tasks["t2"].Done == nil {
		t.Fatalf("after the reopen t1 done=%v not_done=%q; t2 done=%v", t1.Done, t1.NotDone, st.Tasks["t2"].Done)
	}

	must(nil, g.Ready(w, "t1", "", 1, clock))
	must(r.Claim(w, "t1", 3600, time.Now().Unix(), pol))
	if err := verify("t1"); err == nil || !strings.Contains(err.Error(), "reopened by audit@justin") {
		t.Fatalf("verified a reopened task with only evidence from before: %v", err)
	}
	must(g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "guest page loads", Ref: "run:fixed"}))
	if err := verify("t1"); err != nil {
		t.Fatalf("refused after the fix was evidenced: %v", err)
	}

	st, err = read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t1"].Done == nil {
		t.Fatal("t1 is not Done after the fix was verified")
	}
	if s := view.StatsOf(st, nil, start, ""); s.Reopened[w.Agent] != 1 || len(s.Reopened) != 1 {
		t.Fatalf("stats did not charge the verifier, or lost it on re-verify: %v", s.Reopened)
	}
	if s := view.StatsOf(st, nil, clock+5, ""); len(s.Reopened) != 0 {
		t.Fatalf("stats counted a reopen from before -since: %v", s.Reopened)
	}

	// The sample: t1 was reopened by the auditor but Done again; t2 Done.
	// The auditor held neither, so both are in its pool; w verified both.
	fences, err := r.Fences(pol)
	if err != nil {
		t.Fatal(err)
	}
	until := clock + 10
	all := view.AuditSample(st, fences, start, until, 5, "week-1", a.Agent)
	if !slices.Equal(sorted(all), []string{"t1", "t2"}) {
		t.Fatalf("sample for the auditor: %v", all)
	}
	if again := view.AuditSample(st, fences, start, until, 5, "week-1", a.Agent); !slices.Equal(all, again) {
		t.Fatalf("same seed, different draw: %v then %v", all, again)
	}
	if one := view.AuditSample(st, fences, start, until, 1, "week-1", a.Agent); len(one) != 1 || one[0] != all[0] {
		t.Fatalf("a sample of one is not the first of the draw: %v of %v", one, all)
	}
	if mine := view.AuditSample(st, fences, start, until, 5, "week-1", w.Agent); len(mine) != 0 {
		t.Fatalf("the verifier drew its own work: %v", mine)
	}
	if byVerdict := view.AuditSample(st, nil, start, until, 5, "week-1", w.Agent); len(byVerdict) != 0 {
		t.Fatalf("the verifier drew work it verified, lease history aside: %v", byVerdict)
	}
	if early := view.AuditSample(st, fences, start, start, 5, "week-1", a.Agent); len(early) != 0 {
		t.Fatalf("drew tasks Done after the period ended: %v", early)
	}
	firsts := map[string]bool{}
	for i := range 20 {
		seed := fmt.Sprintf("week-%d", i)
		want := []string{"t1", "t2"}
		h := func(id string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(seed+"\x00"+id))) }
		if h("t2") < h("t1") {
			want = []string{"t2", "t1"}
		}
		if got := view.AuditSample(st, fences, start, until, 5, seed, a.Agent); !slices.Equal(got, want) {
			t.Fatalf("seed %s drew %v, want the hash order %v", seed, got, want)
		}
		firsts[want[0]] = true
	}
	if len(firsts) != 2 {
		t.Fatal("twenty seeds never changed which task comes first; the draw does not depend on the seed")
	}
	if late := view.AuditSample(st, fences, until, until+10, 5, "week-1", a.Agent); len(late) != 0 {
		t.Fatalf("drew tasks Done outside the period: %v", late)
	}
}

func sorted(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }
