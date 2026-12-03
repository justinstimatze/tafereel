package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Every verb taking -task takes a task's short name in place of its id.
func TestTheCLITakesAShortNameForTheTask(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	repo := root + "/w.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	k, err := exec.Command(bin, "keygen", "-as", "plan", "-key", root+"/plan.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", k, 0o644)
	tf := func(args ...string) string {
		c := exec.Command(bin, append(args, "-repo", repo, "-keys", root+"/keys", "-as", "plan", "-key", root+"/plan.key")...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	tf("file", "-task", "t1", "-section", "spec=the first one")
	if err := kernel.OpenRepo(repo).ReserveKeys(map[string]string{"ACME-4131": "t1"}); err != nil {
		t.Fatal(err)
	}
	// A patch naming a section without its text is refused, never written
	// as an empty section.
	c0 := exec.Command(bin, "patch", "-task", "t1", "-section", "spec", "-text", "lost", "-repo", repo, "-keys", root+"/keys", "-as", "plan", "-key", root+"/plan.key")
	if out, err := c0.CombinedOutput(); err == nil || !strings.Contains(string(out), "name=text") {
		t.Fatalf("patch with -section and no text: %v %s", err, out)
	}
	tf("evidence", "-task", "ACME-4131", "-text", "seen by name")
	if out := tf("brief", "-task", "ACME-4131"); !strings.Contains(out, "seen by name") {
		t.Fatalf("brief by name:\n%s", out)
	}
	// A bare name is refused, never taken as no task: show would print the
	// whole workspace, and every flag after the name would be dropped.
	c := exec.Command(bin, "show", "ACME-4131", "-repo", repo)
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "-task ACME-4131") {
		t.Fatalf("show with a bare name: %v %s", err, out)
	}
}
