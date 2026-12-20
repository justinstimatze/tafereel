package kernel

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Repo is a git repository tafereel reads and writes through plumbing only: no
// worktree, no index.
type Repo struct {
	Dir    string
	Remote string // the remote that is the store; "" is local-only (remote.go)
	Rates  Rates  // how hard this clone may lean on the remote; zero values are the defaults
	// Token, when set, authenticates HTTPS to the remote as a bearer of it
	// (a GitHub token), passed to git in the environment of each network
	// call, never written to config or shown in an error.
	Token string
	// TokenSource, when set, is asked for the token on each network call
	// in place of Token: a short-lived one, such as a GitHub App
	// installation token the caller mints and refreshes.
	TokenSource func() (string, error)
	// LaneRemote, when set, is the remote that holds this clone's own lanes
	// (git config tafereel.laneRemote): a fleet's lane repo, apart from the
	// coordination repo (Remote) that holds ready, claims, done, policy and
	// objectives. PeerLanes are other fleets' lane repos, fetched and never
	// pushed (tafereel.peerLanes, one per line of config). Empty, every ref
	// lives in Remote.
	LaneRemote string
	PeerLanes  []string
}

// refMoves counts the update-ref calls this process has made, in any
// repository. Every ref tafereel moves goes through one.
var refMoves atomic.Int64

// RefMoves is how many update-ref calls this process has made: a state
// read while it stood still is current but for other processes' writes.
func RefMoves() int64 { return refMoves.Load() }

// localEnv is the environment of a git call that works on the local
// repository. tafereel's commits are signed by tafereel, so a user's global
// signing program, hooks or aliases must not touch them. Such a call can
// still reach the network: in a partial clone, reading a missing object
// fetches it from the promisor remote, and with the global credential helper
// off an HTTPS remote that asks for credentials would prompt on the terminal
// and wait for an answer. With prompts off it fails at once instead.
//
// Before the terminal, git asks a program: GIT_ASKPASS, else core.askPass,
// else SSH_ASKPASS, and a GUI one would open a dialog and wait. GIT_ASKPASS
// set to a program that always fails stops git at the first of those, and
// SSH_ASKPASS_REQUIRE=never keeps ssh from asking one of its own.
func localEnv() []string {
	return append(Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=false", "SSH_ASKPASS_REQUIRE=never")
}

func (r Repo) git(stdin string, args ...string) (string, error) {
	if slices.Contains(args, "update-ref") {
		defer refMoves.Add(1)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	cmd.Env = localEnv()
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// fetches counts fetchOrigin's fetches in this process, so a test can tell a
// miss fetched once and a hit never.
var fetches atomic.Int64

// fetchCap bounds one fetch for a cited commit: network on a write path, run
// only when the commit is missing.
const fetchCap = 10 * time.Second

// fetchOrigin fetches the code checkout root's origin, if it has one, and
// reports whether the fetch succeeded. Like Repo.net it keeps the user's
// global config for credentials and url rewrites, with hooks off; it moves
// only origin's remote-tracking refs, never the checkout's own branches.
func fetchOrigin(root string) bool {
	if _, err := (Repo{Dir: root}).git("", "remote", "get-url", "origin"); err != nil {
		return false
	}
	fetches.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), fetchCap)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath="+os.DevNull, "fetch", "--quiet", "--no-tags", "--no-auto-maintenance", "origin")
	cmd.Dir = root
	cmd.Env = append(Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run() == nil
}

// resolve returns the oid a ref points at, or "" if it does not exist.
func (r Repo) resolve(ref string) string {
	out, err := r.git("", "rev-parse", "--verify", "-q", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// object is one object read through cat-file --batch.
type object struct {
	oid, typ string
	body     []byte
}

// readObjects reads many objects (by oid or "<oid>:<path>") in one process.
func (r Repo) readObjects(specs []string) ([]object, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = r.Dir
	cmd.Env = localEnv()
	cmd.Stdin = strings.NewReader(strings.Join(specs, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	br := bufio.NewReader(bytes.NewReader(out))
	objs := make([]object, 0, len(specs))
	for range specs {
		head, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("cat-file: %w", err)
		}
		f := strings.Fields(head)
		if len(f) == 2 && f[1] == "missing" {
			objs = append(objs, object{oid: f[0], typ: "missing"})
			continue
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("cat-file: bad header %q", head)
		}
		n, _ := strconv.Atoi(f[2])
		body := make([]byte, n+1) // trailing newline
		if _, err := io.ReadFull(br, body); err != nil {
			return nil, fmt.Errorf("cat-file: %w", err)
		}
		objs = append(objs, object{oid: f[0], typ: f[1], body: body[:n]})
	}
	return objs, nil
}

// GitDir is the repository's common git directory, where tafereel keeps per-agent
// local state (what each agent last saw) outside refs: that state is one
// agent's cursor, never shared, so it must not become a ref. Every worktree of
// a clone resolves to the same directory, so an agent that moves between
// worktrees keeps its cursors, and removing a worktree leaves them in place.
func (r Repo) GitDir() (string, error) {
	out, err := r.git("", "rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSpace(out), err
}
