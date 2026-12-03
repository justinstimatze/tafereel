package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// A bot planner capped at priority 3 and two readies a day: the gate
// refuses a ready above 3 and a third ready in one UTC day, naming the cap,
// and takes it again the next day; a ready it signs at 4 past the gate
// reads as 3; a person raises the task to 4; only the bot's own person can
// change its caps.
func TestABotPlannersReadiesAreCappedInPriorityAndPerDay(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, ak, _ := ed25519.GenerateKey(rand.Reader)
	_, bk, _ := ed25519.GenerateKey(rand.Reader)
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	root := pk.Public().(ed25519.PublicKey)
	aroot := ak.Public().(ed25519.PublicKey)
	roots := []ed25519.PublicKey{root, aroot}
	pub := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	three := 3
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root), "ana": sshsig.AuthorizedKey(aroot)},
		Agents: map[string]kernel.Delegation{
			"bot@justin":  {Key: pub(bk), Roles: []string{kernel.RolePlanner}, MaxPriority: &three, ReadiesPerDay: 2},
			"desk@justin": {Key: pub(hk), Roles: []string{kernel.RolePlanner}},
		}}
	justin := kernel.Signer{Agent: "justin", Key: pk}
	if _, err := r.WritePolicy(justin, doc, roots, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	day := int64(20789 * 86400) // 2026-12-02
	g := Gate{Repo: r, Auth: pol, Now: func() int64 { return day + 100 },
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	bot, desk := kernel.Signer{Agent: "bot@justin", Key: bk}, kernel.Signer{Agent: "desk@justin", Key: hk}
	for _, id := range []string{"t1", "t2", "t3", "t4", "t5"} {
		if _, err := g.Append(desk, file(id, "")); err != nil {
			t.Fatal(err)
		}
	}
	priorityOf := func(task string) int {
		t.Helper()
		ls, err := r.List(kernel.ReadyPrefix, pol)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range ls {
			if l.Task == task {
				return l.Priority
			}
		}
		t.Fatalf("%s is not ready", task)
		return 0
	}

	err = g.Ready(bot, "t1", "", 4, day+100)
	if !errors.Is(err, ErrCapped) || !strings.Contains(err.Error(), "priority 3 at most, not 4") {
		t.Fatalf("a ready above the cap: %v", err)
	}
	if err := g.Ready(bot, "t1", "", 3, day+100); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(bot, "t2", "", 1, day+200); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(desk, "t5", "", 1, day+250); err != nil { // not the bot's: not counted
		t.Fatal(err)
	}
	err = g.Ready(bot, "t3", "", 1, day+300)
	if !errors.Is(err, ErrCapped) || !strings.Contains(err.Error(), "readied 2 of its 2 tasks today") {
		t.Fatalf("a third ready in one day: %v", err)
	}
	if err := g.Ready(bot, "t3", "", 1, day+86400+5); err != nil {
		t.Fatalf("a ready the next day: %v", err)
	}

	if err := g.Reprioritize(bot, "t2", 4, day+400); !errors.Is(err, ErrCapped) {
		t.Fatalf("a reprioritize above the cap: %v", err)
	}
	if err := r.MakeReady(pol, bot, "t4", "", 4, day+86400+10); err != nil {
		t.Fatal(err)
	}
	if p := priorityOf("t4"); p != 3 {
		t.Fatalf("a ready the bot signed at 4 past the gate reads as %d, want 3", p)
	}
	if err := g.Reprioritize(desk, "t1", 4, day+500); err != nil {
		t.Fatal(err)
	}
	if p := priorityOf("t1"); p != 4 {
		t.Fatalf("an uncapped planner's raise reads as %d, want 4", p)
	}

	four := 4
	d := doc.Agents["bot@justin"]
	d.MaxPriority = &four
	doc.Agents["bot@justin"] = d
	if _, err := r.WritePolicy(kernel.Signer{Agent: "ana", Key: ak}, doc, roots, 20); err == nil {
		t.Fatal("another person raised the bot's cap")
	}
	d.MaxPriority, d.ReadiesPerDay = &three, 9
	doc.Agents["bot@justin"] = d
	if _, err := r.WritePolicy(kernel.Signer{Agent: "ana", Key: ak}, doc, roots, 20); err == nil {
		t.Fatal("another person changed the bot's readies a day")
	}
}
