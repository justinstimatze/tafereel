package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain clears every TAFEREEL_ setting before any test runs, so the
// binaries the tests start never reach the workspace of whoever runs them:
// an agent's own TAFEREEL_SECRET would pin that workspace's roots.
func TestMain(m *testing.M) {
	for _, e := range os.Environ() {
		if name, _, _ := strings.Cut(e, "="); strings.HasPrefix(name, "TAFEREEL_") {
			os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}

func TestTheSuiteIgnoresTheTafereelSettingsOfWhoeverRunsIt(t *testing.T) {
	c := exec.Command(os.Args[0], "-test.run=^TestTheSuiteSeesNoTafereelSetting$", "-test.count=1")
	c.Env = append(os.Environ(), "TAFEREEL_SECRET=tafereel-secret-1:x", "TAFEREEL_AGENT=a@runner")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("a suite run with the runner's TAFEREEL_SECRET set still sees it: %v\n%s", err, out)
	}
}

func TestTheSuiteSeesNoTafereelSetting(t *testing.T) {
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "TAFEREEL_") {
			t.Errorf("%s reached the tests", e[:strings.IndexByte(e, '=')])
		}
	}
}
