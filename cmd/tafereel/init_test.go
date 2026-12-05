package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// tafereel init makes a workspace its agent can work in at once: the first
// task is ready, the agent claims it, ticks it and marks it Done itself, and
// the MCP line it prints names the roots without which every call fails.
// A second init over the first is refused, and both keys are the owner's
// alone.
func TestInitMakesAWorkspaceWhoseAgentFinishesTheFirstTask(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	dir := root + "/w"
	out, err := exec.Command(bin, "init", "-out", dir, "-as", "pat").CombinedOutput()
	if err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	if !strings.Contains(string(out), "claude mcp add tafereel -- ") || !strings.Contains(string(out), "-roots "+dir+"/roots") {
		t.Errorf("init printed no working MCP line: %s", out)
	}
	if again, err := exec.Command(bin, "init", "-out", dir, "-as", "pat").CombinedOutput(); err == nil || !strings.Contains(string(again), "already exists") {
		t.Errorf("a second init over the first: %v %s", err, again)
	}
	for _, k := range []string{"pat.key", "claude.key"} {
		if fi, err := os.Stat(dir + "/" + k); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", k, err, fi)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		c := exec.Command(bin, append(args, "-repo", dir+"/tasks.git", "-as", "claude@pat", "-key", dir+"/claude.key", "-roots", dir+"/roots")...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	if out := run("next"); !strings.Contains(out, "first-task") {
		t.Fatalf("next claimed no first task: %s", out)
	}
	brief := run("brief", "-task", "first-task")
	_, rest, _ := strings.Cut(brief, "## done-when (version ")
	base, _, _ := strings.Cut(rest, " ")
	run("evidence", "-task", "first-task", "-text", "read the brief")
	run("patch", "-task", "first-task", "-base", base, "-section", "done-when=- [x] the brief was read and evidence recorded · fact:read it")
	if out := run("verify", "-task", "first-task"); !strings.Contains(out, "done") {
		t.Errorf("the agent could not mark its own work Done: %s", out)
	}
}

// A person id the policy would refuse, or a workspace on a git host, is
// refused before anything is written.
func TestInitRefusesWhatItCannotMakeBeforeWritingAnything(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	for _, tc := range []struct {
		args []string
		says string
	}{
		{[]string{"-as", "Pat Smith"}, "init needs -as <you>: a person id"},
		{[]string{"-as", "pat", "-agent", "claude@sam"}, "-agent must be <agent>@pat"},
		{[]string{"-as", "pat", "-clone", "https://example.com/tasks.git"}, "init makes a local workspace"},
	} {
		args := append([]string{"init", "-out", root + "/w"}, tc.args...)
		if out, err := exec.Command(bin, args...).CombinedOutput(); err == nil || !strings.Contains(string(out), tc.says) {
			t.Errorf("%v: want a refusal saying %q: %v %s", args, tc.says, err, out)
		}
		if _, err := os.Stat(root + "/w"); err == nil {
			t.Fatalf("%v wrote %s before refusing", args, root+"/w")
		}
	}
}
