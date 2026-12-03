package main

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Under a real policy, a person's own personal agent closes an ask meant for
// the person (another agent's answer leaves it open:
// TestAnAskAnsweredByAnotherAgentStaysOpenForThePerson).
func TestOpenClosesAnAskOnlyForThePersonsPersonalAgent(t *testing.T) {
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
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("ask", "-task", "c4", "-to", "pat", "-text", "ship the review step change?", "-as", "desk@pat", "-key", s+"/desk.key")
	run("ask", "-task", "c4", "-to", "pat", "-text", "rename the step?", "-as", "desk@pat", "-key", s+"/desk.key")
	run("answer", "-task", "c4", "-answers", "Q2", "-text", "no", "-as", "desk@pat", "-key", s+"/desk.key")
	// pat's desk agent, holding the personal role, sees in its pulse what
	// waits on pat; the CLI and MCP decide this from the policy alike.
	run("fields", "-task", "c4", "-set", "assignee=pat", "-as", "desk@pat", "-key", s+"/desk.key")
	if out := run("pulse", "-as", "desk@pat", "-key", s+"/desk.key"); !strings.Contains(out, "you are its assignee") {
		t.Fatalf("desk@pat's pulse lacks what waits on pat:\n%s", out)
	}
	out := run("open", "-objective", "checkout", "-to", "pat", "-loose", "1")
	if !strings.Contains(out, "Q1 on c4 (asked") || strings.Contains(out, "Q2 on c4 (asked") || !strings.Contains(out, "Q2 on c4 · answered for you by desk@pat") || !strings.HasSuffix(out, "-text <why>\n") {
		t.Fatalf("open:\n%s", out)
	}
	// file -expires gives the task a TTL, which open shows as its expiry.
	run("file", "-task", "soon", "-objective", "checkout", "-section", "spec=expires soon", "-expires", "2d", "-as", "desk@pat", "-key", s+"/desk.key")
	if out := run("open", "-objective", "checkout", "-to", "pat", "-loose", "1"); !strings.Contains(out, "soon · expires "+time.Now().Add(48*time.Hour).UTC().Format("2006-01-02")) {
		t.Fatalf("a task filed with -expires 2d:\n%s", out)
	}
	if out, err := exec.Command(bin, append([]string{"file", "-task", "never", "-objective", "checkout", "-section", "spec=x", "-expires", "0d", "-as", "desk@pat", "-key", s + "/desk.key"}, ws...)...).CombinedOutput(); err == nil {
		t.Fatalf("a TTL that is not after now was filed: %s", out)
	}
	if empty := run("open", "-objective", "nothing-here", "-to", "pat"); empty != "" {
		t.Fatalf("nothing open printed %q", empty)
	}
}
