package mcpserver

import (
	"crypto/ed25519"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A claim's declared scopes reach the lease, and the pulse raises another
// fleet's overlapping lease once, even when the hook (which reads no lease)
// moved the pulse cursor first.
func TestThePulseRaisesAnotherFleetsOverlappingClaimOnceEvenAfterTheHook(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	f.worker = signer("w1@one")
	other := signer("b@two")
	for _, s := range []kernel.Signer{f.worker, other} {
		f.keys[s.Agent] = s.Key.Public().(ed25519.PublicKey)
	}
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1", "ttl": 3600, "scopes": []string{"table:users", "route:/pay"}}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	if _, err := f.repo.Claim(other, "t2", 3600, 900, f.keys, "table:users"); err != nil {
		t.Fatal(err)
	}
	// The hook's pulse moves the shared cursor without looking for tangles.
	dir, err := f.repo.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	st, err := view.OpenStore(dir, f.worker.Agent)
	if err != nil {
		t.Fatal(err)
	}
	now, _, err := f.repo.Tips("refs/tafereel/")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTips(now); err != nil {
		t.Fatal(err)
	}
	want := "tangle: t1 (w1@one) and t2 (b@two) both declared table:users: settle it with b@two"
	if got := body(call(t, cs, "tafereel_pulse", nil)); strings.Count(got, "tangle:") != 1 || !strings.Contains(got, want) {
		t.Fatalf("first pulse:\n%s", got)
	}
	// The second pulse shows the tangle notes this agent just wrote, as any
	// write of its own, but never the tangle again.
	if got := body(call(t, cs, "tafereel_pulse", nil)); strings.Contains(got, "tangle:") {
		t.Fatalf("second pulse raised it again:\n%s", got)
	}
}

// A tangle leaves one note on each side's task naming the other, written by
// whichever fleet's pulse raises it first, so it outlasts that fleet's
// lease; a comment on either task then shows in the other task's brief.
func TestATangleNotesBothTasksOnceAndARepliesReachTheOtherFleetsBrief(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	f.worker = signer("a@one")
	clock := int64(1000)
	f.now = func() int64 { return clock }
	fb := f
	fb.worker = signer("b@two")
	for _, s := range []kernel.Signer{f.worker, fb.worker} {
		f.keys[s.Agent] = s.Key.Public().(ed25519.PublicKey)
	}
	a, _ := connect(t, f)
	b, _ := connect(t, fb)
	if r := call(t, b, "tafereel_claim", map[string]any{"task": "t2", "ttl": 3600, "scopes": []string{"table:users"}}); r.IsError {
		t.Fatalf("b claim: %s", body(r))
	}
	call(t, b, "tafereel_pulse", nil) // b has looked before a arrives
	clock += 60
	if r := call(t, a, "tafereel_claim", map[string]any{"task": "t1", "ttl": 3600, "scopes": []string{"table:users"}}); r.IsError {
		t.Fatalf("a claim: %s", body(r))
	}
	if got := body(call(t, a, "tafereel_pulse", nil)); !strings.Contains(got, "tangle: t1") || strings.Contains(got, "not written") {
		t.Fatalf("a's pulse:\n%s", got)
	}
	clock += 60
	if r := call(t, a, "tafereel_release", map[string]any{"handoff": "stopped before touching users"}); r.IsError {
		t.Fatalf("a release: %s", body(r))
	}
	if got := body(call(t, b, "tafereel_pulse", nil)); !strings.Contains(got, "tangle: t2") || strings.Contains(got, "not written") {
		t.Fatalf("b's pulse after a released:\n%s", got)
	}
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	for task, other := range map[string]string{"t1": "t2", "t2": "t1"} {
		n := 0
		for _, c := range st.Tasks[task].Comments {
			if strings.HasPrefix(c.Text, view.TanglePrefix) {
				n++
				if !strings.HasPrefix(c.Text, view.TanglePrefix+other+" ") {
					t.Fatalf("%s's note names the wrong task: %q", task, c.Text)
				}
			}
		}
		if n != 1 {
			t.Fatalf("%s carries %d tangle notes, want 1", task, n)
		}
	}
	if r := call(t, b, "tafereel_comment", map[string]any{"task": "t2", "text": "taking users first; hold off"}); r.IsError {
		t.Fatalf("b comment: %s", body(r))
	}
	if got := body(call(t, a, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(got, "taking users first") {
		t.Fatalf("b's reply on t2 missing from t1's brief:\n%s", got)
	}
	if r := call(t, a, "tafereel_comment", map[string]any{"task": "t1", "text": "fine, after you"}); r.IsError {
		t.Fatalf("a comment: %s", body(r))
	}
	if got := body(call(t, b, "tafereel_brief", map[string]any{"task": "t2"})); !strings.Contains(got, "fine, after you") {
		t.Fatalf("a's reply on t1 missing from t2's brief:\n%s", got)
	}
}

// codeRepo makes a code checkout whose two branches change the same line of
// x.txt; it returns their common base and both tips.
func codeRepo(t *testing.T) (dir, base, a, b string) {
	t.Helper()
	dir = t.TempDir()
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
	base = commit("x.txt", "one\n")
	a = commit("x.txt", "from a\n")
	run("checkout", "-q", "-b", "other", base)
	b = commit("x.txt", "from b\n")
	return dir, base, a, b
}

// Two fleets declare the same scope and their newest cited commits change
// the same line, each after citing their clean common base. Each fleet's pulse names the file they conflict in, and so
// does the note on each task; it is a note, not a refusal.
func TestTwoLeasesWhoseBranchesConflictShowTheConflictInBothPulses(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	code, base, ca, cb := codeRepo(t)
	f.code = code
	f.worker = signer("a@one")
	fb := f
	fb.worker = signer("b@two")
	for _, s := range []kernel.Signer{f.worker, fb.worker} {
		f.keys[s.Agent] = s.Key.Public().(ed25519.PublicKey)
	}
	a, _ := connect(t, f)
	b, _ := connect(t, fb)
	call(t, b, "tafereel_pulse", nil) // b has looked before a arrives
	for _, side := range []struct {
		cs     *mcp.ClientSession
		task   string
		commit string
	}{{b, "t2", cb}, {a, "t1", ca}} {
		if r := call(t, side.cs, "tafereel_claim", map[string]any{"task": side.task, "ttl": 3600, "scopes": []string{"table:users"}}); r.IsError {
			t.Fatalf("claim %s: %s", side.task, body(r))
		}
		// An older citation of the base, which merges cleanly with either
		// side: the probe takes each task's newest.
		for _, c := range []string{base, side.commit} {
			if r := call(t, side.cs, "tafereel_evidence", map[string]any{"text": "wrote it", "ref": "commit:" + c}); r.IsError {
				t.Fatalf("evidence %s: %s", side.task, body(r))
			}
		}
	}
	const want = "their newest commits conflict in x.txt (git merge-tree)"
	for name, cs := range map[string]*mcp.ClientSession{"a": a, "b": b} {
		if got := body(call(t, cs, "tafereel_pulse", nil)); !strings.Contains(got, "tangle:") || !strings.Contains(got, want) {
			t.Fatalf("%s's pulse:\n%s", name, got)
		}
	}
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"t1", "t2"} {
		noted := false
		for _, c := range st.Tasks[task].Comments {
			noted = noted || strings.HasPrefix(c.Text, view.TanglePrefix) && strings.Contains(c.Text, want)
		}
		if !noted {
			t.Fatalf("%s's tangle note does not name the conflict: %+v", task, st.Tasks[task].Comments)
		}
	}
}
