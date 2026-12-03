package gate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A pr: citation reaches gh only as a pull request reference after "--",
// so a citation such as pr:--web or pr:-Rattacker/x never becomes a flag.
func TestAPRCitationNeverReachesGhAsAFlag(t *testing.T) {
	for _, ref := range []string{"--web", "-R", "-Rattacker/x#1", "12 --web", "a/b#1 --web", "a/b#-1", "https://github.com/a/b/pull/1/../../x", "a/b#1#2"} {
		if args, err := prViewArgs(ref); err == nil {
			t.Errorf("%q passed as %q", ref, args)
		}
	}
	for ref, want := range map[string][]string{
		"12":                             {"pr", "view", "--json", "mergedAt", "--jq", ".mergedAt != null", "--", "12"},
		"o/r#12":                         {"pr", "view", "-R", "o/r", "--json", "mergedAt", "--jq", ".mergedAt != null", "--", "12"},
		"https://github.com/o/r/pull/12": {"pr", "view", "--json", "mergedAt", "--jq", ".mergedAt != null", "--", "https://github.com/o/r/pull/12"},
	} {
		got, err := prViewArgs(ref)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q %v, want %q", ref, got, err, want)
		}
	}
}

// gh, asked whether a cited pull request merged, never sees tafereel's
// secrets.
func TestGhAskedAboutACitedPRSeesNoneOfTafereelsSecrets(t *testing.T) {
	bin, code := t.TempDir(), t.TempDir()
	out := filepath.Join(bin, "env")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nenv > "+out+"\necho true\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TAFEREEL_GITHUB_TOKEN", "sekrit-github")
	t.Setenv("LINEAR_API_KEY", "sekrit-linear")
	if merged, err := (Gate{CodeRoot: code}).forgePRMerged("12"); err != nil || !merged {
		t.Fatalf("fake gh: %v %v", merged, err)
	}
	env, _ := os.ReadFile(out)
	if !strings.Contains(string(env), "PATH=") || strings.Contains(string(env), "sekrit") {
		t.Fatalf("gh's environment:\n%s", env)
	}
}
