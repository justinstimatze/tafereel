package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A done-when citing a path missing from the code checkout, or a task nobody
// filed, is refused on patch and on verify with every bad citation named. A
// path may carry a :line suffix, and one pinned @<sha> is looked up in that
// commit, so a file deleted since still resolves. With no checkout, paths
// pass and the note says they were not checked.
func TestADoneWhenCitingAMissingPathOrUnfiledTaskIsRefused(t *testing.T) {
	dir, code := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	// old.go is committed, then deleted: cited at that commit it resolves.
	for _, f := range []string{"real.go", "old.go"} {
		if err := os.WriteFile(filepath.Join(code, f), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}, {"rm", "-q", "old.go"}} {
		if out, err := exec.Command("git", append([]string{"-C", code}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	sha, err := exec.Command("git", "-C", code, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	at := "@" + strings.TrimSpace(string(sha))
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@justin", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }
	g := Gate{Repo: r, Auth: keys, Store: store, CodeRoot: code, Read: read}
	bare := g
	bare.CodeRoot = ""
	for task, dw := range map[string]string{
		"t9": "- [ ] anything",
		"t1": "- [ ] works",
		"t2": "- [x] a · path:gone.go\n- [x] b · task:nobody",
		"t3": "- [x] a · path:gone.go",
	} {
		if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "spec of " + task, "done-when": dw}}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
	}
	base := func(task string) string {
		st, err := read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks[task].Sections["done-when"].Current.ID
	}
	patch := func(g Gate, text string) (Written, error) {
		return g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: base("t1"), Text: text})
	}

	_, err = patch(g, "- [x] a · path:missing.go\n- [x] b · task:ghost\n- [x] c · path:real.go:12\n- [x] d · task:t9\n- [x] e · path:old.go:3"+at+"\n- [x] f · path:real.go:3@deadbeef")
	if err == nil || !strings.Contains(err.Error(), "done-when path missing.go does not exist") ||
		!strings.Contains(err.Error(), "done-when task ghost is not filed") || !strings.Contains(err.Error(), "real.go is not in commit deadbeef") ||
		strings.Contains(err.Error(), "old.go") || strings.Contains(err.Error(), "t9") || strings.Count(err.Error(), "real.go") != 1 {
		t.Fatalf("patch citing a missing path, an unfiled task and an unknown commit: %v", err)
	}
	if _, err := patch(g, "- [x] c · path:real.go:12\n- [x] d · task:t9\n- [x] e · path:old.go:3"+at); err != nil {
		t.Fatalf("patch citing what exists: %v", err)
	}
	if wr, err := patch(bare, "- [x] a · path:gone.go\n- [x] d · task:t9"); err != nil || !strings.Contains(strings.Join(wr.Notes, ";"), "done-when paths not checked") {
		t.Fatalf("patch with no checkout: %v %v", err, wr.Notes)
	}

	_, err = g.Verify(w, "t2", 200, false)
	if err == nil || !strings.Contains(err.Error(), "done-when path gone.go does not exist") || !strings.Contains(err.Error(), "done-when task nobody is not filed") {
		t.Fatalf("verify of a done-when citing a missing path and an unfiled task: %v", err)
	}
	if note, err := bare.Verify(w, "t3", 201, false); err != nil || !strings.Contains(note, "done-when paths not checked") {
		t.Fatalf("verify with no checkout: %v, note %q", err, note)
	}
}

// A path citation that is home-relative or absolute names a file on one
// host, which another verifier cannot read: it is refused, with or without
// a checkout and pinned to a commit or not, with the fix named.
func TestAHomeRelativeOrAbsolutePathCitationIsRefusedWithTheFix(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@justin", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }
	for _, code := range []string{"", t.TempDir()} {
		g := Gate{Repo: r, Auth: keys, Store: store, CodeRoot: code, Read: read}
		task := "t" + map[string]string{"": "bare"}[code] + "x"
		if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s", "done-when": "- [ ] a"}}); err != nil {
			t.Fatal(err)
		}
		st, err := read()
		if err != nil {
			t.Fatal(err)
		}
		_, err = g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: task, Section: "done-when", Base: st.Tasks[task].Sections["done-when"].Current.ID,
			Text: "- [x] a · path:~/notes/plan.md\n- [x] b · path:/etc/hosts:3@abcdef1"})
		if err == nil || !strings.Contains(err.Error(), "path ~/notes/plan.md is outside the checkout: cite it relative to the code root") ||
			!strings.Contains(err.Error(), "path /etc/hosts is outside the checkout") {
			t.Fatalf("checkout %q: %v", code, err)
		}
	}
}
