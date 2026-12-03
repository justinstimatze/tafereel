package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// A person's objective ranks order next ahead of task priority: rank 1's
// ready tasks before rank 2's, any ranked objective's before an unranked
// one's, and priority, then age, inside an objective; an agent's own
// delegated work still comes first. Moving focus is one objective write,
// which next reads on its following call; a negative rank is refused.
func TestNextTakesTheFocusedObjectivesTasksAheadOfHigherPriorityElsewhere(t *testing.T) {
	for _, slim := range []bool{false, true} { // the CLI's reader, and the MCP server's
		t.Run(fmt.Sprintf("slim=%v", slim), func(t *testing.T) { focusOrder(t, slim) })
	}
}

func focusOrder(t *testing.T, slim bool) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, jk, _ := ed25519.GenerateKey(rand.Reader)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	root := jk.Public().(ed25519.PublicKey)
	roots := []ed25519.PublicKey{root}
	pub := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			"p@justin":  {Key: pub(pk), Roles: []string{kernel.RolePlanner}},
			"w1@justin": {Key: pub(wk), Roles: []string{kernel.RoleWorker}},
		}}
	justin := kernel.Signer{Agent: "justin", Key: jk}
	if _, err := r.WritePolicy(justin, doc, roots, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	rd.Slim = slim
	day := int64(20789 * 86400) // 2026-12-02
	now := day
	g := Gate{Repo: r, Auth: pol, Now: func() int64 { return now },
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	p, w1 := kernel.Signer{Agent: "p@justin", Key: pk}, kernel.Signer{Agent: "w1@justin", Key: wk}
	rank := func(id string, n int) {
		t.Helper()
		if _, err := r.WriteObjective(justin, id, kernel.Objective{V: 1, Title: id, Rank: n}, pol, now); err != nil {
			t.Fatal(err)
		}
	}
	rank("launch", 1)
	rank("support", 2)
	rank("side", 0)
	ready := []struct {
		id, obj string
		prio    int
	}{
		{"launch-old", "launch", 4}, {"loose", "", 4}, {"side", "side", 4},
		{"support-low", "support", 1}, {"support-urgent", "support", 3}, {"mine", "side", 0}, {"launch-new", "launch", 1},
	}
	for i, q := range ready {
		now = day + int64(10*i)
		if _, err := g.Append(p, file(q.id, q.obj)); err != nil {
			t.Fatal(err)
		}
		if err := g.Ready(p, q.id, q.obj, q.prio, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Append(p, kernel.Event{Kind: kernel.KindFields, Task: "mine", Set: map[string]string{"delegate": "w1@justin"}}); err != nil {
		t.Fatal(err)
	}
	var got []string
	take := func() string {
		t.Helper()
		now += 10
		l, err := g.Next(w1, kernel.Pick{}, 60, now)
		if err != nil {
			t.Fatal(err)
		}
		return l.Task
	}
	got = append(got, take(), take())
	// The person moves focus to support with one write; next reads it at once.
	rank("support", 1)
	rank("launch", 2)
	for range 5 {
		got = append(got, take())
	}
	// launch-new, at rank 2 now, waits for support's; side and loose are both
	// unranked: priority, then age.
	if want := "[mine launch-old support-urgent support-low launch-new loose side]"; fmt.Sprint(got) != want {
		t.Fatalf("next took %v, want %v", got, want)
	}
	if _, err := r.WriteObjective(justin, "support", kernel.Objective{V: 1, Title: "support", Rank: -1}, pol, now); err == nil {
		t.Fatal("a negative rank was written")
	}
}

// An objective's WIP limit holds next to that many of its tasks claimed at
// once: past it, next offers the next objective's work and counts what it
// held back, though work delegated to the agent still comes; a claim whose
// lease ran out stops counting. A negative limit is refused.
func TestNextHoldsAnObjectiveToItsWIPLimit(t *testing.T) {
	for _, slim := range []bool{false, true} { // the CLI's reader, and the MCP server's
		t.Run(fmt.Sprintf("slim=%v", slim), func(t *testing.T) { wipLimit(t, slim) })
	}
}

func wipLimit(t *testing.T, slim bool) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, jk, _ := ed25519.GenerateKey(rand.Reader)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, vk, _ := ed25519.GenerateKey(rand.Reader)
	root := jk.Public().(ed25519.PublicKey)
	roots := []ed25519.PublicKey{root}
	pub := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			"p@justin":  {Key: pub(pk), Roles: []string{kernel.RolePlanner}},
			"w1@justin": {Key: pub(wk), Roles: []string{kernel.RoleWorker}},
			"w2@justin": {Key: pub(vk), Roles: []string{kernel.RoleWorker}},
		}}
	justin := kernel.Signer{Agent: "justin", Key: jk}
	if _, err := r.WritePolicy(justin, doc, roots, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	rd.Slim = slim
	now := int64(20789 * 86400) // 2026-12-02
	g := Gate{Repo: r, Auth: pol, Now: func() int64 { return now },
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	p := kernel.Signer{Agent: "p@justin", Key: pk}
	w1, w2 := kernel.Signer{Agent: "w1@justin", Key: wk}, kernel.Signer{Agent: "w2@justin", Key: vk}
	if _, err := r.WriteObjective(justin, "support", kernel.Objective{V: 1, Title: "support", Rank: 1, WIP: 1}, pol, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteObjective(justin, "launch", kernel.Objective{V: 1, Title: "launch"}, pol, now); err != nil {
		t.Fatal(err)
	}
	for i, q := range []struct {
		id, obj string
		prio    int
	}{{"support-a", "support", 3}, {"support-b", "support", 3}, {"support-mine", "support", 0}, {"launch-a", "launch", 1}} {
		now += int64(10 * i)
		if _, err := g.Append(p, file(q.id, q.obj)); err != nil {
			t.Fatal(err)
		}
		if err := g.Ready(p, q.id, q.obj, q.prio, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Append(p, kernel.Event{Kind: kernel.KindFields, Task: "support-mine", Set: map[string]string{"delegate": "w1@justin"}}); err != nil {
		t.Fatal(err)
	}
	take := func(s kernel.Signer) string {
		t.Helper()
		now += 5
		l, err := g.Next(s, kernel.Pick{}, 60, now)
		if err != nil {
			return err.Error()
		}
		return l.Task
	}
	// One support task claimed is the limit: w2's second next skips support-b.
	got := []string{take(w2), take(w2), take(w1)}
	if want := "[support-a launch-a support-mine]"; fmt.Sprint(got) != want {
		t.Fatalf("next took %v, want %v", got, want)
	}
	if got := take(w1); !strings.Contains(got, "1 wait while their objective has as many claimed as its wip limit") {
		t.Fatalf("with support at its limit next said %q", got)
	}
	now += 120 // every lease has run out
	if got := take(w1); got != "support-b" {
		t.Fatalf("after the leases ran out next took %q, want support-b", got)
	}
	if _, err := r.WriteObjective(justin, "support", kernel.Objective{V: 1, Title: "support", WIP: -1}, pol, now); err == nil {
		t.Fatal("a negative wip was written")
	}
}
