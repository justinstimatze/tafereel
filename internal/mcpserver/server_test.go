package mcpserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"github.com/justinstimatze/tafereel/internal/view"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

type fixture struct {
	repo    kernel.Repo
	planner kernel.Signer
	worker  kernel.Signer
	keys    kernel.Keys
	auth    kernel.Auth  // the server's policy; nil serves under keys
	code    string       // CodeRoot for the server; "" leaves the path check off
	binary  string       // Binary for the server; "" leaves the rebuild check off
	now     func() int64 // the server's clock; nil stops it at 1000
}

func signer(agent string) kernel.Signer {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	return kernel.Signer{Agent: agent, Key: k}
}

func newFixture(t *testing.T, tasks ...string) fixture {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	f := fixture{repo: kernel.Repo{Dir: dir}, planner: signer("planner"), worker: signer("w1"), keys: kernel.Keys{}}
	for _, s := range []kernel.Signer{f.planner, f.worker} {
		f.keys[s.Agent] = s.Key.Public().(ed25519.PublicKey)
	}
	for _, id := range tasks {
		e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: id, Sections: map[string]string{
			"spec": "do " + id, "done-when": "- [ ] " + id + " works",
		}}
		if _, err := f.repo.Append(f.planner, 0, e, 99); err != nil {
			t.Fatal(err)
		}
		if err := f.repo.MakeReady(f.keys, f.planner, id, "", 0, 100); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// connect starts a server for the worker and a client on in-memory
// transports, counting tool-list-changed notifications.
func connect(t *testing.T, f fixture) (*mcp.ClientSession, *atomic.Int32) {
	t.Helper()
	now := f.now
	if now == nil {
		now = func() int64 { return 1000 }
	}
	srv, err := New(Config{Repo: f.repo, Signer: f.worker, Now: now, CodeRoot: f.code, Binary: f.binary,
		Auth: func() (kernel.Auth, error) {
			if f.auth != nil {
				return f.auth, nil
			}
			return f.keys, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	// The first fold runs in the background and writes into the repo; a
	// test that never waits on it (a resource read) must not end with it
	// still writing, or removing the temp dir races it.
	t.Cleanup(func() { srv.mu.Lock(); srv.mu.Unlock() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	changed := &atomic.Int32{}
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed.Add(1) },
	})
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, changed
}

func tools(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	return names
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error %v (tool failures must come back as results)", name, err)
	}
	return res
}

func body(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// A worker that claims a task is shown, and held to, that task's narrow menu:
// writes to other tasks and other verbs are refused on call whatever the
// client cached, reads of any task stay so it can survey the queue,
// its writes carry the lease's fence, and releasing restores the full menu.
func TestHoldingALeaseNarrowsTheMenuAndIsEnforcedOnCall(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	cs, changed := connect(t, f)
	if got := tools(t, cs); len(got) != len(full) {
		t.Fatalf("free agent sees %v, want the full menu", got)
	}
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	want := append([]string{}, narrow...)
	sort.Strings(want)
	if got := tools(t, cs); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("holder sees %v, want %v", got, want)
	}
	// The SDK debounces list-changed by 10 ms; give it a second.
	for deadline := time.Now().Add(time.Second); changed.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if changed.Load() == 0 {
		t.Fatal("no tools/list_changed notification when the menu narrowed")
	}
	// Off-menu verbs are gone: a client that cached the full list is refused.
	for _, tool := range []string{"tafereel_claim", "tafereel_next", "tafereel_file", "tafereel_refine"} {
		_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"task": "t2"}})
		if err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("%s while holding t1 was not refused: %v", tool, err)
		}
	}
	// On-menu verbs aimed at another task are refused with the reason.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"tafereel_patch", map[string]any{"task": "t2", "section": "spec", "text": "x", "base": ""}},
		{"tafereel_renew", map[string]any{"task": "t2"}},
	} {
		r := call(t, cs, tc.tool, tc.args)
		if !r.IsError || !strings.Contains(body(r), "you hold the lease on t1") {
			t.Fatalf("%s %v while holding t1: %q", tc.tool, tc.args, body(r))
		}
	}
	// Closing out another task (verifying it, adding its evidence, answering
	// on it) takes nothing over: those reach the gate, which judges each on
	// its own rules, not on the lease held here.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"tafereel_evidence", map[string]any{"task": "t2", "text": "merged"}},
		{"tafereel_verify", map[string]any{"task": "t2"}},
		{"tafereel_comment", map[string]any{"task": "t2", "text": "seen"}},
	} {
		if r := call(t, cs, tc.tool, tc.args); strings.Contains(body(r), "you hold the lease on t1") {
			t.Fatalf("%s on t2 was refused for the lease on t1: %q", tc.tool, body(r))
		}
	}
	// Reads survey the rest of the workspace.
	if r := call(t, cs, "tafereel_brief", map[string]any{"task": "t2"}); r.IsError || !strings.Contains(body(r), "t2") {
		t.Fatalf("brief of t2 while holding t1: %q", body(r))
	}
	if r := call(t, cs, "tafereel_backlog", map[string]any{}); r.IsError {
		t.Fatalf("backlog while holding t1: %q", body(r))
	}
	r := call(t, cs, "tafereel_evidence", map[string]any{"text": "go test ./... passed", "ref": "commit:3f2a9c1"})
	if r.IsError {
		t.Fatalf("evidence: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{})); !strings.Contains(b, "[commit:3f2a9c1]") {
		t.Fatalf("brief lost the evidence ref: %q", b)
	}
	var w WriteOut
	raw, _ := json.Marshal(r.StructuredContent)
	if err := json.Unmarshal(raw, &w); err != nil || w.Fence != 1 || w.ID == "" {
		t.Fatalf("evidence did not carry the lease's fence: %s", raw)
	}
	if r := call(t, cs, "tafereel_release", map[string]any{"handoff": "evidence attached; verify p99"}); r.IsError {
		t.Fatalf("release: %s", body(r))
	} else if !strings.Contains(body(r), "tafereel_next and tafereel_claim are offered again") {
		t.Fatalf("release did not say the full menu is back: %s", body(r))
	}
	if got := tools(t, cs); len(got) != len(full) {
		t.Fatalf("after release sees %v, want the full menu back", got)
	}
}

// A pulse over MCP says what moved once, then one line saying nothing moved.
func TestAnUnchangedPulseSaysNothingMoved(t *testing.T) {
	cs, _ := connect(t, newFixture(t, "t1"))
	if r := call(t, cs, "tafereel_pulse", nil); !strings.Contains(body(r), "t1: none -> ready") {
		t.Fatalf("first pulse: %q", body(r))
	}
	if r := call(t, cs, "tafereel_pulse", nil); body(r) != QuietPulse || r.IsError {
		t.Fatalf("unchanged pulse: %q", body(r))
	}
}

