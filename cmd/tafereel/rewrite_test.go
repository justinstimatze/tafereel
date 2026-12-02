package main

import (
	"os/exec"
	"strings"
	"testing"
)

// On the CLI, a verifier is refused on a task whose worker dropped a
// done-when check, with the line named, until it passes -accept-rewrite.
func TestVerifyOnTheCLINeedsAHoldersRewriteAccepted(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	cli := func(args ...string) string {
		out, _ := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		return string(out)
	}
	must := func(args ...string) string {
		out, err := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	for name, roles := range map[string]string{"w9@pat": "planner,worker", "v9@pat": "verifier"} {
		pub, err := exec.Command(bin, "keygen", "-as", name, "-key", root+"/"+name).Output()
		if err != nil {
			t.Fatal(err)
		}
		_, key, _ := strings.Cut(strings.TrimSpace(string(pub)), " ")
		must("grant", "-as", "pat", "-key", s+"/pat.key", "-agent", name, "-agent-key", key, "-roles", roles)
	}
	w := []string{"-as", "w9@pat", "-key", root + "/w9@pat"}
	v := []string{"-as", "v9@pat", "-key", root + "/v9@pat"}
	filed := strings.TrimSpace(must(append([]string{"file", "-task", "g1", "-section", "spec=do g1", "-section", "done-when=- [ ] g1 works\n- [ ] a person approves the copy", "-json"}, w...)...))
	_, id, _ := strings.Cut(filed, `"id":"`)
	id, _, _ = strings.Cut(id, `"`)
	must(append([]string{"claim", "-task", "g1"}, w...)...)
	must(append([]string{"patch", "-task", "g1", "-section", "done-when=- [x] g1 works · fact:checked by hand", "-base", id}, w...)...)
	must(append([]string{"release", "-task", "g1", "-text", "done"}, w...)...)
	if out := cli(append([]string{"verify", "-task", "g1"}, v...)...); !strings.Contains(out, "a person approves the copy") || !strings.Contains(out, "accept_rewrite") {
		t.Fatalf("verify without accepting: %s", out)
	}
	if out := must(append([]string{"verify", "-task", "g1", "-accept-rewrite"}, v...)...); !strings.Contains(out, "done: g1") {
		t.Fatalf("verify accepting: %s", out)
	}
}
