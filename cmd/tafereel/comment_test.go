package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// `tafereel comment` writes a comment with its mentions and reply and reports
// a -json result like the other write verbs; a reply to a comment the task
// lacks is refused with the reason, a failing exit code and nothing written.
func TestTheCommentVerbReportsAJSONResultAndRefusesAGhostReply(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	keys := ""
	for _, a := range []string{"plan", "w1"} {
		out, err := exec.Command(bin, "keygen", "-as", a, "-key", root+"/"+a+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		keys += string(out)
	}
	os.WriteFile(root+"/keys", []byte(keys), 0o644)
	run := func(as string, args ...string) (result, int) {
		c := exec.Command(bin, append(args, "-json", "-repo", ws, "-keys", root+"/keys", "-as", as, "-key", root+"/"+as+".key")...)
		out, _ := c.Output()
		var r result
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("%v: not one JSON object: %q", args, out)
		}
		return r, c.ProcessState.ExitCode()
	}
	if r, _ := run("plan", "file", "-task", "t1", "-section", "spec=s", "-section", "done-when=- [ ] a"); !r.OK {
		t.Fatalf("file: %+v", r)
	}
	first, code := run("plan", "comment", "-task", "t1", "-text", "ship it Friday", "-mention", "w1", "-mention", "ana")
	if !first.OK || code != 0 || first.ID == "" || first.Task != "t1" || first.Verb != "comment" {
		t.Fatalf("comment: %+v exit %d", first, code)
	}
	if r, _ := run("w1", "comment", "-task", "t1", "-text", "will do", "-reply-to", first.ID); !r.OK {
		t.Fatalf("reply: %+v", r)
	}
	ghost := strings.Repeat("9", 40)
	r, code := run("w1", "comment", "-task", "t1", "-text", "to nothing", "-reply-to", ghost)
	if r.OK || code == 0 || !strings.Contains(strings.Join(r.Errors, "|"), "names no comment on t1") {
		t.Fatalf("a ghost reply: %+v exit %d", r, code)
	}
	out, err := exec.Command(bin, "brief", "-repo", ws, "-keys", root+"/keys", "-as", "w1", "-task", "t1").CombinedOutput()
	if err != nil {
		t.Fatalf("brief: %v %s", err, out)
	}
	b := string(out)
	if !strings.Contains(b, "ship it Friday") || !strings.Contains(b, "@w1 @ana") || !strings.Contains(b, "will do") || strings.Contains(b, "to nothing") {
		t.Fatalf("brief:\n%s", b)
	}
}