// Kernel refusals reach the agent as tool results with the reason and the
// next call to make, never as protocol errors, and a missing required
// argument is refused by the schema.
func TestRefusalsAreToolResultsWithReasons(t *testing.T) {
	cs, _ := connect(t, newFixture(t, "t1"))
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "nope"}); !r.IsError || !strings.Contains(body(r), "not ready") || !strings.Contains(body(r), "next: tafereel_next") {
		t.Fatalf("claim of an unready task: %q", body(r))
	}
	if r := call(t, cs, "tafereel_release", map[string]any{"task": "t1", "handoff": ""}); !r.IsError {
		t.Fatal("release with an empty handoff was not refused")
	}
	if r := call(t, cs, "tafereel_brief", nil); !r.IsError || !strings.Contains(body(r), "task is required") {
		t.Fatalf("brief with no task and no lease: %q", body(r))
	}
}

// Reads over MCP are the same capped renderings as the CLI, omitted included.
func TestBriefOverMCPNamesWhatItCut(t *testing.T) {
	f := newFixture(t)
	e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "big", Sections: map[string]string{
		"spec": strings.Repeat("a long spec. ", 800), "done-when": "- [ ] it works",
	}}
	if _, err := f.repo.Append(f.planner, 0, e, 0); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	r := call(t, cs, "tafereel_brief", map[string]any{"task": "big"})
	if r.IsError || !strings.Contains(body(r), "omitted: section spec:") || !strings.Contains(body(r), "- [ ] it works") {
		t.Fatalf("brief: %q", body(r))
	}
	if r := call(t, cs, "tafereel_diff", map[string]any{"task": "big"}); len(r.Content) != 0 {
		t.Fatalf("diff right after brief is not empty: %q", body(r))
	}
}

