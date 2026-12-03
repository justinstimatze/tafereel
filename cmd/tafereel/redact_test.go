package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// `tafereel redact` erases one event's text: every view then shows it as
// redacted, the rest of the task reads as before, and an event that does
// not exist is refused with the reason and a failing exit code.
func TestTheRedactVerbErasesOneEventsTextFromEveryView(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	out, err := exec.Command(bin, "keygen", "-as", "plan", "-key", root+"/plan.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", out, 0o644)
	run := func(args ...string) (result, int) {
		c := exec.Command(bin, append(args, "-json", "-repo", ws, "-keys", root+"/keys", "-as", "plan", "-key", root+"/plan.key")...)
		out, _ := c.Output()
		var r result
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("%v: not one JSON object: %q", args, out)
		}
		return r, c.ProcessState.ExitCode()
	}
	if r, _ := run("file", "-task", "t1", "-section", "spec=s", "-section", "done-when=- [ ] a"); !r.OK {
		t.Fatalf("file: %+v", r)
	}
	c, _ := run("comment", "-task", "t1", "-text", "call Ana on 555-0100")
	run("comment", "-task", "t1", "-text", "shipping Friday")
	if r, code := run("redact", "-event", c.ID); !r.OK || code != 0 || r.ID == "" {
		t.Fatalf("redact: %+v exit %d", r, code)
	}
	if r, code := run("redact", "-event", strings.Repeat("9", 40)); r.OK || code == 0 || !strings.Contains(strings.Join(r.Errors, "|"), "no event") {
		t.Fatalf("redacting a missing event: %+v exit %d", r, code)
	}
	for _, verb := range []string{"brief", "log"} {
		out, err := exec.Command(bin, verb, "-repo", ws, "-keys", root+"/keys", "-as", "plan", "-task", "t1").CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", verb, err, out)
		}
		if s := string(out); strings.Contains(s, "555-0100") || !strings.Contains(s, "[redacted]") || !strings.Contains(s, "shipping Friday") {
			t.Fatalf("%s after redaction:\n%s", verb, s)
		}
	}
	exp, err := exec.Command(bin, "export", "-repo", ws, "-keys", root+"/keys").CombinedOutput()
	if err != nil || strings.Contains(string(exp), "555-0100") {
		t.Fatalf("export after redaction: %v %s", err, exp)
	}
}

// `tafereel dump` and `tafereel restore` move a workspace through JSON lines
// into an empty one, and the restored workspace reads the same.
func TestDumpAndRestoreMoveAWorkspaceThroughJSONLines(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command(bin, "sample", "-out", root+"/s").CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	from, to := root+"/s/workspace.git", root+"/to.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", to).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	dump, err := exec.Command(bin, "dump", "-repo", from).Output()
	if err != nil {
		t.Fatal(err)
	}
	restore := exec.Command(bin, "restore", "-repo", to)
	restore.Stdin = strings.NewReader(string(dump))
	if out, err := restore.CombinedOutput(); err != nil || !strings.Contains(string(out), "restored") {
		t.Fatalf("restore: %v %s", err, out)
	}
	export := func(repo string) string {
		out, err := exec.Command(bin, "export", "-repo", repo, "-roots", root+"/s/roots", "-detail", "summary").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if a, b := export(from), export(to); a != b || !strings.Contains(a, `"tasks"`) {
		t.Fatalf("the restored workspace exports differently:\n%s\n---\n%s", a, b)
	}
}
