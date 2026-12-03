package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

func workspace(t *testing.T) kernel.Repo {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	s := kernel.Signer{Agent: "planner", Key: k}
	keys := kernel.Keys{"planner": k.Public().(ed25519.PublicKey)}
	r := kernel.Repo{Dir: dir}
	e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] d"}}
	if _, err := r.Append(s, 0, e, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.MakeReady(keys, s, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	return r
}

func init() {
	// In-process tests run the background sync in place, so each hook call
	// leaves the clone synced for the next one, as the detached sync would.
	kernel.SyncGap = 0
	startSync = func(r kernel.Repo) { r.Sync() }
}

func hook(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := cmdHook(args, &out, &errb)
	return code, out.String(), errb.String()
}

// The hook tells an agent what moved once, then stays silent: an unchanged
// workspace costs the agent's context nothing.
func TestHookPrintsWhatMovedOnceThenNothing(t *testing.T) {
	r := workspace(t)
	code, out, _ := hook("-repo", r.Dir, "-as", "w1")
	if code != 0 || !strings.Contains(out, "t1: none -> ready") {
		t.Fatalf("first hook: exit %d, %q", code, out)
	}
	if code, out, errs := hook("-repo", r.Dir, "-as", "w1"); code != 0 || out != "" || errs != "" {
		t.Fatalf("unchanged hook: exit %d, out %q, err %q", code, out, errs)
	}
}

// No failure blocks a person's prompt: Claude Code reads exit 2 from a
// UserPromptSubmit hook as a block, so the hook never returns it. With no
// agent id it passes silently; with one, a fault is reported on stderr.
func TestHookNeverBlocksAPrompt(t *testing.T) {
	r := workspace(t)
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stderr bool
	}{
		{"no agent id", []string{"-repo", r.Dir, "-as", ""}, 0, false},
		{"not a repository", []string{"-repo", t.TempDir(), "-as", "w1"}, 1, true},
		{"unknown flag", []string{"-nope"}, 1, true},
		{"agent id that names a path", []string{"-repo", r.Dir, "-as", "../x"}, 1, true},
	} {
		code, out, errs := hook(tc.args...)
		if code != tc.code || out != "" || (errs != "") != tc.stderr {
			t.Errorf("%s: exit %d (want %d), out %q, stderr %q", tc.name, code, tc.code, out, errs)
		}
	}
}

// Worktrees of one clone share refs/tafereel/*, so an agent hears what another
// worktree wrote, and its read state is the clone's, not the worktree's: an
// agent that moves to another worktree is not told the same news twice.
func TestHookSharesStateAcrossWorktrees(t *testing.T) {
	root := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=x", "-c", "user.email=x@x"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	main, a, b := root+"/main", root+"/a", root+"/b"
	git(root, "init", "-q", main)
	git(main, "commit", "-q", "--allow-empty", "-m", "init")
	git(main, "worktree", "add", "-q", a)
	git(main, "worktree", "add", "-q", b)
	hook("-repo", a, "-as", "w1")
	git(b, "update-ref", "refs/tafereel/ready/t9", "HEAD")
	if _, out, _ := hook("-repo", a, "-as", "w1"); !strings.Contains(out, "t9: none -> ready") {
		t.Fatalf("worktree a did not hear b's write: %q", out)
	}
	if code, out, errs := hook("-repo", b, "-as", "w1"); code != 0 || out != "" {
		t.Fatalf("same agent in worktree b was told again: exit %d %q %q", code, out, errs)
	}
}

