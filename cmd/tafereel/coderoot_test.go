package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The checks on scope paths and cited commits run by default: with no -code,
// a repository with a working tree is its own checkout, a bare store falls
// back to the checkout the agent runs in, run outside any there is none, and
// -code wins.
func TestTheCodeCheckoutDefaultsToTheRepositorysWorkingTreeThenTheOneYouRunIn(t *testing.T) {
	work, bare, proj, outside := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "-q", work}, {"init", "-q", "--bare", bare}, {"init", "-q", proj}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	real := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }
	t.Chdir(proj)
	if got := real(codeRootFor("", work)); got != real(work) {
		t.Errorf("working tree: got %q, want %q", got, work)
	}
	if got := real(codeRootFor("", bare)); got != real(proj) {
		t.Errorf("bare store, run in a checkout: got %q, want %q", got, proj)
	}
	if got := codeRootFor("/elsewhere", work); got != "/elsewhere" {
		t.Errorf("-code given: got %q", got)
	}
	t.Chdir(outside)
	if got := codeRootFor("", bare); got != "" {
		t.Errorf("bare store, run outside any checkout: got %q, want none", got)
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
