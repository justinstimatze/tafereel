package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// `tafereel search` finds a task by a word only its comment holds.
func TestTheSearchVerbFindsATaskByAWordInItsComment(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	keys, err := exec.Command(bin, "keygen", "-as", "plan", "-key", root+"/plan.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", keys, 0o644)
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, append(args, "-repo", ws, "-keys", root+"/keys", "-as", "plan", "-key", root+"/plan.key")...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("file", "-task", "t1", "-section", "spec=Fix the parser", "-section", "done-when=- [ ] a")
	run("file", "-task", "t2", "-section", "spec=Tidy the docs", "-section", "done-when=- [ ] a")
	run("comment", "-task", "t1", "-text", "the tokenizer drops unicode quotes")
	out := run("search", "-text", "Tokenizer")
	if !strings.Contains(out, "t1 open · 1 of 1 words · Fix the parser · in comment by plan: the tokenizer drops") || strings.Contains(out, "t2 ") {
		t.Fatalf("search:\n%s", out)
	}
}
