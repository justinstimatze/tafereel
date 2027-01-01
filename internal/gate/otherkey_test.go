package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A write signed with a key other than the one the policy holds for its
// agent is refused before any ref moves, whichever call makes it. Readers
// drop such an event, and one such lease marker stops everyone from
// reading its task.
func TestAWriteWithAKeyThePolicyDoesNotHoldMovesNothing(t *testing.T) {
	g, signers, _ := fenceGate(t)
	w, p, me := signers["w@casey"], signers["p@casey"], signers["me@casey"]
	for _, id := range []string{"held", "queued", "loose"} {
		if _, err := g.Append(p, file(id, "")); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"held", "queued"} {
		if err := g.Ready(p, id, "", 0, 10); err != nil {
			t.Fatal(err)
		}
	}
	lease, err := g.Claim(w, "held", 600, 20)
	if err != nil {
		t.Fatal(err)
	}
	said, err := g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "held", Text: "a customer's email"})
	if err != nil {
		t.Fatal(err)
	}
	idle := file("idle", "")
	idle.TTL = 100
	if _, err := g.Append(p, idle); err != nil {
		t.Fatal(err)
	}
	// Closed by the worker that filed it, which may take its own close back.
	if _, err := g.Append(w, file("mine", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Repo.Close(w, "mine", "wontdo", "filed by mistake", g.Auth, 50); err != nil {
		t.Fatal(err)
	}
	// Closed while held, then handed back: still queued, and next takes it
	// off the queue before it claims anything.
	if _, err := g.Append(p, file("ended", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(p, "ended", "", 0, 50); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Repo.Claim(w, "ended", 600, 50, g.Auth); err != nil {
		t.Fatal(err)
	}
	if err := g.Repo.Close(p, "ended", "wontdo", "not needed", g.Auth, 50); err != nil {
		t.Fatal(err)
	}
	if err := g.Repo.Release(w, "ended", "closed meanwhile", 50, g.Auth); err != nil {
		t.Fatal(err)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w.Key, p.Key, me.Key = k, k, k
	refs := func() string {
		out, err := exec.Command("git", "-C", g.Repo.Dir, "for-each-ref").CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	read := func() *kernel.State {
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	expired := lease.Expires + 1
	for name, write := range map[string]func() error{
		"evidence": func() error {
			_, err := g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "held", Text: "ran it"})
			return err
		},
		"comment": func() error {
			_, err := g.Append(w, kernel.Event{Kind: kernel.KindComment, Task: "loose", Text: "a note"})
			return err
		},
		"file": func() error { _, err := g.Append(p, file("t9", "")); return err },
		"batch": func() error {
			_, _, err := g.AppendBatch(p, []kernel.Event{{Kind: kernel.KindComment, Task: "loose", Text: "a note"}}, 50)
			return err
		},
		"ready":        func() error { return g.Ready(p, "loose", "", 0, 50) },
		"unready":      func() error { return g.Repo.UnreadyAll(g.Auth, p, []string{"queued"}, 50) },
		"reprioritize": func() error { return g.Reprioritize(p, "queued", 3, 50) },
		"retarget":     func() error { return g.Repo.Retarget(p, "queued", "", g.Auth, 50) },
		"claim":        func() error { _, err := g.Claim(w, "queued", 60, 50); return err },
		"next":         func() error { _, err := g.Next(w, kernel.Pick{}, 60, 50); return err },
		"renew":        func() error { _, err := g.Renew(w, "held", 60, 50); return err },
		"release":      func() error { return g.Release(w, "held", "done; over to a verifier", 50) },
		"release with a note already written": func() error {
			return g.Repo.ReleaseNoted(w, "held", 50, g.Auth)
		},
		"reap":   func() error { return g.Repo.Reap(p, "held", expired, g.Auth) },
		"close":  func() error { return g.Repo.Close(p, "loose", "wontdo", "not needed", g.Auth, 50) },
		"expire": func() error { _, err := g.Repo.Expire(p, g.Auth, 1000); return err },
		"reopen by the worker that filed it": func() error {
			_, err := g.Reopen(w, "mine", "wanted after all", 50)
			return err
		},
		"redact": func() error { _, err := g.Redact(me, said.ID, 50); return err },
		"verify": func() error { return g.Repo.Verify(w, "held", read(), 50, g.Auth) },
		"derive": func() error {
			_, err := g.Repo.Derive(p, "ci", []kernel.Gap{{Source: "ci:main", Title: "main is red"}}, g.Auth, 50)
			return err
		},
	} {
		before := refs()
		if err := write(); !errors.Is(err, kernel.ErrOtherKey) {
			t.Errorf("%s signed with a key the policy does not hold: %v", name, err)
		}
		if after := refs(); after != before {
			t.Fatalf("%s moved refs though its key is not the policy's:\n%s\nwas\n%s", name, after, before)
		}
	}

	// The same key is good once it is the one on record.
	if err := kernel.HoldsKey(kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}, w); err != nil {
		t.Fatalf("the key on record is refused: %v", err)
	}
}
