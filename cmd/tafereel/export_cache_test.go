package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// export -cache answers from the clone's saved output while the workspace's
// refs stand and the entry is inside the window; a write, or an entry older
// than the window, makes it fold again. Without -cache nothing is reused.
func TestExportCacheIsReusedOnlyWhileTheRefsStandInsideTheWindow(t *testing.T) {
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
	export := func() string { return cli("export", "-detail", "summary", "-cache", "60s") }
	first := export()
	entries, _ := filepath.Glob(s + "/workspace.git/tafereel/export-cache/*")
	if len(entries) != 1 {
		t.Fatalf("cache entries %v", entries)
	}
	// Mark the entry so a reuse shows: the header stays, the body changes.
	b, _ := os.ReadFile(entries[0])
	head, _, _ := strings.Cut(string(b), "\n")
	os.WriteFile(entries[0], []byte(head+"\nMARK\n"), 0o644)
	if got := export(); got != "MARK\n" {
		t.Fatalf("the same export with the refs standing folded again: %.80s", got)
	}
	if got := cli("export", "-detail", "summary"); got != first {
		t.Fatalf("an export without -cache read the cache: %.80s", got)
	}
	tip, _, _ := strings.Cut(head, " ")
	old := strconv.FormatInt(time.Now().Add(-2*time.Minute).Unix(), 10)
	os.WriteFile(entries[0], []byte(tip+" "+old+"\nMARK\n"), 0o644)
	if got := export(); got != first {
		t.Fatalf("an entry older than the window was reused: %.80s", got)
	}
	b, _ = os.ReadFile(entries[0])
	head, _, _ = strings.Cut(string(b), "\n")
	os.WriteFile(entries[0], []byte(head+"\nMARK\n"), 0o644)
	cli("fields", "-task", "c1", "-set", "priority=urgent", "-as", "desk@pat", "-key", s+"/desk.key")
	if got := export(); got == "MARK\n" || !strings.Contains(got, `"urgent"`) {
		t.Fatalf("an entry from before a write was reused: %.80s", got)
	}
}
