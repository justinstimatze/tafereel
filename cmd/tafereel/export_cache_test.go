package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// export -cache answers from the clone's saved output inside the window, a
// write or not, and folds again once the entry is older than the window.
// Views that miss together fold once. Without -cache nothing is reused.
func TestExportCacheSharesOneFoldPerWindowWhoeverWrites(t *testing.T) {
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
	cli := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	cached := []string{"export", "-detail", "summary", "-cache", "60s"}
	export := func() string { return cli(cached...) }
	first := export()
	var entries []string
	all, _ := filepath.Glob(s + "/workspace.git/tafereel/export-cache/*")
	for _, e := range all {
		if !strings.HasSuffix(e, ".lock") {
			entries = append(entries, e)
		}
	}
	if len(entries) != 1 {
		t.Fatalf("cache entries %v", entries)
	}
	// An entry with another body, so a reuse shows.
	mark := func(age time.Duration) {
		t.Helper()
		made := strconv.FormatInt(time.Now().Add(-age).Unix(), 10)
		if err := os.WriteFile(entries[0], []byte(made+"\nMARK\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mark(0)
	if got := export(); got != "MARK\n" {
		t.Fatalf("the same export inside the window folded again: %.80s", got)
	}
	if got := cli("export", "-detail", "summary"); got != first {
		t.Fatalf("an export without -cache read the cache: %.80s", got)
	}
	cli("fields", "-task", "c1", "-set", "priority=urgent", "-as", "desk@pat", "-key", s+"/desk.key")
	if got := export(); got != "MARK\n" {
		t.Fatalf("a write inside the window made the export fold again: %.80s", got)
	}
	mark(2 * time.Minute)
	if got := export(); got == "MARK\n" || !strings.Contains(got, `"urgent"`) {
		t.Fatalf("an entry older than the window was reused: %.80s", got)
	}

	// Another process is folding: this one waits for it and reads its answer.
	mark(2 * time.Minute)
	c := exportCache{path: entries[0]}
	unlock := c.lock()
	var got strings.Builder
	waiting := exec.Command(bin, append(slices.Clone(cached), ws...)...)
	waiting.Stdout = &got
	if err := waiting.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- waiting.Wait() }()
	select {
	case <-ended:
		t.Fatalf("an export folded beside another folding the same entry: %.80s", got.String())
	case <-time.After(2 * time.Second):
	}
	mark(0)
	unlock()
	if err := <-ended; err != nil || got.String() != "MARK\n" {
		t.Fatalf("the export that waited folded again: %v %.80s", err, got.String())
	}
}

// An export of unfinished work reads the same whether it starts from a
// snapshot older than the workspace's refs or folds every event.
func TestOpenWorkExportsTheSameFromAnOlderSnapshot(t *testing.T) {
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
	cli := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, append(args, ws...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	// Writes under an objective with a budget are always folded whole.
	for _, o := range []string{"checkout", "onboarding"} {
		cli("objective", "-objective", o, "-budget", "0", "-as", "pat", "-key", s+"/pat.key")
	}
	snapshot := s + "/workspace.git/tafereel/snapshot"
	for i, status := range []string{"open", "untriaged", "ready", "claimed"} {
		for j, detail := range []string{"summary", "full"} {
			cli("export") // saves a snapshot
			before, err := os.ReadFile(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			cli("fields", "-task", "c5", "-set", "estimate="+strconv.Itoa(1+2*i+j), "-as", "desk@pat", "-key", s+"/desk.key")
			args := []string{"export", "-status", status, "-detail", detail}
			fromOld := cli(args...)
			if after, _ := os.ReadFile(snapshot); string(after) != string(before) {
				t.Fatalf("%s %s: folded the whole workspace for one write", status, detail)
			}
			os.Remove(snapshot)
			if whole := cli(args...); fromOld != whole {
				t.Fatalf("%s %s differs from the whole fold:\n%s\nwhole:\n%s", status, detail, fromOld, whole)
			}
		}
	}
}
