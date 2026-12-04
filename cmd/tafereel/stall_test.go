package main

import (
	"os/exec"
	"strings"
	"testing"
)

// On the CLI, release -reason takes a stall reason from the list, refuses
// any other naming the list, and the brief shows it.
func TestReleaseOnTheCLICarriesAStallReason(t *testing.T) {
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
	run := func(args ...string) (string, error) {
		out, err := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) string {
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return out
	}
	pub, err := exec.Command(bin, "keygen", "-as", "w9@pat", "-key", root+"/w9").Output()
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ := strings.Cut(strings.TrimSpace(string(pub)), " ")
	must("grant", "-as", "pat", "-key", s+"/pat.key", "-agent", "w9@pat", "-agent-key", key, "-roles", "planner,worker")
	w := []string{"-as", "w9@pat", "-key", root + "/w9"}
	must(append([]string{"file", "-task", "g1", "-section", "spec=do g1", "-section", "done-when=- [ ] g1 works"}, w...)...)
	must(append([]string{"claim", "-task", "g1"}, w...)...)
	if out, err := run(append([]string{"release", "-task", "g1", "-text", "stuck", "-reason", "bored"}, w...)...); err == nil || !strings.Contains(out, "needs-person") {
		t.Fatalf("an unknown reason: %v %s", err, out)
	}
	must(append([]string{"release", "-task", "g1", "-text", "waiting on the owner", "-reason", "needs-person"}, w...)...)
	if out := must(append([]string{"brief", "-task", "g1"}, w...)...); !strings.Contains(out, "stalled: needs-person") {
		t.Fatalf("brief:\n%s", out)
	}
	if out := must(append([]string{"log", "-task", "g1"}, w...)...); !strings.Contains(out, "stalled: needs-person") {
		t.Fatalf("log:\n%s", out)
	}
}