// Tool calls answer from this clone without waiting on the network, so a
// claim can come from a clone that has not heard another clone's claim. It
// loses at the push, and the agent is told the task is not ready, never a
// bare "moved since read" it would have to interpret.
func TestStaleClaimIsNotReady(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "--bare", root+"/origin")
	for _, c := range []string{"a", "b"} {
		git("init", "-q", "--bare", root+"/"+c)
		git("-C", root+"/"+c, "remote", "add", "origin", root+"/origin")
	}
	f := newFixture(t)
	f.repo = kernel.OpenRepo(root + "/a")
	b := kernel.OpenRepo(root + "/b")
	other := signer("w2")
	f.keys[other.Agent] = other.Key.Public().(ed25519.PublicKey)
	e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "x", "done-when": "- [ ] x"}}
	if _, err := f.repo.Append(f.planner, 0, e, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.MakeReady(f.keys, f.planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Claim(other, "t1", 300, 101, f.keys); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	res := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"})
	if !res.IsError || strings.Contains(body(res), "moved since read") || !strings.Contains(body(res), "not ready") {
		t.Fatalf("stale claim: error %v %q", res.IsError, body(res))
	}
}

// The server keeps its clone current on its own, every SyncEvery, so a tool
// call that never waits on the network still hears other clones.
func TestSyncLoopHearsOtherClones(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "--bare", root + "/origin"},
		{"init", "-q", "--bare", root + "/a"}, {"-C", root + "/a", "remote", "add", "origin", root + "/origin"},
		{"init", "-q", "--bare", root + "/b"}, {"-C", root + "/b", "remote", "add", "origin", root + "/origin"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	f := newFixture(t)
	a, b := kernel.OpenRepo(root+"/a"), kernel.OpenRepo(root+"/b")
	srv, err := New(Config{Repo: a, Signer: f.worker, SyncEvery: 20 * time.Millisecond,
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { srv.syncLoop(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }() // before TempDir cleanup removes the clones under a running fetch
	if err := b.MakeReady(f.keys, f.planner, "t5", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		tips, _, _ := a.Tips(kernel.ReadyPrefix)
		if tips[kernel.ReadyPrefix+"t5"] != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the sync loop never brought b's write to a")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A filing past its objective's budget is refused before it is written, with
// the reason, rather than written and silently dropped by the fold.
func TestFilingPastBudgetIsRefused(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.WriteObjective(f.planner, "o", kernel.Objective{V: 1, Title: "o", Budget: 1}, f.keys, 0); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	file := func(task string) *mcp.CallToolResult {
		return call(t, cs, "tafereel_file", map[string]any{"task": task, "objective": "o", "sections": map[string]string{"spec": "x", "done-when": "- [ ] go test ./..."}})
	}
	if res := file("t2"); res.IsError {
		t.Fatalf("first filing: %s", body(res))
	}
	res := file("t3")
	if !res.IsError || !strings.Contains(body(res), "over budget") {
		t.Fatalf("filing past budget: error %v %q", res.IsError, body(res))
	}
	if st, _, _ := kernel.NewReader(f.repo, f.keys).Read(); st.Tasks["t3"] != nil || len(st.Orphans) != 0 {
		t.Fatalf("refused filing was written: %+v", st.Orphans)
	}
}

// A planner refines from MCP alone: a filed task with a done-when is made
// ready under its objective and one without is refused, the backlog lists
// the open tasks, a close cancels one with its reason, and the next backlog
// no longer lists it. Unready takes a ready task back out of the queue,
// still open.
func TestRefiningFromMCP(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	f.worker = f.planner // the fixture's keys allow every role
	if _, err := f.repo.WriteObjective(f.planner, "o", kernel.Objective{V: 1, Title: "o"}, f.keys, 0); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	b := body(call(t, cs, "tafereel_backlog", map[string]any{}))
	if !strings.Contains(b, "2 open (2 ready") || !strings.Contains(b, "t1 ready") {
		t.Fatalf("backlog %q", b)
	}
	call(t, cs, "tafereel_file", map[string]any{"task": "t8", "objective": "o", "sections": map[string]string{"spec": "x", "done-when": "- [ ] go test ./..."}})
	call(t, cs, "tafereel_file", map[string]any{"task": "t9", "sections": map[string]string{"spec": "x"}})
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t8", "action": "ready", "priority": 3}); res.IsError {
		t.Fatalf("ready: %s", body(res))
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t9", "action": "ready"}); !res.IsError {
		t.Fatal("a task with no done-when was made ready")
	}
	if b := body(call(t, cs, "tafereel_backlog", map[string]any{})); !strings.Contains(b, "t8 ready obj=o") || !strings.Contains(b, "ready {task, priority}") {
		t.Fatalf("backlog after ready %q", b)
	}
	call(t, cs, "tafereel_refine", map[string]any{"task": "t8", "action": "close", "outcome": "obsolete", "why": "only here to test ready"})
	call(t, cs, "tafereel_refine", map[string]any{"task": "t9", "action": "close", "outcome": "obsolete", "why": "only here to test ready"})
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t1", "action": "close", "outcome": "duplicate", "why": "duplicate of t2"}); res.IsError {
		t.Fatalf("close: %s", body(res))
	}
	if b := body(call(t, cs, "tafereel_backlog", map[string]any{})); strings.Contains(b, "t1 ") || !strings.Contains(b, "1 open") {
		t.Fatalf("backlog after close %q", b)
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t2", "action": "close", "outcome": "wontdo", "why": ""}); !res.IsError {
		t.Fatal("close with no reason accepted")
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t2", "action": "prioritize", "priority": 7}); res.IsError {
		t.Fatalf("prioritize: %s", body(res))
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t2", "action": "retarget", "objective": "later"}); res.IsError {
		t.Fatalf("retarget: %s", body(res))
	}
	if b := body(call(t, cs, "tafereel_backlog", map[string]any{})); !strings.Contains(b, "t2 ready obj=later") || !strings.Contains(b, "objective later: 1 open, but no such objective") {
		t.Fatalf("backlog after retarget %q", b)
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t2", "action": "unready"}); res.IsError {
		t.Fatalf("unready: %s", body(res))
	}
	if b := body(call(t, cs, "tafereel_backlog", map[string]any{})); strings.Contains(b, "t2 ready") || !strings.Contains(b, "t2 ") {
		t.Fatalf("backlog after unready %q", b)
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t2", "action": "unready"}); !res.IsError {
		t.Fatal("a task not in the queue was taken out of it")
	}
	if res := call(t, cs, "tafereel_refine", map[string]any{"task": "t2", "action": "delete"}); !res.IsError {
		t.Fatal("unknown action accepted")
	}
}

// A filing that names a missing objective, task or path is refused with
// every reason in one reply, and nothing is written.
func TestFilingThatNamesMissingThingsIsRefused(t *testing.T) {
	f := newFixture(t)
	code := t.TempDir()
	if err := os.WriteFile(filepath.Join(code, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.code = code
	cs, _ := connect(t, f)
	res := call(t, cs, "tafereel_file", map[string]any{"task": "t9", "objective": "ghost", "sections": map[string]string{
		"spec": "x", "done-when": "go test", "related": "t404", "scope": "main.go\nmissing.go"}})
	b := body(res)
	for _, want := range []string{"objective ghost", "related task t404", "scope path missing.go"} {
		if !res.IsError || !strings.Contains(b, want) {
			t.Fatalf("error %v, reply %q lacks %q", res.IsError, b, want)
		}
	}
	if strings.Contains(b, "main.go does not") {
		t.Fatalf("an existing path was reported missing: %q", b)
	}
	if st, _, _ := kernel.NewReader(f.repo, f.keys).Read(); st.Tasks["t9"] != nil {
		t.Fatal("a refused filing was written")
	}
}

// Over MCP, evidence citing a commit the checkout lacks is refused, its
// next step says to push the commit (the check fetched already), and nothing
// is written.
func TestEvidenceCitingAMissingCommitIsRefusedOverMCPSayingToPushIt(t *testing.T) {
	f := newFixture(t, "t1")
	f.code = t.TempDir()
	if out, err := exec.Command("git", "init", "-q", f.code).CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	r := call(t, cs, "tafereel_evidence", map[string]any{"text": "tests pass", "ref": "commit:3f2a9c1deadbeef"})
	if !r.IsError || !strings.Contains(body(r), "commit 3f2a9c1deadbeef is not in the checkout") {
		t.Fatalf("made-up commit: error %v %q", r.IsError, body(r))
	}
	if b := body(r); !strings.Contains(b, "next: push the commit and retry (tafereel already fetched origin") || strings.Contains(b, "cite as kind:value") {
		t.Fatalf("the next step for a missing commit: %q", b)
	}
	if st, _, _ := kernel.NewReader(f.repo, f.keys).Read(); len(st.Tasks["t1"].Evidence) != 0 {
		t.Fatal("refused evidence was written")
	}
}

// The brief over MCP ends with the tip hash of the state it was folded
// from, the same one the reader computed.
func TestBriefOverMCPCarriesTheTipItWasFoldedFrom(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil || st.Tip == "" {
		t.Fatalf("reader set no tip: %q %v", st.Tip, err)
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})); !strings.HasSuffix(b, "tip "+st.Tip[:12]+"\n") {
		t.Fatalf("brief does not end with tip %s: %q", st.Tip[:12], b)
	}
}

// tafereel_log reads the page its from names.
func TestLogOverMCPStartsAtTheEntryItIsGiven(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if b := body(call(t, cs, "tafereel_log", map[string]any{"task": "t1", "from": 1})); !strings.Contains(b, "(entries 1-1 are on earlier pages)") {
		t.Fatalf("from 1 ignored: %q", b)
	}
}

// A write on a task that moved since the agent's last read carries back
// what it missed, once; a verify on a stale read is refused with it, and the
// retry is no longer refused for staleness.
func TestWriteOnAMovedTaskCarriesWhatTheAgentMissed(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})
	missed := func(r *mcp.CallToolResult) string {
		raw, _ := json.Marshal(r.StructuredContent)
		var out struct{ Missed string }
		json.Unmarshal(raw, &out)
		return out.Missed
	}
	if _, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: "t1", Text: "planner says the API changed"}, 0); err != nil {
		t.Fatal(err)
	}
	r := call(t, cs, "tafereel_evidence", map[string]any{"text": "tests pass"})
	if r.IsError || !strings.Contains(missed(r), "planner says the API changed") {
		t.Fatalf("write did not carry the missed handoff: %v %q", r.IsError, missed(r))
	}
	if r := call(t, cs, "tafereel_evidence", map[string]any{"text": "still pass"}); missed(r) != "" && strings.Contains(missed(r), "planner says") {
		t.Fatalf("the same miss was pushed twice: %q", missed(r))
	}
	if r := call(t, cs, "tafereel_release", map[string]any{"handoff": "done for now"}); r.IsError {
		t.Fatalf("release: %s", body(r))
	}
	call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})
	if _, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: "t1", Text: "one more change"}, 0); err != nil {
		t.Fatal(err)
	}
	if r := call(t, cs, "tafereel_verify", map[string]any{"task": "t1"}); !r.IsError || !strings.Contains(body(r), "moved since your last read") || !strings.Contains(body(r), "one more change") {
		t.Fatalf("stale verify: error %v %q", r.IsError, body(r))
	}
	if r := call(t, cs, "tafereel_verify", map[string]any{"task": "t1"}); strings.Contains(body(r), "moved since your last read") {
		t.Fatalf("retry after reading the miss still refused as stale: %q", body(r))
	}
}

