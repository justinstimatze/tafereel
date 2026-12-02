package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Two commits that change the same line conflict in that file; two that
// change different files merge cleanly; a commit the checkout lacks, or no
// checkout, leaves the probe unavailable rather than a conflict.
func TestMergeConflictNamesTheFileTwoCommitsConflictIn(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(file, text string) string {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", file)
		run("commit", "-q", "-m", file)
		return run("rev-parse", "HEAD")
	}
	run("init", "-q", "-b", "main")
	base := commit("x.txt", "one\n")
	a := commit("x.txt", "from a\n")
	run("checkout", "-q", "-b", "b", base)
	b := commit("x.txt", "from b\n")
	run("checkout", "-q", "-b", "c", base)
	c := commit("y.txt", "apart\n")
	if files, ok := MergeConflict(dir, a, b); !ok || len(files) != 1 || files[0] != "x.txt" {
		t.Fatalf("a and b: %v probed %v", files, ok)
	}
	if files, ok := MergeConflict(dir, a, c); !ok || files != nil {
		t.Fatalf("a and c merge cleanly: %v probed %v", files, ok)
	}
	if _, ok := MergeConflict(dir, a, strings.Repeat("e", 40)); ok {
		t.Fatal("a commit the checkout lacks was probed")
	}
	if _, ok := MergeConflict("", a, b); ok {
		t.Fatal("no checkout was probed")
	}
}
