package main

import (
	"os/exec"
	"strings"
	"testing"
)

// tafereel torn reads a workspace without writing it: a whole one has none.
func TestTornSaysAWholeWorkspaceHasNone(t *testing.T) {
	bin := t.TempDir() + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	ws := t.TempDir()
	if out, err := exec.Command(bin, "sample", "-out", ws).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	refs := func() string {
		out, err := exec.Command("git", "-C", ws+"/workspace.git", "for-each-ref").CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	before := refs()
	out, err := exec.Command(bin, "torn", "-repo", ws+"/workspace.git", "-roots", ws+"/roots").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "no torn tasks") {
		t.Fatalf("%v %s", err, out)
	}
	if refs() != before {
		t.Fatal("torn wrote a ref")
	}
}