// A write over MCP waits on the clone, then reaches the remote within
// FlushAfter in one push, with no sync tick needed.
func TestMCPWritesReachTheRemoteAfterOneFlush(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "--bare", root + "/origin"},
		{"init", "-q", "--bare", root + "/a"}, {"-C", root + "/a", "remote", "add", "origin", root + "/origin"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	old := kernel.FlushAfter
	kernel.FlushAfter = 2 * time.Second // longer than a write takes on a loaded host, so "not yet" is real
	t.Cleanup(func() { kernel.FlushAfter = old })
	f := newFixture(t)
	a := kernel.OpenRepo(root + "/a")
	srv, err := New(Config{Repo: a, Signer: f.worker, SyncEvery: time.Hour, Now: func() int64 { return 1000 },
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := call(t, cs, "tafereel_file", map[string]any{"task": "t9", "sections": map[string]string{"spec": "x"}}); r.IsError {
		t.Fatalf("file: %s", body(r))
	}
	remote := func() string {
		out, _ := exec.Command("git", "-C", root+"/origin", "for-each-ref", "--format=%(objectname)", "refs/tafereel/lanes/").Output()
		return strings.TrimSpace(string(out))
	}
	if remote() != "" {
		t.Fatal("the write was pushed at once, not batched")
	}
	deadline := time.Now().Add(15 * time.Second) // a loaded suite slows local pushes; latency is not the contract
	// The ref lands on the remote a moment before the flusher clears its
	// pending flag, so wait for both.
	for remote() == "" || a.Pending() {
		if time.Now().After(deadline) {
			t.Fatalf("after %s: on the remote %v, still pending %v", 15*time.Second, remote() != "", a.Pending())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// An agent building a view reads the workspace over MCP as JSON that parses
// against the export's shape, with lease state joined in and the limit's
// cut counted.
func TestExportOverMCPIsJSONAViewCanBuildOn(t *testing.T) {
	f := newFixture(t, "t1", "t2", "t3")
	cs, _ := connect(t, f)
	var ex view.Export
	if err := json.Unmarshal([]byte(body(call(t, cs, "tafereel_export", map[string]any{}))), &ex); err != nil {
		t.Fatal(err)
	}
	if ex.Schema != view.ExportSchema || ex.Tip == "" || len(ex.Tasks) != 3 || ex.Omitted != 0 || ex.Tasks[0].Status != "ready" {
		t.Fatalf("export %+v", ex)
	}
	var cut view.Export
	json.Unmarshal([]byte(body(call(t, cs, "tafereel_export", map[string]any{"limit": 1}))), &cut)
	if len(cut.Tasks) != 1 || cut.Omitted != 2 {
		t.Fatalf("limit 1: %d tasks, omitted %d", len(cut.Tasks), cut.Omitted)
	}
	if res := call(t, cs, "tafereel_export", map[string]any{"since": "last week"}); !res.IsError || !strings.Contains(body(res), "14d") {
		t.Fatalf("a since it cannot read should say what it wants: %s", body(res))
	}
}

// Over MCP an export takes where, a field filter, and refuses a field that
// is not one before reading anything.
func TestMCPExportFiltersByFieldValues(t *testing.T) {
	cs, _ := connect(t, newFixture(t, "t1", "t2"))
	n := func(where map[string]any) int {
		var ex view.Export
		json.Unmarshal([]byte(body(call(t, cs, "tafereel_export", map[string]any{"where": where}))), &ex)
		return len(ex.Tasks)
	}
	if a, b := n(map[string]any{"priority": "none"}), n(map[string]any{"priority": "high"}); a != 2 || b != 0 {
		t.Fatalf("priority none kept %d, high kept %d", a, b)
	}
	if res := call(t, cs, "tafereel_export", map[string]any{"where": map[string]any{"colour": "red"}}); !res.IsError || !strings.Contains(body(res), `"colour" is not a field`) {
		t.Fatalf("a field that is not one: %s", body(res))
	}
}

// Asked for no limit, an MCP export stops at ExportLimit and counts the rest,
// so a large workspace never floods a chat.
func TestMCPExportIsCappedByDefault(t *testing.T) {
	old := ExportLimit
	ExportLimit = 2
	t.Cleanup(func() { ExportLimit = old })
	cs, _ := connect(t, newFixture(t, "t1", "t2", "t3"))
	var ex view.Export
	json.Unmarshal([]byte(body(call(t, cs, "tafereel_export", map[string]any{}))), &ex)
	if len(ex.Tasks) != 2 || ex.Omitted != 1 {
		t.Fatalf("%d tasks, omitted %d", len(ex.Tasks), ex.Omitted)
	}
}

// A person's own agent gets the person's surface: reads and objectives, no
// task tools offered or served; an objective change previews and writes
// nothing until it is committed.
func TestPersonalModeReadsAndDraftsThenCommitsObjectives(t *testing.T) {
	f := newFixture(t, "t1")
	desk := signer("desk")
	f.keys[desk.Agent] = desk.Key.Public().(ed25519.PublicKey)
	srv, err := New(Config{Repo: f.repo, Signer: desk, Personal: true, Now: func() int64 { return 1000 },
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "desktop"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{}, personal...)
	sort.Strings(want)
	if got := tools(t, cs); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("personal menu %v, want %v", got, want)
	}
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range list.Tools {
		destructive := tl.Annotations != nil && tl.Annotations.DestructiveHint != nil && *tl.Annotations.DestructiveHint
		if destructive != (tl.Name == "tafereel_objective_commit" || tl.Name == "tafereel_redact") {
			t.Fatalf("%s destructive=%v: only the commit and a redaction should make a host ask the person first", tl.Name, destructive)
		}
	}
	// A person's agent erases a comment's text, and the reply says whose
	// text of what kind on which task is gone; the brief then shows it as
	// redacted.
	said, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "tafereel_comment", Arguments: map[string]any{"task": "t1", "text": "my home address is 1 Rue X"}})
	if err != nil || said.IsError {
		t.Fatalf("comment: %v %v", err, said)
	}
	var w struct{ ID string }
	saidJSON, _ := json.Marshal(said.StructuredContent)
	json.Unmarshal(saidJSON, &w)
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "tafereel_redact", Arguments: map[string]any{"event": w.ID}}); err != nil || res.IsError || !strings.Contains(body(res), "comment on t1") {
		t.Fatalf("redact %s: %v %s", w.ID, err, body(res))
	}
	if res, _ := cs.CallTool(ctx, &mcp.CallToolParams{Name: "tafereel_brief", Arguments: map[string]any{"task": "t1"}}); strings.Contains(body(res), "1 Rue X") || !strings.Contains(body(res), "[redacted]") {
		t.Fatalf("brief after redaction:\n%s", body(res))
	}
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "tafereel_claim", Arguments: map[string]any{"task": "t1"}}); err == nil && !res.IsError {
		t.Fatal("a personal agent claimed a task")
	}
	draftOf := func(b string) string {
		i := strings.LastIndex(b, "draft: ")
		if i < 0 {
			t.Fatalf("no draft id in %q", b)
		}
		return strings.TrimSpace(b[i+len("draft: "):])
	}
	change := map[string]any{"objective": "ship", "title": "Ship v1", "budget": 20}
	dres := call(t, cs, "tafereel_objective_draft", change)
	b := body(dres)
	var dout DraftOut
	raw, _ := json.Marshal(dres.StructuredContent)
	if json.Unmarshal(raw, &dout); dout.Draft == "" || dout.Draft != draftOf(b) || dout.Exists || dout.Objective != "ship" || !strings.Contains(dout.Preview, "budget") {
		t.Fatalf("draft's structured content %s, text %q", raw, b)
	}
	if !strings.Contains(b, "draft: new objective ship") {
		t.Fatalf("preview %q", b)
	}
	if objs, _ := f.repo.Objectives(f.keys); len(objs) != 0 {
		t.Fatalf("a draft was written: %+v", objs)
	}
	id := draftOf(b)
	if res := call(t, cs, "tafereel_objective_commit", map[string]any{"objective": "ship", "title": "Ship v1", "budget": 99, "draft": id}); !res.IsError {
		t.Fatal("a commit that differs from its draft was accepted")
	}
	if res := call(t, cs, "tafereel_objective_commit", map[string]any{"objective": "ship", "title": "Ship v1", "budget": 20}); !res.IsError {
		t.Fatal("a commit with no draft was accepted")
	}
	cres := call(t, cs, "tafereel_objective_commit", map[string]any{"objective": "ship", "title": "Ship v1", "budget": 20, "draft": id})
	if cres.IsError {
		t.Fatalf("commit: %s", body(cres))
	}
	var cout CommitOut
	raw, _ = json.Marshal(cres.StructuredContent)
	if json.Unmarshal(raw, &cout); cout.Version == "" || cout.SignedBy != "desk@casey" && cout.SignedBy == "" || cout.Objective != "ship" {
		t.Fatalf("commit's structured content %s", raw)
	}
	wres := call(t, cs, "tafereel_whoami", map[string]any{})
	var wout WhoamiOut
	raw, _ = json.Marshal(wres.StructuredContent)
	if json.Unmarshal(raw, &wout); wout.State != "no-policy" || wout.Agent == "" || wout.Grant != "" {
		t.Fatalf("whoami's structured content %s", raw)
	}
	if objs, _ := f.repo.Objectives(f.keys); objs["ship"].Title != "Ship v1" || objs["ship"].Budget != 20 {
		t.Fatalf("committed objective %+v", objs)
	}
	b = body(call(t, cs, "tafereel_objective_draft", map[string]any{"objective": "ship", "budget": 30}))
	if !strings.Contains(b, "budget: 20 -> 30") || !strings.Contains(b, `title: "Ship v1" (unchanged)`) {
		t.Fatalf("change preview %q", b)
	}
	stale := draftOf(b)
	if _, err := f.repo.WriteObjective(f.planner, "ship", kernel.Objective{V: 1, Title: "Ship v1", Budget: 25}, f.keys, 1001); err != nil {
		t.Fatal(err)
	}
	if res := call(t, cs, "tafereel_objective_commit", map[string]any{"objective": "ship", "budget": 30, "draft": stale}); !res.IsError || !strings.Contains(body(res), "draft again") {
		t.Fatalf("a draft made before someone else changed the objective was committed: %s", body(res))
	}
	var ex view.Export
	if err := json.Unmarshal([]byte(body(call(t, cs, "tafereel_export", map[string]any{}))), &ex); err != nil || len(ex.Objectives) != 1 {
		t.Fatalf("export from personal mode: %v %+v", err, ex.Objectives)
	}
	if init := cs.InitializeResult(); !strings.Contains(init.Instructions, "tafereel_export") || strings.Contains(init.Instructions, "tafereel_next") {
		t.Fatalf("personal instructions: %q", init.Instructions)
	}
}

