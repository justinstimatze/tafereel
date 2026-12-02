package main

import (
	"os/exec"
	"strings"
	"testing"
)

// sync run by hand says why it failed, not only its exit status.
func TestSyncSaysWhyItFailed(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	repo := root + "/r.git"
	for _, args := range [][]string{{"init", "-q", "--bare", repo}, {"-C", repo, "remote", "add", "origin", root + "/missing.git"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	out, err := exec.Command(bin, "sync", "-repo", repo).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "tafereel: sync:") {
		t.Fatalf("sync against a missing remote: %v %q", err, out)
	}
}
