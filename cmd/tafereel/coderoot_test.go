package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The scope check runs by default: with no -code, a repository with a
// working tree is its own checkout, a bare store has none, and -code wins.
func TestScopeCheckDefaultsToTheRepositorysWorkingTree(t *testing.T) {
	work, bare := t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "-q", work}, {"init", "-q", "--bare", bare}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	want, _ := filepath.EvalSymlinks(work)
	if got, _ := filepath.EvalSymlinks(codeRootFor("", work)); got != want {
		t.Errorf("working tree: got %q, want %q", got, want)
	}
	if got := codeRootFor("", bare); got != "" {
		t.Errorf("bare store: got %q, want none", got)
	}
	if got := codeRootFor("/elsewhere", work); got != "/elsewhere" {
		t.Errorf("-code given: got %q", got)
	}
}

// tafereel file in a project repo with no -code refuses a scope path that is not in
// its working tree, and accepts one that is.
func TestFileRefusesAMissingScopePathWithoutBeingTold(t *testing.T) {
	root := t.TempDir()
	bin, work := root+"/tafereel", root+"/proj"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", work).CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	if err := os.WriteFile(work+"/main.go", []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	keys, err := exec.Command(bin, "keygen", "-as", "p", "-key", root+"/p.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/keys", keys, 0o644); err != nil {
		t.Fatal(err)
	}
	file := func(task, scope string) (string, error) {
		out, err := exec.Command(bin, "file", "-repo", work, "-as", "p", "-key", root+"/p.key", "-keys", root+"/keys",
			"-task", task, "-section", "spec=x", "-section", "scope="+scope).CombinedOutput()
		return string(out), err
	}
	if out, err := file("t1", "nope.go"); err == nil || !strings.Contains(out, "scope path nope.go does not exist") {
		t.Fatalf("missing path: err %v out %q", err, out)
	}
	if out, err := file("t2", "main.go"); err != nil {
		t.Fatalf("existing path: %v %q", err, out)
	}
}