// Separate clones are one store: what an agent on clone B writes, the hook
// on clone A reports at its next run, with nothing run by hand in between.
// With the remote gone, the hook says it is showing this clone only.
func TestHookOnOneCloneHearsAnother(t *testing.T) {
	root := t.TempDir()
	origin := root + "/origin.git"
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "--bare", origin)
	for _, c := range []string{"a", "b"} {
		run("init", "-q", "--bare", root+"/"+c)
		run("-C", root+"/"+c, "remote", "add", "origin", origin)
	}
	hook("-repo", root+"/a", "-as", "w1")
	b := kernel.OpenRepo(root + "/b")
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	p := kernel.Signer{Agent: "planner", Key: k}
	if err := b.MakeReady(kernel.Keys{"planner": k.Public().(ed25519.PublicKey)}, p, "t7", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	// The prompt after b's write answers from a's clone without waiting on
	// the network, and starts the sync; the prompt after that hears b.
	if code, out, errs := hook("-repo", root+"/a", "-as", "w1"); code != 0 || out != "" {
		t.Fatalf("hook waited on the network or misreported: exit %d %q %q", code, out, errs)
	}
	if code, out, errs := hook("-repo", root+"/a", "-as", "w1"); code != 0 || !strings.Contains(out, "t7: none -> ready") {
		t.Fatalf("clone a did not hear clone b: exit %d %q %q", code, out, errs)
	}
	run("-C", root+"/a", "remote", "set-url", "origin", root+"/gone.git")
	hook("-repo", root+"/a", "-as", "w1")
	if code, out, _ := hook("-repo", root+"/a", "-as", "w1"); code != 0 || !strings.Contains(out, "unreachable") {
		t.Fatalf("offline hook stayed silent: exit %d %q", code, out)
	}
}

// The real binary's hook starts a detached sync and returns without it: the
// sync lands after the hook has exited, and the next hook hears it.
func TestHookSyncsInTheBackground(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	origin := root + "/origin.git"
	for _, args := range [][]string{
		{"init", "-q", "--bare", origin},
		{"init", "-q", "--bare", root + "/a"},
		{"-C", root + "/a", "remote", "add", "origin", origin},
		{"init", "-q", "--bare", root + "/b"},
		{"-C", root + "/b", "remote", "add", "origin", origin},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	b := kernel.OpenRepo(root + "/b")
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	p := kernel.Signer{Agent: "planner", Key: k}
	if err := b.MakeReady(kernel.Keys{"planner": k.Public().(ed25519.PublicKey)}, p, "t9", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	nlHook := func() string {
		c := exec.Command(bin, "hook", "-repo", root+"/a", "-as", "w1")
		out, err := c.Output()
		if err != nil {
			t.Fatalf("hook: %v", err)
		}
		return string(out)
	}
	if out := nlHook(); out != "" {
		t.Fatalf("first hook should answer from the empty clone: %q", out)
	}
	a := kernel.OpenRepo(root + "/a")
	deadline := time.Now().Add(10 * time.Second)
	for a.LastSync().At == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the background sync never ran")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if out := nlHook(); !strings.Contains(out, "t9: none -> ready") {
		t.Fatalf("next hook did not hear the background sync: %q", out)
	}
}

// The hook starts a background sync only when one is due: right after a
// sync on a quiet workspace it asks the host nothing.
func TestHookAsksTheHostOnlyWhenASyncIsDue(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "--bare", root + "/origin.git"},
		{"init", "-q", "--bare", root + "/a"},
		{"-C", root + "/a", "remote", "add", "origin", root + "/origin.git"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	a := kernel.OpenRepo(root + "/a")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	oldGap, oldStart := kernel.SyncGap, startSync
	t.Cleanup(func() { kernel.SyncGap, startSync = oldGap, oldStart })
	starts := 0
	startSync = func(kernel.Repo) { starts++ }
	kernel.SyncGap = time.Hour
	hook("-repo", a.Dir, "-as", "w1")
	if starts != 0 {
		t.Fatal("the hook synced although the last sync was moments ago")
	}
	kernel.SyncGap = 0
	hook("-repo", a.Dir, "-as", "w1")
	if starts != 1 {
		t.Fatalf("the hook started %d syncs when one was due", starts)
	}
}