// Every tool that takes a task takes its short name too: an agent can
// export, claim and brief ACME-4131 without ever seeing the task id.
func TestToolsTakeAShortNameForTheTask(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	if err := f.repo.ReserveKeys(map[string]string{"ACME-4131": "t2"}); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	if b := body(call(t, cs, "tafereel_export", map[string]any{"tasks": []string{"ACME-4131"}})); !strings.Contains(b, `"id":"t2"`) || strings.Contains(b, `"id":"t1"`) {
		t.Fatalf("export by short name:\n%s", b)
	}
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "ACME-4131"}); r.IsError {
		t.Fatalf("claim by short name: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "ACME-4131"})); !strings.Contains(b, "do t2") {
		t.Fatalf("brief by short name:\n%s", b)
	}
}

// tafereel_fields sets a task's fields by its short name, and the brief
// shows them on one line.
func TestFieldsSetThroughTheToolShowInTheBrief(t *testing.T) {
	f := newFixture(t, "t1")
	if err := f.repo.ReserveKeys(map[string]string{"ACME-9": "t1"}); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	r := call(t, cs, "tafereel_fields", map[string]any{"task": "ACME-9",
		"set": map[string]any{"priority": "high"}, "add": map[string]any{"labels": []string{"ui", "bug"}}})
	if r.IsError {
		t.Fatalf("fields: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "fields: priority high · labels bug, ui") {
		t.Fatalf("brief does not show the fields:\n%s", b)
	}
	if r := call(t, cs, "tafereel_fields", map[string]any{"task": "t1", "set": map[string]any{"priority": "p1"}}); !r.IsError {
		t.Fatal("a malformed priority was accepted")
	}
}

// Holding a lease, the worker marks its own task Done once its Done-when is
// ticked and cited, which ends the lease, and the full menu comes back.
func TestTheHolderMarksItsTaskDoneThroughVerify(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	call(t, cs, "tafereel_brief", map[string]any{})
	if r := call(t, cs, "tafereel_verify", map[string]any{}); !r.IsError || !strings.Contains(body(r), "not ticked") {
		t.Fatalf("Done with an unticked Done-when: %s", body(r))
	}
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	base := st.Tasks["t1"].Sections["done-when"].Current.ID
	if r := call(t, cs, "tafereel_patch", map[string]any{"section": "done-when", "text": "- [x] t1 works · pr:7", "base": base}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, cs, "tafereel_verify", map[string]any{}); r.IsError {
		t.Fatalf("the holder could not mark it Done: %s", body(r))
	}
	if out, _ := exec.Command("git", "--git-dir", f.repo.Dir, "for-each-ref", kernel.ClaimPrefix+"t1").Output(); len(out) > 0 {
		t.Fatal("the lease outlived Done")
	}
}

// tafereel_status moves a task by name: an active name is recorded and
// shows in the export, Done runs every check verify makes, and a status
// that ends the task needs a reason, then closes it with its outcome.
func TestTheStatusToolDispatchesByStage(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_status", map[string]any{"task": "t1", "status": "in review"}); r.IsError {
		t.Fatalf("in review: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "· status In Review") {
		t.Fatalf("the brief does not show the status:\n%s", b)
	}
	if r := call(t, cs, "tafereel_status", map[string]any{"task": "t1", "status": "Shipped"}); !r.IsError || !strings.Contains(body(r), "Backlog, Todo") {
		t.Fatalf("an unknown status was not refused with the workflow: %s", body(r))
	}
	if r := call(t, cs, "tafereel_status", map[string]any{"task": "t1", "status": "Done"}); !r.IsError || !strings.Contains(body(r), "not ticked") {
		t.Fatalf("Done skipped the Done-when check: %s", body(r))
	}
	if r := call(t, cs, "tafereel_status", map[string]any{"task": "t2", "status": "Duplicate"}); !r.IsError || !strings.Contains(body(r), "reason") {
		t.Fatalf("Duplicate without a reason: %s", body(r))
	}
	if r := call(t, cs, "tafereel_status", map[string]any{"task": "t2", "status": "Duplicate", "reason": "same as t1"}); r.IsError {
		t.Fatalf("Duplicate: %s", body(r))
	}
	b := body(call(t, cs, "tafereel_export", map[string]any{"status_name": "In Review"}))
	if !strings.Contains(b, `"id":"t1"`) || strings.Contains(b, `"id":"t2"`) || !strings.Contains(b, `"status_name":"In Review"`) {
		t.Fatalf("export by status name:\n%s", b)
	}
	if b := body(call(t, cs, "tafereel_export", map[string]any{"tasks": []string{"t2"}})); !strings.Contains(b, `"status_name":"Duplicate"`) || !strings.Contains(b, `"closed_as":"duplicate"`) {
		t.Fatalf("t2 did not close as a duplicate:\n%s", b)
	}
}

// A question asked through the tool says its number, shows in the brief
// until answered, and
// an answer to a question the task lacks is refused before it is written.
func TestAQuestionShowsInTheBriefUntilAnswered(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_question", map[string]any{"task": "t1", "text": "Which region?", "to": "casey"}); r.IsError || !strings.Contains(body(r), `"q":"Q1"`) {
		t.Fatalf("asking did not say it was Q1: %s", body(r))
	}
	if r := call(t, cs, "tafereel_question", map[string]any{"task": "t1", "text": "Which zone?"}); r.IsError || !strings.Contains(body(r), `"q":"Q2"`) {
		t.Fatalf("a second question did not say it was Q2: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "open question Q1") || !strings.Contains(b, "to casey") {
		t.Fatalf("brief:\n%s", b)
	}
	if r := call(t, cs, "tafereel_question", map[string]any{"task": "t1", "text": "x", "answers": "Q3"}); !r.IsError || !strings.Contains(body(r), "no question on t1: Q3") {
		t.Fatalf("an answer to Q3 was not refused: %s", body(r))
	}
	for q, a := range map[string]string{"Q1": "us-east", "Q2": "us-east-1a"} {
		if r := call(t, cs, "tafereel_question", map[string]any{"task": "t1", "text": a, "answers": q}); r.IsError {
			t.Fatal(body(r))
		}
	}
	b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"}))
	if strings.Contains(b, "open question") || !strings.Contains(b, "answered questions: 2") {
		t.Fatalf("brief after the answer:\n%s", b)
	}
	st, _, _ := kernel.NewReader(f.repo, f.keys).Read()
	if len(st.Orphans) != 0 {
		t.Fatalf("the refused answer was written: %v", st.Orphans)
	}
}

// Claiming a task that has not started moves it into work, as claiming does
// in Linear; claiming one already in an active status leaves it there; and
// a release undoes the claim's own move, never a later one or another agent's.
func TestClaimingMovesATaskIntoWork(t *testing.T) {
	f := newFixture(t, "t1", "t2", "t3")
	if _, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: "t3", Status: "In Progress"}, 900); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"})
	if r.IsError || !strings.Contains(body(r), `"status":"In Progress"`) {
		t.Fatalf("claim: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{})); !strings.Contains(b, "· status In Progress") {
		t.Fatalf("brief after the claim:\n%s", b)
	}
	call(t, cs, "tafereel_status", map[string]any{"status": "In Review"})
	call(t, cs, "tafereel_release", map[string]any{"handoff": "back"})
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError || strings.Contains(body(r), `"status"`) {
		t.Fatalf("a reclaim moved an active task: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{})); !strings.Contains(b, "· status In Review") {
		t.Fatalf("the reclaim changed the status:\n%s", b)
	}
	// Released straight after the claim, a task goes back to where it was,
	// so a mirror stops reading In Progress; released from review it stays.
	call(t, cs, "tafereel_release", map[string]any{"handoff": "still in review"})
	call(t, cs, "tafereel_claim", map[string]any{"task": "t2"})
	call(t, cs, "tafereel_release", map[string]any{"handoff": "not mine after all"})
	// Someone else's move is not the claim's to undo.
	call(t, cs, "tafereel_claim", map[string]any{"task": "t3"})
	call(t, cs, "tafereel_release", map[string]any{"handoff": "the planner started it"})
	st, _, _ := kernel.NewReader(f.repo, f.keys).Read()
	if got := st.Tasks["t3"].Status; got != "In Progress" {
		t.Fatalf("t3, moved by the planner, is %q after a release", got)
	}
	if got := st.Tasks["t2"].Status; got != "Backlog" {
		t.Fatalf("t2 released straight after its claim is %q, want Backlog", got)
	}
	if got := st.Tasks["t1"].Status; got != "In Review" {
		t.Fatalf("t1 released from review is %q", got)
	}
}

// A comment written through the tool shows in the brief with its mentions
// and reply; a reply to a comment the task lacks is refused before it is
// written; and the tool stays on the narrow menu while a lease is held,
// aimed at the held task alone.
func TestACommentThroughTheToolReachesTheBriefAndSurvivesALease(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "text": "ship it Friday", "mentions": []string{"casey"}}); r.IsError {
		t.Fatal(body(r))
	}
	st, _, _ := kernel.NewReader(f.repo, f.keys).Read()
	cs1 := st.Tasks["t1"].Comments
	if len(cs1) != 1 || cs1[0].Mentions[0] != "casey" {
		t.Fatalf("comments %+v", cs1)
	}
	if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "text": "will do", "reply_to": cs1[0].ID}); r.IsError {
		t.Fatal(body(r))
	}
	ghost := strings.Repeat("9", 40)
	if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "text": "x", "reply_to": ghost}); !r.IsError || !strings.Contains(body(r), "names no comment on t1") {
		t.Fatalf("a reply to nothing was not refused: %s", body(r))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "will do") || !strings.Contains(b, " @casey") || !strings.Contains(b, "re "+cs1[0].ID) {
		t.Fatalf("brief:\n%s", b)
	}
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	if !slices.Contains(tools(t, cs), "tafereel_comment") {
		t.Fatalf("the held-lease menu lacks tafereel_comment: %v", tools(t, cs))
	}
	if r := call(t, cs, "tafereel_comment", map[string]any{"text": "halfway"}); r.IsError {
		t.Fatalf("comment on the held task: %s", body(r))
	}
	if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t2", "text": "x"}); r.IsError {
		t.Fatalf("comment on another task while holding t1: %q", body(r))
	}
	st, _, _ = kernel.NewReader(f.repo, f.keys).Read()
	if len(st.Tasks["t1"].Comments) != 3 || len(st.Tasks["t2"].Comments) != 1 || len(st.Orphans) != 0 {
		t.Fatalf("t1 %d comments, t2 %d, orphans %v", len(st.Tasks["t1"].Comments), len(st.Tasks["t2"].Comments), st.Orphans)
	}
}

