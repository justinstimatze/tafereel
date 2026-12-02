package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A read with -local answers from the clone as it stands and never fetches:
// a task filed upstream since stays unseen until a sync brings it, which a
// plain read does in line. open never fetches.
func TestALocalReadNeverFetches(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	origin, a, b := root+"/origin.git", root+"/a.git", root+"/b.git"
	for _, args := range [][]string{
		{"init", "-q", "--bare", origin},
		{"init", "-q", "--bare", a}, {"-C", a, "remote", "add", "origin", origin},
		{"init", "-q", "--bare", b}, {"-C", b, "remote", "add", "origin", origin},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	k, err := exec.Command(bin, "keygen", "-as", "plan", "-key", root+"/plan.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", k, 0o644)
	tf := func(repo string, args ...string) string {
		c := exec.Command(bin, append(args, "-repo", repo, "-keys", root+"/keys")...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	tf(a, "file", "-as", "plan", "-key", root+"/plan.key", "-task", "t1", "-section", "spec=s")
	if out, err := exec.Command(bin, "sync", "-repo", a).CombinedOutput(); err != nil {
		t.Fatalf("sync a: %v %s", err, out)
	}
	if got := tf(b, "export", "-local", "-detail", "summary"); strings.Contains(got, `"t1"`) {
		t.Fatalf("a -local read fetched: %s", got)
	}
	if mirror, _ := exec.Command("git", "-C", b, "for-each-ref", "refs/tafereel-sync/").Output(); strings.Contains(string(mirror), "lanes/plan") {
		t.Fatal("a -local read fetched into the mirror")
	}
	// open runs where a session waits to start, so it never fetches either.
	tf(b, "open", "-objective", "o", "-to", "pat")
	if mirror, _ := exec.Command("git", "-C", b, "for-each-ref", "refs/tafereel-sync/").Output(); strings.Contains(string(mirror), "lanes/plan") {
		t.Fatal("open fetched into the mirror")
	}
	if got := tf(b, "export", "-detail", "summary"); !strings.Contains(got, `"t1"`) {
		t.Fatalf("a plain read did not sync in line: %s", got)
	}
}
