package gate

import (
	"errors"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A write, or a release's handoff, whose text holds a key-shaped string is
// refused naming the kind and where it sits, never the value. Prose that
// only names a key's prefix passes.
func TestAKeyShapedStringInAWriteOrHandoffIsRefusedWithoutEchoingIt(t *testing.T) {
	ga, _, a, _ := twoClones(t)
	// Built at run time, so no key-shaped literal sits in the source.
	gh := "gh" + "p_" + strings.Repeat("Q7", 18)
	pem := "-----BEGIN OPENSSH " + "PRIVATE KEY-----"
	refused := func(err error, kind, where, value string) {
		t.Helper()
		if !errors.Is(err, ErrKeyShaped) || !strings.Contains(err.Error(), where+" holds what looks like a "+kind) || strings.Contains(err.Error(), value) {
			t.Fatalf("want %s in %s refused without its value: %v", kind, where, err)
		}
	}
	f := file("audit", "")
	f.Sections["spec"] += "\n" + pem
	_, err := ga.Append(a, f)
	refused(err, "private key", "section spec", pem)
	if _, err := ga.Append(a, file("audit", "")); err != nil {
		t.Fatal(err)
	}
	_, err = ga.Append(a, kernel.Event{Kind: kernel.KindComment, Task: "audit", Text: "token is " + gh})
	refused(err, "GitHub token", "text", gh)
	if _, err := ga.Append(a, kernel.Event{Kind: kernel.KindComment, Task: "audit", Text: "a token starting gh" + "p_ was rotated"}); err != nil {
		t.Fatalf("prose naming a prefix: %v", err)
	}
	if err := ga.Ready(a, "audit", "", 2, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := ga.Claim(a, "audit", 600, 30); err != nil {
		t.Fatal(err)
	}
	refused(ga.Release(a, "audit", "used "+gh+" to push", 40), "GitHub token", "handoff", gh)
	if l, err := ga.Repo.LeaseOf("audit", ga.Auth); err != nil || l == nil {
		t.Fatalf("a refused release gave the lease up: %v %v", l, err)
	}
}
