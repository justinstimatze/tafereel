package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Writing an objective again from the CLI keeps the refs it has: a person
// retitling it never cuts the link a sync joins on. -refs sets a system's
// id, and system= removes one.
func TestRewritingAnObjectiveKeepsItsRefsUnlessToldOtherwise(t *testing.T) {
	root := t.TempDir()
	bin, repo := root+"/tafereel", root+"/w.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	roots, err := exec.Command(bin, "keygen", "-as", "pat", "-key", root+"/pat.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/roots", roots, 0o644)
	run := func(args ...string) {
		t.Helper()
		c := exec.Command(bin, append(args, "-repo", repo, "-roots", root+"/roots", "-as", "pat", "-key", root+"/pat.key")...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	refs := func() map[string]string {
		t.Helper()
		r := kernel.OpenRepo(repo)
		pol, err := r.LoadPolicy(rootKeys(root + "/roots"))
		if err != nil {
			t.Fatal(err)
		}
		objs, err := r.Objectives(pol)
		if err != nil {
			t.Fatal(err)
		}
		return objs["ship"].Refs
	}
	run("grant")
	run("objective", "-objective", "ship", "-title", "Ship", "-refs", "notion=n1,linear=l1")
	if r := refs(); r["notion"] != "n1" || r["linear"] != "l1" {
		t.Fatalf("refs set: %v", r)
	}
	run("objective", "-objective", "ship", "-title", "Ship it")
	if r := refs(); r["notion"] != "n1" || r["linear"] != "l1" {
		t.Fatalf("a retitle dropped refs: %v", r)
	}
	run("objective", "-objective", "ship", "-title", "Ship it", "-refs", "notion=,linear=l2")
	if r := refs(); len(r) != 1 || r["linear"] != "l2" {
		t.Fatalf("refs after notion= and linear=l2: %v", r)
	}
	c := exec.Command(bin, "objective", "-objective", "ship", "-title", "x", "-refs", "notion", "-repo", repo, "-roots", root+"/roots", "-as", "pat", "-key", root+"/pat.key")
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "system=id") {
		t.Fatalf("a malformed -refs was accepted: %s", out)
	}
}
