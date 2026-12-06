package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A claim by id is refused for a task delegated to another agent, however
// the agent found it, and the task stays ready for its delegate, whose next
// takes it.
func TestAClaimByIdIsRefusedForATaskHeldForSomeoneElse(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	_, k2, _ := ed25519.GenerateKey(rand.Reader)
	w1, w2 := kernel.Signer{Agent: "w1@casey", Key: k1}, kernel.Signer{Agent: "w2@casey", Key: k2}
	keys := kernel.Keys{w1.Agent: k1.Public().(ed25519.PublicKey), w2.Agent: k2.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	g := Gate{Repo: r, Auth: keys, Now: func() int64 { return 120 }, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	for _, id := range []string{"t1", "t2"} {
		if _, err := g.Append(w1, file(id, "")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Append(w1, kernel.Event{Kind: kernel.KindFields, Task: "t1", Set: map[string]string{"delegate": "w2@casey"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t1", "t2"} {
		if err := g.Ready(w1, id, "", 0, 100); err != nil {
			t.Fatal(err)
		}
	}
	_, err := g.Claim(w1, "t1", 60, 110)
	if err == nil || !strings.Contains(err.Error(), "delegated to w2@casey") {
		t.Fatalf("w1 claimed w2's task: %v", err)
	}
	if l, err := g.Next(w1, kernel.Pick{}, 60, 110); err != nil || l.Task != "t2" {
		t.Fatalf("w1's next: %v %v", l, err)
	}
	if _, err := g.Next(w1, kernel.Pick{}, 60, 110); !errors.Is(err, kernel.ErrNotReady) {
		t.Fatalf("w1 was offered more: %v", err)
	}
	if l, err := g.Claim(w2, "t1", 60, 111); err != nil || l.Task != "t1" {
		t.Fatalf("the delegate could not claim: %v %v", l, err)
	}
}

// A release with no note takes a handoff the releasing agent already wrote;
// with no note anywhere, or only someone else's, it is refused, naming
// -text.
func TestAReleaseTakesTheHandoffTheHolderAlreadyWrote(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	_, k2, _ := ed25519.GenerateKey(rand.Reader)
	w1, w2 := kernel.Signer{Agent: "w1@casey", Key: k1}, kernel.Signer{Agent: "w2@casey", Key: k2}
	keys := kernel.Keys{w1.Agent: k1.Public().(ed25519.PublicKey), w2.Agent: k2.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	g := Gate{Repo: r, Auth: keys, Now: func() int64 { return 120 }, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	if _, err := g.Append(w1, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(w1, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w1, "t1", 600, 110); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w1, "t1", "", 120); err == nil || !strings.Contains(err.Error(), "-text") {
		t.Fatalf("a release with no note anywhere: %v", err)
	}
	if _, err := g.Append(w2, kernel.Event{Kind: kernel.KindHandoff, Task: "t1", Text: "someone else's note"}); !errors.Is(err, kernel.ErrNotHolder) {
		t.Fatalf("a handoff on a task another agent holds: %v", err)
	}
	if err := g.Release(w1, "t1", "", 125); err == nil {
		t.Fatal("another agent's handoff released w1's lease")
	}
	if _, err := g.Append(w1, kernel.Event{Kind: kernel.KindHandoff, Task: "t1", Text: "started on it"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w1, "t1", "", 130); err != nil {
		t.Fatalf("a release after its own handoff: %v", err)
	}
	if l, err := g.Claim(w2, "t1", 600, 140); err != nil || l.Epoch != 2 {
		t.Fatalf("not back to ready: %v %v", l, err)
	}
}

// A release that wrote its handoff and then lost its transaction is retried
// with the same text: the retry hands the task back and writes the handoff
// once, and a different text is still written.
func TestARetriedReleaseWritesItsHandoffOnce(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	w1 := kernel.Signer{Agent: "w1@casey", Key: k1}
	keys := kernel.Keys{w1.Agent: k1.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	g := Gate{Repo: r, Auth: keys, Now: func() int64 { return 120 }, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	if _, err := g.Append(w1, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(w1, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w1, "t1", 600, 110); err != nil {
		t.Fatal(err)
	}
	// The half that landed before the lost race.
	if _, err := g.Append(w1, kernel.Event{Kind: kernel.KindHandoff, Task: "t1", Text: "tests pass; docs left"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w1, "t1", " tests pass; docs left\n", 120); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	handoffs := func() int {
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		return len(st.Tasks["t1"].Handoffs)
	}
	if n := handoffs(); n != 1 {
		t.Fatalf("%d handoffs after the retry", n)
	}
	if _, err := g.Claim(w1, "t1", 600, 130); err != nil {
		t.Fatal(err)
	}
	if err := g.Release(w1, "t1", "docs done too", 140); err != nil || handoffs() != 2 {
		t.Fatalf("a new handoff: %v, %d handoffs", err, handoffs())
	}
}

// A claim of a task waiting to be checked that another agent built as its
// delegate says so, so the claimer knows it holds the work as its verifier;
// the delegate's own claim and a task still being built carry no such note.
func TestAClaimOfAnotherDelegatesWorkInReviewSaysItIsACheck(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	_, k2, _ := ed25519.GenerateKey(rand.Reader)
	w1, w2 := kernel.Signer{Agent: "w1@casey", Key: k1}, kernel.Signer{Agent: "w2@casey", Key: k2}
	keys := kernel.Keys{w1.Agent: k1.Public().(ed25519.PublicKey), w2.Agent: k2.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	g := Gate{Repo: r, Auth: keys, Now: func() int64 { return 120 }, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	for _, id := range []string{"t1", "t2"} {
		if _, err := g.Append(w2, file(id, "")); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Append(w2, kernel.Event{Kind: kernel.KindFields, Task: id, Set: map[string]string{"delegate": "w2@casey"}}); err != nil {
			t.Fatal(err)
		}
		if err := g.Ready(w2, id, "", 0, 100); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Append(w2, kernel.Event{Kind: kernel.KindStatus, Task: "t1", Status: "In Review"}); err != nil {
		t.Fatal(err)
	}
	verb := func(v string) string { return "tafereel_" + v }
	l, err := g.Claim(w1, "t1", 60, 110)
	if err != nil {
		t.Fatal(err)
	}
	if n := g.CheckNote(l, verb); !strings.Contains(n, "w2@casey built it") || !strings.Contains(n, "tafereel_verify") {
		t.Fatalf("w1's claim of w2's work in review: %q", n)
	}
	l2, err := g.Claim(w2, "t2", 60, 111)
	if err != nil {
		t.Fatal(err)
	}
	if n := g.CheckNote(l2, verb); n != "" {
		t.Fatalf("the delegate's claim of its own unbuilt task: %q", n)
	}
	if n := g.CheckNote(kernel.Lease{Task: "t1", Holder: "w2@casey"}, verb); n != "" {
		t.Fatalf("the delegate holding its own work in review: %q", n)
	}
	if n := g.CheckNote(kernel.Lease{Task: "t2", Holder: "w1@casey"}, verb); n != "" {
		t.Fatalf("another agent holding a delegated task still being built: %q", n)
	}
	if _, err := g.Append(w2, file("t3", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w2, kernel.Event{Kind: kernel.KindStatus, Task: "t3", Status: "In Review"}); err != nil {
		t.Fatal(err)
	}
	if n := g.CheckNote(kernel.Lease{Task: "t3", Holder: "w1@casey"}, verb); n != "" {
		t.Fatalf("a task in review with no delegate: %q", n)
	}
}
