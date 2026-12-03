package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// An agent set up the way the README says, with one TAFEREEL_SECRET (or a
// TAFEREEL_CLONE) and no checkout of the workspace, hears the workspace from
// its prompt hook, as its other verbs do. Both workspace settings at once are
// refused by the hook and the verbs alike, naming both.
func TestTheHookReadsTheWorkspaceASecretOrCloneNames(t *testing.T) {
	root := flusherDir(t)
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	remote := root + "/w.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	away := t.TempDir() // not a git repository: the hook must not need one
	var clean []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TAFEREEL_") && !strings.HasPrefix(e, "XDG_CACHE_HOME=") {
			clean = append(clean, e)
		}
	}
	clean = append(clean, "XDG_CACHE_HOME="+root+"/cache")
	run := func(env []string, args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Dir = away
		c.Env = append(append([]string{}, clean...), env...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	out, err := exec.Command(bin, "keygen", "-as", "ana", "-key", root+"/ana.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/roots", out, 0o644)
	ana := []string{"-clone", remote, "-as", "ana", "-key", root + "/ana.key", "-roots", root + "/roots"}
	if out, err := run(nil, append([]string{"enroll", "-agent", "w@ana", "-roles", "planner,worker", "-o", root + "/secret"}, ana...)...); err != nil {
		t.Fatalf("enroll: %v %s", err, out)
	}
	line, _ := os.ReadFile(root + "/secret")
	secret := []string{strings.TrimSpace(string(line))}
	if out, err := run(secret, "file", "-task", "t1", "-section", "spec=s", "-section", "done-when=- [ ] d"); err != nil {
		t.Fatalf("file: %v %s", err, out)
	}

	if out, err := run(secret, "hook"); err != nil || !strings.Contains(out, "new events from: w@ana") {
		t.Fatalf("hook with only the secret did not hear w@ana's filing: %v %q", err, out)
	}
	cloneOnly := []string{"TAFEREEL_CLONE=" + remote, "TAFEREEL_AGENT=w2@ana"}
	if out, err := run(cloneOnly, "hook"); err != nil || !strings.Contains(out, "new events from: w@ana") {
		t.Fatalf("hook with only TAFEREEL_CLONE did not hear w@ana's filing: %v %q", err, out)
	}

	both := append(append([]string{}, secret...), "TAFEREEL_REPO="+remote, "TAFEREEL_CLONE="+remote)
	for _, verb := range []string{"hook", "pulse"} {
		out, err := run(both, verb)
		if err == nil || !strings.Contains(out, "TAFEREEL_REPO") || !strings.Contains(out, "TAFEREEL_CLONE") {
			t.Errorf("%s with both workspace settings ran or did not name both: %v %q", verb, err, out)
		}
	}
	if out, err := run(both, "pulse", "-repo", remote); err != nil {
		t.Errorf("a -repo on the command line should settle it: %v %q", err, out)
	}
}
