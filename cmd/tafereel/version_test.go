package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The release tag baked in at build is what version prints, so a person
// reporting a bug can say which release they run without a source tree.
func TestVersionPrintsTheTagBakedInAtBuild(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "tafereel")
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.buildVersion=v9.8.7", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, arg := range []string{"version", "--version"} {
		out, err := exec.Command(bin, arg).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", arg, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != "tafereel v9.8.7" {
			t.Errorf("%s printed %q, want %q", arg, got, "tafereel v9.8.7")
		}
	}
}