// Every menu carries the comment tool, so a person's agent can say "ship it
// Friday" on a task and a worker can leave a note while it holds the lease.
func TestEveryMenuHasTheCommentTool(t *testing.T) {
	if !slices.Contains(personal, "tafereel_comment") || !slices.Contains(full, "tafereel_comment") || !slices.Contains(narrow, "tafereel_comment") {
		t.Fatal("tafereel_comment is missing from a menu")
	}
}

// Every tool call is logged with its tool, the task it named, its time, how
// much it answered and whether it was refused, never its text, and the
// stats total the logs by tool from a moment on.
func TestEveryToolCallIsCountedWithoutItsText(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	call(t, cs, "tafereel_pulse", map[string]any{})
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "nope"}); !r.IsError {
		t.Fatalf("a claim of no task: %s", body(r))
	}
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "text": "a customer's email"})
	got, err := view.CallsSince(f.repo.Dir, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if p := got["tafereel_pulse"]; p.Calls != 1 || p.Refused != 0 || p.Bytes == 0 {
		t.Fatalf("pulse: %+v", p)
	}
	if c := got["tafereel_claim"]; c.Calls != 2 || c.Refused != 1 {
		t.Fatalf("claims: %+v", c)
	}
	raw, err := os.ReadFile(filepath.Join(f.repo.Dir, "tafereel", "agents", f.worker.Agent, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "customer") || !strings.Contains(string(raw), `"task":"t1"`) {
		t.Fatalf("the log holds text, or no task:\n%s", raw)
	}
	if later, err := view.CallsSince(f.repo.Dir, 1<<40, ""); err != nil || len(later) != 0 {
		t.Fatalf("calls before since were counted: %v %v", later, err)
	}
}

// The pulse names each moved task by its short name and title, so an agent
// tells which moves matter without a diff per task.
func TestPulseNamesMovedTasks(t *testing.T) {
	f := newFixture(t, "t1")
	e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t2", Key: "ABC-7", Sections: map[string]string{"spec": "Fix the login loop\nmore", "done-when": "- [ ] it works"}}
	if _, err := f.repo.Append(f.planner, 0, e, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.MakeReady(f.keys, f.planner, "t2", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	b := body(call(t, cs, "tafereel_pulse", map[string]any{}))
	if !strings.Contains(b, "ABC-7 Fix the login loop: none -> ready") || !strings.Contains(b, "do t1: none -> ready") || strings.Contains(b, "more") {
		t.Fatalf("pulse:\n%s", b)
	}
}

// One call reads the state once while it moves no ref, and reads again
// after it writes: a comment used to list every ref six times.
func TestACallListsTheRefsOnceUntilItWrites(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})
	n := kernel.WholeListings()
	if r := call(t, cs, "tafereel_brief", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("brief: %s", body(r))
	}
	if got := kernel.WholeListings() - n; got != 1 {
		t.Fatalf("a brief listed every ref %d times, want 1", got)
	}
	n = kernel.WholeListings()
	if r := call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "text": "looks right"}); r.IsError {
		t.Fatalf("comment: %s", body(r))
	}
	if got := kernel.WholeListings() - n; got != 2 {
		t.Fatalf("a comment listed every ref %d times, want 2: before its write and after", got)
	}
}

