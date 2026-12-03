package mcpserver

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// The server holds finished tasks slim, but a tool that names one reads it
// whole: its brief shows the evidence and comments, and a reply to one of
// its comments is not refused for want of the comment, after a refold has
// slimmed it again too.
func TestAFinishedTaskNamedByAToolReadsWhole(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	if _, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: "t1", Text: "ran the suite", Ref: "commit:abcdef1"}, 200); err != nil {
		t.Fatal(err)
	}
	c, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindComment, Task: "t1", Text: "why this way?"}, 201)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Close(f.planner, "t1", "wontdo", "not needed", f.keys, 202); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	for round := 0; round < 2; round++ {
		got := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"}))
		if !strings.Contains(got, "ran the suite") || !strings.Contains(got, "why this way?") {
			t.Fatalf("round %d: the finished task's brief is not whole:\n%s", round, got)
		}
		// A write elsewhere refolds, and t1 is slim again.
		if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t2", "text": "moving on"}); r.IsError {
			t.Fatal(body(r))
		}
	}
	if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "text": "it was not needed", "reply_to": c}); r.IsError {
		t.Fatalf("a reply on a finished task was refused: %s", body(r))
	}
}

// A server keeps finished tasks slim between calls.
func TestAServerHoldsFinishedTasksSlim(t *testing.T) {
	f := newFixture(t, "t1")
	if err := f.repo.Close(f.planner, "t1", "wontdo", "not needed", f.keys, 202); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Repo: f.repo, Signer: f.worker, Now: func() int64 { return 1000 },
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock() // the server's first read runs in the background under it
	st, err := srv.readLocked()
	srv.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if tk := st.Tasks["t1"]; tk == nil || !tk.Partial {
		t.Fatalf("t1 = %+v, want it held slim", tk)
	}
}

// An export over MCP counts a finished task's evidence and comments as a
// full fold does, though the server holds that task slim.
func TestAnExportCountsAFinishedTasksWholeRecord(t *testing.T) {
	f := newFixture(t, "t1")
	if _, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: "t1", Text: "ran the suite", Ref: "commit:abcdef1"}, 200); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Close(f.planner, "t1", "wontdo", "not needed", f.keys, 202); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	got := body(call(t, cs, "tafereel_export", map[string]any{"status": "closed"}))
	if !strings.Contains(got, `"evidence":1`) {
		t.Fatalf("the export does not count t1's evidence:\n%s", got)
	}
}
