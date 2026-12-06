package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// cmdHook is `tafereel pulse` shaped for a Claude Code SessionStart or
// UserPromptSubmit hook. What it prints to stdout goes into the agent's
// context, so it prints only what moved, and nothing when nothing did.
//
// It never exits 2: Claude Code reads exit 2 from UserPromptSubmit as "block
// this prompt", and a tracker must not stop a person typing. With no
// agent id the session is not an tafereel agent, so the hook passes silently. Once
// an agent id is set, anything that goes wrong, a -repo that is not a git
// repository included, is one line on stderr and exit 1, which Claude Code shows
// without blocking.
func cmdHook(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", envOr("TAFEREEL_REPO", "."), "workspace git repository ($TAFEREEL_REPO)")
	clone := fs.String("clone", os.Getenv("TAFEREEL_CLONE"), "workspace URL: read tafereel's own clone of it ($TAFEREEL_CLONE)")
	as := fs.String("as", os.Getenv("TAFEREEL_AGENT"), "agent id ($TAFEREEL_AGENT)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *as == "" {
		return 0
	}
	if explicit(fs, "repo") && !explicit(fs, "clone") {
		*clone = ""
	}
	if err := workspaceConflict(explicit(fs, "repo"), explicit(fs, "clone")); err != nil {
		fmt.Fprintln(stderr, "tafereel hook:", err)
		return 1
	}
	r := kernel.OpenRepo(*repo)
	if *clone != "" {
		// The clone the other verbs use, opened as it stands: a clone made
		// just now is empty until the background sync below has fetched.
		cache, err := os.UserCacheDir()
		if err == nil {
			r, err = kernel.OpenManaged(*clone, filepath.Join(cache, "tafereel", "clones"), os.Getenv("TAFEREEL_GITHUB_TOKEN"))
		}
		if err != nil {
			fmt.Fprintln(stderr, "tafereel hook:", err)
			return 1
		}
		*repo = r.Dir
	}
	dir, err := r.GitDir()
	if err != nil {
		fmt.Fprintln(stderr, "tafereel hook:", *repo, "is not a git repository")
		return 1
	}
	// The hook never waits on the network: it reports what this clone holds
	// and starts a sync in the background, so the next prompt hears what
	// other clones pushed since. If the last sync could not reach the remote,
	// the agent is told it is seeing this clone alone: silence must never
	// stand in for "nothing moved" when nothing could be checked.
	var offline string
	var last kernel.SyncState
	if !r.LocalOnly() {
		last = r.LastSync()
		if last.Error != "" {
			offline = "tafereel: " + r.Remote + " unreachable; this is this clone's view only\n"
		}
	}
	now, tip, err := r.Tips("refs/tafereel/")
	if err != nil {
		fmt.Fprintln(stderr, "tafereel hook:", err)
		return 1
	}
	// Started after the read, so this prompt's answer never depends on how
	// far the sync got.
	if r.SyncDueAfter(last) {
		startSync(r)
	}
	st, err := view.OpenStore(dir, *as)
	if err != nil {
		fmt.Fprintln(stderr, "tafereel hook:", err)
		return 1
	}
	old, err := st.Tips()
	if err != nil {
		fmt.Fprintln(stderr, "tafereel hook:", err)
		return 1
	}
	// The hook reads no object, so a policy change shows bare; the pulse
	// verb and the MCP server name who made it.
	out := view.Pulse(old, now, view.PulseMax, nil, "")
	if out.Text == "" {
		fmt.Fprint(stdout, offline)
		return 0
	}
	// Save before printing: if the save fails nothing is shown, and the next
	// pulse reports the same movement rather than losing it.
	if err := st.SaveTips(now); err != nil {
		fmt.Fprintln(stderr, "tafereel hook:", err)
		return 1
	}
	fmt.Fprint(stdout, offline+view.Stamp(out.Text, tip))
	return 0
}

// startSync runs `tafereel sync` for the repository detached, without waiting: its
// output goes nowhere, and it outlives the hook. Tests replace it.
var startSync = func(r kernel.Repo) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir, err := filepath.Abs(r.Dir)
	if err != nil {
		return
	}
	c := exec.Command(exe, "sync", "-repo", dir)
	if c.Start() == nil {
		c.Process.Release()
	}
}

// startFlush makes sure this clone's pending lane events go up within
// kernel.FlushAfter: it starts one detached `tafereel sync -after`, unless one
// is already waiting, so a burst of writes shares a single push.
var startFlush = func(r kernel.Repo) {
	if r.LocalOnly() || !r.Pending() {
		return
	}
	dir, err := r.GitDir()
	if err != nil {
		return
	}
	mark := filepath.Join(dir, "tafereel-flush-pending")
	if fi, err := os.Stat(mark); err == nil && time.Since(fi.ModTime()) < 10*r.FlushDelay() {
		return // a flusher is already waiting; this write rides with it
	}
	if os.WriteFile(mark, nil, 0o644) != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	abs, err := filepath.Abs(r.Dir)
	if err != nil {
		return
	}
	c := exec.Command(exe, "sync", "-repo", abs, "-after", r.FlushDelay().String())
	if c.Start() == nil {
		c.Process.Release()
	}
}

// clearFlushMark lets the next write start a flusher. It is cleared before
// the push reads the pending lanes, so a write after it is never stranded.
func clearFlushMark(r kernel.Repo) {
	if dir, err := r.GitDir(); err == nil {
		os.Remove(filepath.Join(dir, "tafereel-flush-pending"))
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// endpoint is the service address in the environment variable name, or
// fallback when it is unset. A key or token goes with every call to it, so
// it must be https, or http on this machine's loopback, where a test's
// stand-in runs.
func endpoint(name, fallback string) string {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	u, err := url.Parse(v)
	loopback := err == nil && u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
	need(err == nil && u.Host != "" && (u.Scheme == "https" || loopback),
		name+" must be an https address (or http on localhost): a key or token is sent to it")
	return v
}
