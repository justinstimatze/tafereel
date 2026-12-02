package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// file without -task is refused naming -task, never with the kernel's
// "task id \"\" invalid"; on success file and ready each print the task id.
func TestFileWithoutATaskNamesTheFlagAndFileAndReadyPrintTheTaskID(t *testing.T) {
	root := t.TempDir()
	bin, repo := root+"/tafereel", root+"/w.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	k, err := exec.Command(bin, "keygen", "-as", "plan", "-key", root+"/plan.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", k, 0o644)
	tf := func(args ...string) (string, error) {
		c := exec.Command(bin, append(args, "-repo", repo, "-keys", root+"/keys", "-as", "plan", "-key", root+"/plan.key")...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := tf("file", "-section", "spec=s", "-section", "done-when=- [ ] a"); err == nil || !strings.Contains(out, "file needs -task <id>") {
		t.Fatalf("file without -task: %v %s", err, out)
	}
	out, err := tf("file", "-task", "audit", "-section", "spec=s", "-section", "done-when=- [ ] a")
	if err != nil || !strings.HasPrefix(out, "filed audit") {
		t.Fatalf("file: %v %s", err, out)
	}
	out, err = tf("ready", "-task", "audit", "-priority", "2")
	if err != nil || out != "audit is ready at priority 2\n" {
		t.Fatalf("ready: %v %q", err, out)
	}
}

// A -repo on the command line beats a $TAFEREEL_CLONE from the environment:
// a session that sets the clone for one workspace (a view pane) must not
// send another tool's explicit -repo to it.
func TestAnExplicitRepoBeatsTheEnvironmentsClone(t *testing.T) {
	root := t.TempDir()
	bin, repo, other := root+"/tafereel", root+"/w.git", root+"/other.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	for _, r := range []string{repo, other} {
		if out, err := exec.Command("git", "init", "-q", "--bare", r).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	k, err := exec.Command(bin, "keygen", "-as", "plan", "-key", root+"/plan.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", k, 0o644)
	c := exec.Command(bin, "file", "-task", "a1", "-section", "spec=s", "-section", "done-when=- [ ] a",
		"-repo", repo, "-keys", root+"/keys", "-as", "plan", "-key", root+"/plan.key")
	c.Env = append(os.Environ(), "TAFEREEL_CLONE=file://"+other, "XDG_CACHE_HOME="+root+"/cache")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("file: %v %s", err, out)
	}
	refs, err := exec.Command("git", "-C", repo, "for-each-ref", "refs/tafereel/").Output()
	if err != nil || len(refs) == 0 {
		t.Fatalf("the filing did not land in the -repo named on the command line (refs %q, %v)", refs, err)
	}
}
