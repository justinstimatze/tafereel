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

// The gate's next passes over a check whose cited commit main lacks, and
// offers it once the commit is on main.
func TestNextWaitsForAPromotionToMainBeforeOfferingACheck(t *testing.T) {
	code := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", code, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("checkout", "-q", "-b", "develop")
	git("commit", "-q", "--allow-empty", "-m", "work")
	pending := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")

	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	v := kernel.Signer{Agent: "v1@justin", Key: k}
	keys := kernel.Keys{v.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"check": {ID: "check", Status: "Merged", Evidence: []kernel.Entry{{Ref: "commit:" + pending}}}}}
	g := Gate{Repo: r, Auth: keys, CodeRoot: code, Read: func() (*kernel.State, error) { return st, nil }}
	if err := r.MakeReady(keys, v, "check", "", 3, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Next(v, kernel.Pick{}, 60, 110); !errors.Is(err, kernel.ErrNotReady) || !strings.Contains(err.Error(), "a promotion to main") {
		t.Fatalf("a check main lacks was offered: %v", err)
	}
	git("merge", "-q", "--ff-only", "develop")
	if l, err := g.Next(v, kernel.Pick{}, 60, 111); err != nil || l.Task != "check" {
		t.Fatalf("a promoted check was not offered: %v %v", l, err)
	}
}
