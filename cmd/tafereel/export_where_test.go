package main

import (
	"os/exec"
	"strings"
	"testing"
)

// On the CLI, -where narrows an export by field values, and a field that
// is not one is refused.
func TestExportWhereNarrowsByFieldOnTheCLI(t *testing.T) {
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
	cli := func(args ...string) (string, error) {
		out, err := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		return string(out), err
	}
	if out, err := cli("fields", "-task", "c1", "-set", "priority=urgent", "-set", "cycle=77", "-as", "desk@pat", "-key", s+"/desk.key"); err != nil {
		t.Fatalf("fields: %v %s", err, out)
	}
	out, err := cli("export", "-detail", "summary", "-where", "priority=urgent,cycle=77")
	if err != nil || !strings.Contains(out, `"c1"`) || strings.Count(out, `"status":`) != 1 {
		t.Fatalf("where: %v %s", err, out)
	}
	if out, err := cli("export", "-where", "colour=red"); err == nil || !strings.Contains(out, `"colour" is not a field`) {
		t.Fatalf("a field that is not one: %v %s", err, out)
	}
}