// The tools a lease holder writes free text with ask a deferring host to
// load their schemas up front, so an agent never guesses their argument
// names; the rest stay deferred.
func TestTheHoldersTextToolsAskToBeLoadedUpFront(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The holder's text tools, plus the fleet's most-called ones; next and
	// claim are not on a holder's menu, so seen counts the other seven.
	first := map[string]bool{"tafereel_renew": true, "tafereel_release": true, "tafereel_patch": true, "tafereel_evidence": true, "tafereel_comment": true,
		"tafereel_brief": true, "tafereel_verify": true, "tafereel_next": true, "tafereel_claim": true}
	seen := 0
	for _, tl := range list.Tools {
		got := tl.Meta["anthropic/alwaysLoad"] == true
		if got != first[tl.Name] {
			t.Fatalf("%s asks to load first: %v, want %v", tl.Name, got, first[tl.Name])
		}
		if got {
			seen++
		}
	}
	if seen != len(first)-2 {
		t.Fatalf("%d of %d tools on the holder's menu ask to load first", seen, len(first)-2)
	}
}

// A person signed in through the remote connector before writes reach it
// gets the reads alone, as their id with no key: a write named on the call
// is refused, and the reads answer.
func TestAReadOnlyServerOffersOnlyReadsAndRefusesAWriteByName(t *testing.T) {
	f := newFixture(t, "t1")
	srv, err := New(Config{Repo: f.repo, Signer: kernel.Signer{Agent: "ana"}, ReadOnly: true, Now: func() int64 { return 1000 },
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "web"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{}, surveys...)
	sort.Strings(want)
	if got := tools(t, cs); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("read-only menu %v, want %v", got, want)
	}
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range list.Tools {
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Fatalf("%s is offered read-only but does not say it only reads", tl.Name)
		}
	}
	for _, w := range []string{"tafereel_comment", "tafereel_claim", "tafereel_file"} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: w, Arguments: map[string]any{"task": "t1", "text": "x"}})
		if err == nil && !res.IsError {
			t.Fatalf("%s answered on a read-only server: %s", w, body(res))
		}
	}
	if r := call(t, cs, "tafereel_brief", map[string]any{"task": "t1"}); r.IsError || !strings.Contains(body(r), "do t1") {
		t.Fatalf("brief on a read-only server: %s", body(r))
	}
}

