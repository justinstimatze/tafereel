package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The objective command sets a target and milestones, keeps them when a
// later write leaves the flags out, and clears them with none.
func TestTheObjectiveCommandKeepsDatesItIsNotGiven(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	run := func(args ...string) string {
		out, err := exec.Command(bin, append(args, "-repo", s+"/workspace.git", "-roots", s+"/roots")...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	as := []string{"-as", "pat", "-key", s + "/pat.key"}
	run(append([]string{"objective", "-objective", "road", "-title", "Road", "-target", "2027-03-31", "-milestones", "Beta=2027-01-15; GA"}, as...)...)
	run(append([]string{"objective", "-objective", "road", "-title", "Road, renamed"}, as...)...)
	ex := run("export", "-detail", "summary")
	if !strings.Contains(ex, `"title":"Road, renamed"`) || !strings.Contains(ex, `"target":"2027-03-31","milestones":[{"name":"Beta","date":"2027-01-15"},{"name":"GA"}]`) {
		t.Fatalf("a rename dropped the dates:\n%s", ex)
	}
	run(append([]string{"objective", "-objective", "road", "-title", "Road", "-target", "none", "-milestones", "none"}, as...)...)
	if ex := run("export", "-detail", "summary"); !strings.Contains(ex, `"id":"road","title":"Road","owner":"pat","spent"`) {
		t.Fatalf("none did not clear the dates:\n%s", ex)
	}
}

// A write that gives only -rank changes only the rank: the title, intent
// and budget it leaves out are kept, and the export carries the rank.
func TestTheObjectiveCommandSetsARankAndKeepsWhatItIsNotGiven(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	run := func(args ...string) string {
		out, err := exec.Command(bin, append(args, "-repo", s+"/workspace.git", "-roots", s+"/roots")...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	as := []string{"-as", "pat", "-key", s + "/pat.key"}
	run(append([]string{"objective", "-objective", "road", "-title", "Road", "-text", "why it matters", "-budget", "30"}, as...)...)
	run(append([]string{"objective", "-objective", "road", "-rank", "1", "-wip", "2"}, as...)...)
	if ex := run("export", "-detail", "summary"); !strings.Contains(ex, `"id":"road","title":"Road","intent":"why it matters","owner":"pat","budget":30,"rank":1,"wip":2,`) {
		t.Fatalf("-rank alone changed more than the rank:\n%s", ex)
	}
}
