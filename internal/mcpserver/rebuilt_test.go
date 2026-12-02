package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A server whose executable is rebuilt after it starts says so on every
// tool result after that, naming the file and that a restart picks it up;
// before the rebuild, and with the check off, results carry no such note.
func TestAServerWhoseBinaryIsRebuiltSaysSoOnEveryResult(t *testing.T) {
	f := newFixture(t, "t1")
	f.binary = filepath.Join(t.TempDir(), "tafereel")
	if err := os.WriteFile(f.binary, []byte("old build"), 0o755); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	const note = "was rebuilt at"
	if got := body(call(t, cs, "tafereel_pulse", nil)); strings.Contains(got, note) {
		t.Fatalf("unchanged binary, yet: %s", got)
	}
	// Same size, later time: a rebuild that happens to keep the size.
	later := time.Now().Add(time.Minute)
	if err := os.WriteFile(f.binary, []byte("new build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f.binary, later, later); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"tafereel_pulse", "tafereel_brief"} {
		got := body(call(t, cs, tool, map[string]any{"task": "t1"}))
		if !strings.Contains(got, f.binary+" "+note) || !strings.Contains(got, "until the session restarts") {
			t.Errorf("%s after a rebuild lacks the note: %s", tool, got)
		}
	}
	// Same time, new size.
	start := time.Now().Add(-time.Hour)
	if err := os.Chtimes(f.binary, start, start); err != nil {
		t.Fatal(err)
	}
	g := newFixture(t, "t1")
	g.binary = f.binary
	cs2, _ := connect(t, g)
	if err := os.WriteFile(f.binary, []byte("a longer new build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f.binary, start, start); err != nil {
		t.Fatal(err)
	}
	if got := body(call(t, cs2, "tafereel_pulse", nil)); !strings.Contains(got, note) {
		t.Errorf("a rebuild that kept the time but not the size went unnoticed: %s", got)
	}
	// Missing at start, there later: nothing to compare with, so no note.
	gone := newFixture(t, "t1")
	gone.binary = filepath.Join(t.TempDir(), "absent")
	cs4, _ := connect(t, gone)
	if err := os.WriteFile(gone.binary, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := body(call(t, cs4, "tafereel_pulse", nil)); strings.Contains(got, note) {
		t.Errorf("binary missing at start, yet: %s", got)
	}
	off := newFixture(t, "t1")
	cs3, _ := connect(t, off)
	if got := body(call(t, cs3, "tafereel_pulse", nil)); strings.Contains(got, note) {
		t.Errorf("check off, yet: %s", got)
	}
}