// Servers built with one Shared fold the workspace once between them: the
// connector runs a server per person, and a fold per person is what a
// small host runs out of memory on first.
func TestServersGivenOneSharedReaderFoldTheWorkspaceOnce(t *testing.T) {
	f := newFixture(t, "t1")
	sh := &Shared{}
	var sessions []*mcp.ClientSession
	for _, id := range []string{"ana", "bo"} {
		srv, err := New(Config{Repo: f.repo, Signer: kernel.Signer{Agent: id}, ReadOnly: true, Now: func() int64 { return 1000 },
			Auth: func() (kernel.Auth, error) { return f.keys, nil }, Shared: sh})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		st, ct := mcp.NewInMemoryTransports()
		if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
			t.Fatal(err)
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "web"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, cs)
	}
	var readers []*kernel.Reader
	for _, cs := range sessions {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "tafereel_brief", Arguments: map[string]any{"task": "t1"}})
		if err != nil || res.IsError {
			t.Fatalf("brief: %v %+v", err, res)
		}
		sh.mu.Lock()
		readers = append(readers, sh.rs.reader)
		sh.mu.Unlock()
	}
	if readers[0] == nil || readers[0] != readers[1] {
		t.Fatalf("two servers given one Shared hold readers %p and %p", readers[0], readers[1])
	}
}

// A person's own agent posts a status update on an objective through the
// draft and commit it already uses; the export carries the newest update
// with who wrote it and when, and the person's pulse heads the objective
// with its health and first line.
func TestAStatusUpdateOnAnObjectiveReachesTheExportAndThePersonsPulse(t *testing.T) {
	f := newFixture(t, "t1")
	desk := signer("desk")
	f.keys[desk.Agent] = desk.Key.Public().(ed25519.PublicKey)
	srv, err := New(Config{Repo: f.repo, Signer: desk, Personal: true, Now: func() int64 { return 1000 },
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "desktop"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	change := map[string]any{"objective": "ship", "title": "Ship v1", "health": "sideways", "update": "x"}
	if res := call(t, cs, "tafereel_objective_draft", change); !res.IsError {
		// A draft previews anything; the commit must refuse the health.
		b := body(res)
		change["draft"] = strings.TrimSpace(b[strings.LastIndex(b, "draft: ")+len("draft: "):])
		if res := call(t, cs, "tafereel_objective_commit", change); !res.IsError {
			t.Fatal("an update with a health outside the list was committed")
		}
	}
	change = map[string]any{"objective": "ship", "title": "Ship v1", "health": "at-risk", "update": "the migration slipped a week\ndetails in t1"}
	b := body(call(t, cs, "tafereel_objective_draft", change))
	if !strings.Contains(b, `update: at-risk: "the migration slipped a week\ndetails in t1"`) {
		t.Fatalf("the draft does not preview the update:\n%s", b)
	}
	change["draft"] = strings.TrimSpace(b[strings.LastIndex(b, "draft: ")+len("draft: "):])
	if res := call(t, cs, "tafereel_objective_commit", change); res.IsError {
		t.Fatalf("commit: %s", body(res))
	}
	ex := body(call(t, cs, "tafereel_export", map[string]any{}))
	if !strings.Contains(ex, `"update":{"health":"at-risk","text":"the migration slipped a week\ndetails in t1","by":"`+desk.Agent+`","at":1000}`) {
		t.Fatalf("the export lacks the update:\n%s", ex)
	}
	if p := body(call(t, cs, "tafereel_pulse", map[string]any{})); !strings.Contains(p, "## Ship v1 [at-risk, "+desk.Agent+" 1970-01-01: the migration slipped a week]") || strings.Contains(p, "details in t1") {
		t.Fatalf("the person's pulse does not head the objective with its update's first line:\n%s", p)
	}
}

// A planner posts an objective's health from its MCP menu, the way the
// fleet works; the update reaches the export, and an objective that does
// not exist is refused.
func TestAPlannerPostsAnObjectivesHealthFromItsMenu(t *testing.T) {
	f := newFixture(t, "t1")
	person := signer("casey")
	f.keys[person.Agent] = person.Key.Public().(ed25519.PublicKey)
	if _, err := f.repo.WriteObjective(person, "ship", kernel.Objective{V: 1, Title: "Ship v1", Budget: 7}, f.keys, 0); err != nil {
		t.Fatal(err)
	}
	cs, _ := connect(t, f)
	if res := call(t, cs, "tafereel_health", map[string]any{"objective": "nope", "health": "at-risk", "text": "x"}); !res.IsError {
		t.Fatal("an update on a missing objective was posted")
	}
	if res := call(t, cs, "tafereel_health", map[string]any{"objective": "ship", "health": "at-risk", "text": "two tasks stalled on access"}); res.IsError {
		t.Fatalf("health: %s", body(res))
	}
	objs, _ := f.repo.Objectives(f.keys)
	if u := objs["ship"].Update; u == nil || u.Health != "at-risk" || u.Text != "two tasks stalled on access" || objs["ship"].Budget != 7 || objs["ship"].Title != "Ship v1" {
		t.Fatalf("after tafereel_health: %+v %+v", objs["ship"], u)
	}
}
