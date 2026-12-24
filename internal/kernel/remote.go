package kernel

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A workspace with a remote is one store, however many clones read it. Every
// write is pushed to the remote in one atomic push, each ref conditioned on
// the oid this clone read (--force-with-lease), and only then applied to the
// local refs; every read can Sync first. A clone never holds state the remote
// does not, so two clones disagree only until the next Sync.
//
// The remote is git config tafereel.remote, else origin. A repository with neither
// is local-only, and LocalOnly says so to whoever reads it.

// OpenRepo returns the repository at dir with its remote resolved.
func OpenRepo(dir string) Repo {
	r := Repo{Dir: dir}
	// One call reads the remote and the rates, so opening costs no more
	// than it did before the rates existed.
	out, _ := r.git("", "config", "--get-regexp", `^tafereel\.`)
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		k, v, _ := strings.Cut(l, " ")
		v = strings.TrimSpace(v)
		switch {
		case k == "tafereel.remote" && v != "":
			r.Remote = v
		case k == "tafereel.laneremote" && v != "":
			r.LaneRemote = v
		case k == "tafereel.peerlanes" && v != "":
			r.PeerLanes = append(r.PeerLanes, v)
		}
	}
	r.Rates = parseRates(out)
	if r.Remote != "" {
		return r
	}
	if _, err := r.git("", "remote", "get-url", "origin"); err == nil {
		r.Remote = "origin"
	}
	return r
}

// withConfig adds one git config entry to env through GIT_CONFIG_COUNT,
// after any the environment already carries.
func withConfig(env []string, key, value string) []string {
	n := 0
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
		}
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n+1),
		fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, value))
}

// OpenManaged opens tafereel's own clone of the workspace at url, under
// cacheRoot, creating it on first use: for a person's agent that should
// never be handed a checkout. The clone holds only tafereel's refs, fetched
// and pushed through Sync like any other; token, if set, authenticates
// HTTPS. It needs the git program, not a git user.
func OpenManaged(url, cacheRoot, token string) (Repo, error) {
	if err := checkCloneURL(url); err != nil {
		return Repo{}, err
	}
	h := sha256.Sum256([]byte(url))
	dir := filepath.Join(cacheRoot, hex.EncodeToString(h[:8])+".git")
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
			return Repo{}, err
		}
		tmp, err := os.MkdirTemp(cacheRoot, ".new-")
		if err != nil {
			return Repo{}, err
		}
		init := Repo{Dir: tmp}
		for _, args := range [][]string{{"init", "-q", "--bare", tmp}, {"remote", "add", "origin", url}} {
			if _, err := init.git("", args...); err != nil {
				os.RemoveAll(tmp)
				return Repo{}, fmt.Errorf("managed clone of %s: %w", url, err)
			}
		}
		if err := os.Rename(tmp, dir); err != nil {
			os.RemoveAll(tmp)
			if _, serr := os.Stat(filepath.Join(dir, "HEAD")); serr != nil {
				return Repo{}, err
			}
		}
	}
	r := OpenRepo(dir) // its remote is origin, the url
	r.Token = token
	return r, nil
}

// Split reports that lanes live apart from the coordination repo.
func (r Repo) Split() bool { return r.LaneRemote != "" && !r.LocalOnly() }

// LaneMirrorPrefix is where lanes fetched from one lane repo are mirrored:
// a namespace per source, so a pruned fetch from one never deletes another's.
const LaneMirrorPrefix = "refs/tafereel-lanes/"

// laneSources are the remotes lanes are fetched from, own first: the first
// source that has a lane is the one the clone takes.
func (r Repo) laneSources() []string {
	if !r.Split() {
		return nil
	}
	out := []string{r.LaneRemote}
	for _, p := range r.PeerLanes {
		if p != r.LaneRemote && p != r.Remote {
			out = append(out, p)
		}
	}
	return out
}

// mirrorOf is where the remote's copy of ref is recorded after a push:
// in split mode a lane's goes under its own lane repo's mirror.
func (r Repo) mirrorOf(ref string) string {
	if r.Split() && strings.HasPrefix(ref, LanePrefix) {
		return LaneMirrorPrefix + r.LaneRemote + "/" + strings.TrimPrefix(ref, LanePrefix)
	}
	return MirrorPrefix + strings.TrimPrefix(ref, "refs/tafereel/")
}

// remoteView maps refs/tafereel/* to what the remotes last said, from the
// mirrors: the coordination repo's, then each
// lane source's, the first source holding a lane winning.
func (r Repo) remoteView() (map[string]string, error) {
	mirror, _, err := r.Tips(MirrorPrefix)
	if err != nil {
		return nil, err
	}
	view := map[string]string{}
	for ref, oid := range mirror {
		view["refs/tafereel/"+strings.TrimPrefix(ref, MirrorPrefix)] = oid // split: holds no lane, fetchAll excludes them
	}
	for _, src := range r.laneSources() {
		p := LaneMirrorPrefix + src + "/"
		lanes, _, err := r.Tips(p)
		if err != nil {
			return nil, err
		}
		for ref, oid := range lanes {
			name := LanePrefix + strings.TrimPrefix(ref, p)
			if _, taken := view[name]; !taken {
				view[name] = oid
			}
		}
	}
	return view, nil
}

// MaxParallelFetches bounds the git processes one sync runs at once.
const MaxParallelFetches = 8

// fetchAll fetches the coordination repo and, when split, every lane repo.
// The fetches run at once, so a sync costs about one round trip however
// many fleets there are. Each writes only its own mirror namespace and no
// FETCH_HEAD, and runs no maintenance; a fetch that still collides with
// another on a shared lock (pruning a packed ref takes packed-refs.lock) is
// run again on its own once the others are done. So is a lone fetch: another
// sync in the same clone moves the same mirror refs, which is no outage.
func (r Repo) fetchAll() error {
	type fetch struct {
		name string
		args []string
	}
	quiet := []string{"fetch", "--quiet", "--no-tags", "--prune", "--no-write-fetch-head", "--no-auto-maintenance"}
	coord := append(append([]string{}, quiet...), r.Remote, "+refs/tafereel/*:"+MirrorPrefix+"*")
	if r.Split() {
		coord = append(coord, "^refs/tafereel/lanes/*")
	}
	all := []fetch{{"remote " + r.Remote, coord}}
	for _, src := range r.laneSources() {
		all = append(all, fetch{"lane remote " + src, append(append([]string{}, quiet...), src, "+refs/tafereel/lanes/*:"+LaneMirrorPrefix+src+"/*")})
	}
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	slots := make(chan struct{}, MaxParallelFetches)
	for i, f := range all {
		wg.Add(1)
		slots <- struct{}{}
		go func() { defer wg.Done(); _, errs[i] = r.net(f.args...); <-slots }()
	}
	wg.Wait()
	for i, f := range all {
		if errs[i] != nil { // once more, alone
			_, errs[i] = r.net(f.args...)
		}
		if errs[i] != nil {
			return fmt.Errorf("%s unreachable: %w", f.name, errs[i])
		}
	}
	return nil
}

// checkCloneURL refuses a workspace address git could read as an option,
// or one that would carry a token or the workspace in clear text: it takes
// https, ssh (ssh:// or user@host:path) or a local path.
func checkCloneURL(url string) error {
	switch {
	case url == "" || strings.HasPrefix(url, "-") || strings.ContainsAny(url, " \t\r\n"):
		return fmt.Errorf("workspace address %q is not a git URL", url)
	case strings.HasPrefix(url, "https://"), strings.HasPrefix(url, "ssh://"), strings.HasPrefix(url, "file://"), filepath.IsAbs(url):
		return nil
	case !strings.Contains(url, "://") && strings.Contains(url, "@") && strings.Contains(url, ":"):
		return nil // scp-like ssh: git@github.com:owner/repo.git
	}
	return fmt.Errorf("workspace address %q: use https://, ssh:// or git@host:path", url)
}

// LocalOnly reports that writes and reads touch this clone alone.
func (r Repo) LocalOnly() bool { return r.Remote == "" }

// net runs a git command that talks to the remote. Unlike r.git it keeps the
// user's global config, which holds credential helpers, url rewrites and the
// ssh command a push needs. Hooks are switched off, and push signs nothing,
// so nothing in that config can touch tafereel's objects.
func (r Repo) net(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = r.Dir
	cmd.Env = append(Environ(), "GIT_TERMINAL_PROMPT=0")
	token := r.Token
	if r.TokenSource != nil {
		t, err := r.TokenSource()
		if err != nil {
			return "", fmt.Errorf("git %s: no token for the remote: %w", strings.Join(args, " "), err)
		}
		token = t
	}
	if token != "" {
		// GitHub's alone: a remote, or a redirect, on any other host or
		// over plain http never sees the token.
		cmd.Env = withConfig(cmd.Env, "http.https://github.com/.extraHeader", "Authorization: Basic "+
			base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token)))
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		// stdout still matters on failure: push --porcelain prints each
		// ref's verdict there.
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// remoteTips lists refs/tafereel/* on the remote.
func (r Repo) remoteTips() (map[string]string, error) {
	out, err := r.net("ls-remote", r.Remote, "refs/tafereel/*")
	if err != nil {
		return nil, fmt.Errorf("remote %s unreachable: %w", r.Remote, err)
	}
	tips := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if oid, ref, ok := strings.Cut(l, "\t"); ok {
			tips[ref] = oid
		}
	}
	return tips, nil
}

// MirrorPrefix holds this clone's copy of the remote's refs/tafereel/*, exactly as
// the last Sync fetched it (pruned). It is bookkeeping, outside refs/tafereel/, so
// no read of the workspace sees it.
const MirrorPrefix = "refs/tafereel-sync/"

// Sync makes this clone's refs/tafereel/* equal to the remote's, in one round trip:
// a pruned fetch into MirrorPrefix, then a local update from the mirror. A
// ref the remote lacks is deleted here only if the previous mirror had it,
// or it is a lease marker in the remote's history for its task (published),
// so refs written before the clone had a remote survive and are returned,
// for the caller to name. The local update is conditioned on each ref's
// value before the fetch, so a write that lands while Sync runs is never
// overwritten; the next Sync picks it up.
func (r Repo) Sync() (localOnly []string, err error) {
	if r.LocalOnly() {
		return nil, nil
	}
	// Push this clone's pending lane events first, so the fetch below never
	// sees them as missing. If that push fails they stay local, and the loop
	// below leaves any lane that is ahead of the remote alone.
	flushed := r.Pending()
	if err := r.Flush(); err != nil && !errors.Is(err, ErrMoved) {
		r.saveSyncState(err)
		return nil, fmt.Errorf("remote %s: pushing pending events: %w", r.Remote, err)
	}
	before, _, err := r.Tips("refs/tafereel/")
	if err != nil {
		return nil, err
	}
	seen, err := r.remoteView()
	if err != nil {
		return nil, err
	}
	if err := r.fetchAll(); err != nil {
		r.saveSyncState(err)
		return nil, err
	}
	remote, err := r.remoteView()
	if err != nil {
		return nil, err
	}
	var ops, forked []string
	// An agent whose event lane forked (another clone writing as it) forked
	// its text store too; that store is merged, not taken as a redaction.
	forkedAgent := map[string]bool{}
	for ref, oid := range remote {
		if strings.HasPrefix(ref, LanePrefix) && !isTextRef(ref) && before[ref] != "" && before[ref] != oid && !r.isAncestor(before[ref], oid) && !r.isAncestor(oid, before[ref]) {
			forkedAgent[path.Dir(ref)] = true
		}
	}
	rewritten := false
	var kept []string
	for ref, oid := range remote {
		if strings.HasPrefix(ref, LanePrefix) && before[ref] != "" && before[ref] != oid && r.isAncestor(oid, before[ref]) {
			// This clone's events, not yet pushed, are never dropped. If the
			// remote had more of them at the last sync, it moved the lane
			// back: named, and the next flush pushes the rest again.
			if was := seen[ref]; !isTextRef(ref) && was != "" && !r.extends(was, oid) {
				kept = append(kept, ref)
			}
			continue
		}
		if guarded(ref) && before[ref] != "" && !r.extends(before[ref], oid) {
			if strings.HasPrefix(ref, LanePrefix) && !r.isAncestor(before[ref], oid) {
				// Another clone writing as the same agent forked the lane.
				// This clone's events are kept and the fork named, since
				// they cannot publish.
				forked = append(forked, ref)
				continue
			}
			// The remote moved this ref back, or onto a history whose first
			// parents skip what this clone holds: kept, and named.
			kept = append(kept, ref)
			continue
		}
		if isTextRef(ref) && before[ref] != "" && before[ref] != oid && !r.isAncestor(before[ref], oid) {
			// A redaction rewrote this text store. Texts this clone added
			// since it last saw the remote go on top of the new store.
			rewritten = true
			from := seen[ref]
			if forkedAgent[path.Dir(ref)] {
				from = oid // a fork: replay the texts the remote lacks
			}
			if from != "" && from != before[ref] && (from == oid || r.isAncestor(from, before[ref])) {
				tip, err := r.replayTexts(from, before[ref], oid)
				if err != nil {
					return nil, err
				}
				oid = tip
			}
		}
		if before[ref] != oid {
			old := before[ref]
			if old == "" {
				old = zeroOID
			}
			ops = append(ops, "update "+ref+" "+oid+" "+old)
		}
	}
	wasKept := map[string]bool{}
	for _, ref := range r.LastSync().Kept {
		wasKept[ref] = true
	}
	for ref, oid := range before {
		if _, ok := remote[ref]; ok {
			continue
		}
		if guarded(ref) && !r.superseded(ref, oid, remote) {
			// Deleted on the remote with nothing written past it. A lane
			// the remote lacks is pushed back by this clone's next flush.
			if _, was := seen[ref]; was || wasKept[ref] || r.published(ref, oid, remote) {
				kept = append(kept, ref)
			} else {
				localOnly = append(localOnly, ref)
			}
			continue
		}
		if was, ok := seen[ref]; ok && isTextRef(ref) {
			// A redaction emptied this text store. Keep what this clone
			// added since, as a new store.
			rewritten = true
			if was != oid && r.isAncestor(was, oid) {
				tip, err := r.replayTexts(was, oid, "")
				if err != nil {
					return nil, err
				}
				ops = append(ops, "update "+ref+" "+tip+" "+oid)
				continue
			}
		}
		if _, was := seen[ref]; was || r.published(ref, oid, remote) {
			ops = append(ops, "delete "+ref+" "+oid)
		} else {
			localOnly = append(localOnly, ref)
		}
	}
	if len(ops) > 0 {
		sort.Strings(ops)
		if _, err := r.git(strings.Join(ops, "\n")+"\n", "update-ref", "--stdin"); err != nil {
			// A local write landed during the fetch. Leave everything as it
			// is; the remote already has that write, so the next Sync agrees.
			r.saveSyncState(nil)
			return nil, nil
		}
	}
	sort.Strings(localOnly)
	if rewritten {
		// Push what was replayed, and drop the redacted text from disk.
		if err := r.Flush(); err != nil && !errors.Is(err, ErrMoved) {
			r.saveSyncState(err)
			return nil, err
		}
		if err := r.prune(true); err != nil {
			return nil, err
		}
	}
	if len(ops) > 0 {
		r.packRefs()
		r.gcAuto()
	}
	var errs []error
	if len(forked) > 0 {
		sort.Strings(forked)
		errs = append(errs, fmt.Errorf("%w: %s: another clone writes as the same agent; this clone keeps its own events, which cannot publish, and does not see the other clone's", ErrForked, strings.Join(forked, ", ")))
	}
	if len(kept) > 0 {
		sort.Strings(kept)
		errs = append(errs, fmt.Errorf("%w: %s: the remote deleted these or moved them back, which no tafereel write does; this clone keeps its own values and reads from them. To restore them, someone with push access runs, for each: git -C %s push %s +<ref>:<ref>", ErrRolledBack, strings.Join(kept, ", "), r.Dir, r.Remote))
	}
	err = errors.Join(errs...)
	r.saveSyncKept(err, len(ops) > 0 || flushed, kept)
	return localOnly, err
}

// ErrRolledBack is a ref the remote deleted or moved back. No tafereel write
// does either to these refs, so Sync keeps this clone's value and names it.
var ErrRolledBack = errors.New("rolled back on the remote")

// guarded says no tafereel write ever moves ref back or deletes it while
// nothing supersedes it: the policy, objectives, short names, each task's
// head and lease markers, and lanes. Text stores are not guarded, since a
// redaction rewrites them.
func guarded(ref string) bool {
	if strings.HasPrefix(ref, LanePrefix) {
		return !isTextRef(ref)
	}
	if ref == PolicyRef {
		return true
	}
	for _, p := range []string{ObjectivePrefix, KeyPrefix, HeadPrefix, ReadyPrefix, ClaimPrefix, DonePrefix} {
		if strings.HasPrefix(ref, p) {
			return true
		}
	}
	return false
}

// superseded says a lease marker the remote no longer holds was replaced the
// way a transition replaces one: the remote's head for its task has moved
// past it. Only ready, claim and done refs are ever deleted, and only so.
func (r Repo) superseded(ref, oid string, remote map[string]string) bool {
	for _, p := range []string{ReadyPrefix, ClaimPrefix, DonePrefix} {
		if task, ok := strings.CutPrefix(ref, p); ok {
			head := remote[HeadPrefix+task]
			return head != "" && head != oid && r.isAncestor(oid, head)
		}
	}
	return false
}

// extends says next continues old along first parents, the way every reader
// walks a chain (the policy, an objective, a head, a lane): next is old, or
// next's first-parent history reaches old. A merge that keeps old only as a
// second parent does not extend it.
func (r Repo) extends(old, next string) bool {
	if old == next {
		return true
	}
	out, err := r.git("", "rev-list", "--first-parent", "--parents", next, "^"+old)
	if err != nil {
		return false
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	f := strings.Fields(lines[len(lines)-1])
	return len(f) > 1 && f[1] == old
}

// published says a lease marker the remote no longer has was on the remote
// once: it is in the history of the remote's head for its task. The mirror
// alone cannot say so after a sync whose local update failed (another
// process on this clone was writing), since the fetch had already dropped
// the marker from the mirror; without this check such a marker would be kept
// for good and named as written before the clone had a remote.
func (r Repo) published(ref, oid string, remote map[string]string) bool {
	for _, p := range []string{ReadyPrefix, ClaimPrefix, DonePrefix} {
		if task, ok := strings.CutPrefix(ref, p); ok {
			head := remote[HeadPrefix+task]
			return head != "" && r.isAncestor(oid, head)
		}
	}
	return false
}

// ErrForked is a lane two clones wrote as one agent: neither tip contains the
// other, so Sync keeps this clone's and names the fork.
var ErrForked = errors.New("lane forked")

// packRefs packs every loose ref into packed-refs. tafereel runs no git
// maintenance, so without it each ref a sync brings in stays a file and
// every for-each-ref reads them all, which takes seconds cold at tens of
// thousands of refs and milliseconds once packed. A pack after a few new
// refs is quick. It is best effort: a writer holding packed-refs.lock only defers it
// to the next sync.
func (r Repo) packRefs() { _, _ = r.git("", "pack-refs", "--all") }

// gcAuto lets git pack loose objects and merge packs once they pass its own
// thresholds (6,700 loose objects or 50 packs), so a clone that syncs for
// months does not read through ever more packs. Below them it returns as
// fast as any git call; above them git repacks in a process
// it detaches, so no read waits on it.
func (r Repo) gcAuto() { _, _ = r.git("", "gc", "--auto", "--quiet") }

// SyncState is what the last Sync of this clone did, for readers that do not
// sync themselves (the hook) to say how fresh their view is.
type SyncState struct {
	At    int64  // unix seconds
	Error string // "" when it reached the remote
	Quiet int    // syncs in a row that brought nothing, failures included
	// Kept are refs the remote deleted or moved back, held here at this
	// clone's value; a later Sync still names a deletion after the mirror
	// has forgotten the ref.
	Kept []string `json:",omitempty"`
}

func (r Repo) syncStatePath() (string, error) {
	dir, err := r.GitDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tafereel", "sync-state"), nil
}

func (r Repo) saveSyncState(err error) { r.saveSync(err, false) }

func (r Repo) saveSync(err error, moved bool) { r.saveSyncKept(err, moved, r.LastSync().Kept) }

func (r Repo) saveSyncKept(err error, moved bool, kept []string) {
	p, perr := r.syncStatePath()
	if perr != nil {
		return
	}
	last := r.LastSync()
	st := SyncState{At: time.Now().Unix(), Kept: kept}
	if !moved {
		st.Quiet = last.Quiet + 1
	}
	if err != nil {
		st.Error = err.Error()
	}
	b, _ := json.Marshal(st)
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp := fmt.Sprintf("%s.%d.tmp", p, os.Getpid())
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, p)
	}
}

// LastSync returns the state the last Sync left, or a zero SyncState if
// this clone has never synced.
func (r Repo) LastSync() SyncState {
	var st SyncState
	if p, err := r.syncStatePath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			json.Unmarshal(b, &st)
		}
	}
	return st
}

// pushTransact is transact against the remote: one atomic push carrying
// every ref, each conditioned on the oid this clone read. No refspec carries
// "+": a forced refspec overrides --force-with-lease, and the lease is the
// whole point. Transitions also move the task's head (HeadPrefix), so a
// condition on a ref the push does not touch is never needed.
func (r Repo) pushTransact(lines []string) error {
	// Lane events not yet on the remote ride along in the same atomic push,
	// so whatever a transition follows from reaches other clones with it,
	// at no extra request.
	named := map[string]bool{}
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 1 {
			named[f[1]] = true
		}
	}
	remote := r.Remote
	switch {
	case len(lines) > 0 && strings.HasPrefix(strings.Fields(lines[0])[1], LanePrefix) && r.Split():
		remote = r.LaneRemote // a flush: lanes only, to this fleet's lane repo
	case r.Split():
		// Lanes and the coordination repo cannot share one atomic push.
		// Send pending lanes first; should that fail they stay pending for
		// the next flush, and the transition, which never depends on them,
		// goes ahead.
		_ = r.Flush()
	default:
		pending, err := r.pendingLanes()
		if err != nil {
			return err
		}
		for _, l := range pending {
			if !named[strings.Fields(l)[1]] {
				lines = append(lines, l)
			}
		}
	}
	args, local, err := pushArgs(remote, lines)
	if err != nil {
		return err
	}
	// A host refuses some pushes for its own reasons (GitHub refuses some
	// concurrent ones), so those are
	// retried with backoff. A lost race is never retried, unless all that
	// moved was this clone's own lanes, pushed by a flush that ran alongside.
	// An attempt the host applied but reported as failed needs nothing
	// extra: the retry pushes values the remote already holds, which git
	// reports up to date before it checks a lease. A delete has no value to
	// be up to date with, so an attempt the host applied in part (Torn) is
	// finished by pushing only what is left.
	var landed []string // local lines of what earlier attempts landed
	for attempt := 0; ; attempt++ {
		out, err := pushNet(r, args...)
		if err == nil {
			break
		}
		if rest, did := unlanded(out, lines); len(did) > 0 {
			landed = append(landed, did...)
			lines = rest
			var bad error
			if args, local, bad = pushArgs(remote, lines); bad != nil {
				return bad
			}
			if attempt+1 < len(r.backoff()) {
				time.Sleep(backoffFor(r.backoff(), attempt, out))
				continue
			}
		}
		if lostRace(out) || clientSawMove(err.Error()) {
			// Each retry is leased on the lanes' remote tips, so another
			// comes only when the lane really moved again.
			if fixed, ok := r.flushedLanes(remote, lines); ok {
				lines = fixed
				if args, local, err = pushArgs(remote, lines); err != nil {
					return err
				}
				attempt--
				continue
			}
			return fmt.Errorf("transact: %s: %w", remote, ErrMoved)
		}
		if attempt+1 >= len(r.backoff()) || !hostRefused(out+"\n"+err.Error()) {
			// A lane that landed alone tears nothing; a marker deleted does.
			if slices.ContainsFunc(landed, func(l string) bool { return strings.HasPrefix(l, "delete ") }) {
				return fmt.Errorf("transact: push to %s: %w: %w\n%s", remote, ErrTorn, err, strings.TrimSpace(out))
			}
			return fmt.Errorf("transact: push to %s failed after %d attempt(s): %w: %w\n%s", remote, attempt+1, ErrPushFailed, err, strings.TrimSpace(out))
		}
		time.Sleep(backoffFor(r.backoff(), attempt, out+"\n"+err.Error()))
	}
	// The remote holds the new state; apply it here, and to the mirror, so
	// the next Sync knows the remote had these refs. Should this fail, the
	// next Sync corrects it, since the remote is the store. A lane is only
	// ever written here first, by Append, and may have moved on during the
	// push, so only its mirror is set: setting the lane would roll that
	// write back.
	var apply []string
	for _, l := range append(landed, local...) {
		op, rest, _ := strings.Cut(l, " ")
		if !strings.HasPrefix(rest, LanePrefix) {
			apply = append(apply, l)
		}
		ref, oid, _ := strings.Cut(rest, " ")
		apply = append(apply, strings.TrimSpace(op+" "+r.mirrorOf(ref)+" "+oid))
	}
	_, err = r.git(strings.Join(apply, "\n")+"\n", "update-ref", "--stdin")
	return err
}

// unlanded reads the --porcelain output of a failed push for refs the host
// moved all the same (git-receive-pack can apply an atomic push in part; see
// Torn). It returns the lines still to push and, for each line that needs no
// further push, the line that applies it locally; none when nothing moved.
// A landed delete or lane is done with. Any other landed ref stays in the
// push, leased on the value it now has: git sends nothing for it, but refuses
// the rest if another clone moved it since, so a task's head still guards the
// half that is left.
func unlanded(porcelain string, lines []string) (rest, landed []string) {
	moved := map[string]bool{}
	refused := false
	for _, l := range strings.Split(porcelain, "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) < 3 {
			continue
		}
		_, ref, _ := strings.Cut(f[1], ":")
		switch f[0] {
		case "!":
			refused = true
		case " ", "+", "-", "*":
			moved[ref] = true
		}
	}
	if !refused || len(moved) == 0 {
		return lines, nil
	}
	for _, l := range lines {
		f := strings.Fields(l)
		switch {
		case !moved[f[1]]:
			rest = append(rest, l)
		case f[0] == "delete":
			landed = append(landed, "delete "+f[1])
		case strings.HasPrefix(f[1], LanePrefix):
			landed = append(landed, "update "+f[1]+" "+f[2])
		default:
			rest = append(rest, "update "+f[1]+" "+f[2]+" "+f[2])
		}
	}
	return rest, landed
}

// pushArgs turns transaction lines into an atomic push to remote, each ref
// leased on the value the line expects, and the lines that apply the result
// locally.
func pushArgs(remote string, lines []string) (args, local []string, err error) {
	args = []string{"push", "--atomic", "--porcelain", "--no-verify", remote}
	var leases, specs []string
	for _, l := range lines {
		f := strings.Fields(l)
		switch {
		case len(f) == 3 && f[0] == "create":
			leases = append(leases, "--force-with-lease="+f[1]+":")
			specs = append(specs, f[2]+":"+f[1])
			local = append(local, "update "+f[1]+" "+f[2])
		case len(f) == 4 && f[0] == "update":
			old := f[3]
			if old == zeroOID {
				old = ""
			}
			leases = append(leases, "--force-with-lease="+f[1]+":"+old)
			specs = append(specs, f[2]+":"+f[1])
			local = append(local, "update "+f[1]+" "+f[2])
		case len(f) == 3 && f[0] == "delete":
			leases = append(leases, "--force-with-lease="+f[1]+":"+f[2])
			specs = append(specs, ":"+f[1])
			local = append(local, "delete "+f[1])
		default:
			return nil, nil, fmt.Errorf("transact: cannot push %q", l)
		}
	}
	return append(append(args, leases...), specs...), local, nil
}

// flushedLanes reports whether a lost race was only this clone's own lanes
// moving: a flush that pushed them while this push was being made. Only an
// agent writes its lane, so a remote tip that this clone's tip descends from
// is its own earlier push. The lines come back leased on the remote's tips,
// one already there pushed again as up to date, so its mirror is set; ok is
// false when anything else moved.
func (r Repo) flushedLanes(remote string, lines []string) ([]string, bool) {
	var refs []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 1 && strings.HasPrefix(f[1], LanePrefix) {
			refs = append(refs, f[1])
		}
	}
	if len(refs) == 0 {
		return nil, false
	}
	out, err := r.net(append([]string{"ls-remote", remote}, refs...)...)
	if err != nil {
		return nil, false
	}
	tips := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if oid, ref, ok := strings.Cut(l, "\t"); ok {
			tips[ref] = oid
		}
	}
	var fixed []string
	moved := false
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) < 3 || !strings.HasPrefix(f[1], LanePrefix) {
			fixed = append(fixed, l)
			continue
		}
		ref, mine, was := f[1], f[2], ""
		if f[0] == "update" && len(f) == 4 && f[3] != zeroOID {
			was = f[3]
		}
		at := tips[ref]
		switch {
		case at == was:
			fixed = append(fixed, l)
		case at == mine || at != "" && r.isAncestor(at, mine):
			moved = true
			fixed = append(fixed, "update "+ref+" "+mine+" "+at)
		default:
			return nil, false
		}
	}
	return fixed, moved
}

// FlushAfter is how long a lane event may wait on this clone before it is
// pushed: the price of batching, in how late another clone sees it. It is
// the default for Rates.FlushAfter.
var FlushAfter = 2 * time.Second

// Default background sync gaps: the gap after a sync that brought
// something, and the most it stretches to while syncs bring nothing.
var (
	SyncGap    = 2 * time.Second
	SyncGapMax = 30 * time.Second
)

// Rates is how hard a clone may lean on its remote. GitHub gets the
// defaults; a self-hosted server or an enterprise plan with higher limits
// can lower the waits. They are set per clone in git config:
//
//	git config tafereel.flushAfter 500ms
//	git config tafereel.syncGap 1s
//	git config tafereel.syncGapMax 10s
//	git config tafereel.backoff 100ms,200ms,500ms,0
//
// A value that does not parse is ignored, the default kept, and named in Bad.
// Zero means the default; an unbounded clone that wants no wait sets 1ms.
// A value past a bound is clamped to it and named in Clamped: the bounds keep
// a clone, misconfigured or told by a prompt to go faster, from leaning on a
// shared host such as GitHub harder than this. Whoever runs their own server
// lifts them with `git config tafereel.unbounded true`; negative and
// unparseable values are still refused.
type Rates struct {
	FlushAfter, SyncGap, SyncGapMax time.Duration
	Backoff                         []time.Duration // wait before each retry; its length bounds the attempts
	Bad                             []string        // settings that did not parse
	Clamped                         []string        // settings held to a bound
	Unbounded                       bool            // tafereel.unbounded: the bounds are lifted
}

// The bounds no setting may pass.
const (
	MinFlushAfter  = 250 * time.Millisecond
	MinSyncGap     = 500 * time.Millisecond
	MaxSyncGapMax  = 60 * time.Second
	MinBackoffStep = 100 * time.Millisecond
)

func parseRates(config string) Rates {
	var rt Rates
	for _, l := range strings.Split(config, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		if strings.EqualFold(k, "tafereel.unbounded") {
			rt.Unbounded, _ = strconv.ParseBool(strings.TrimSpace(v))
		}
	}
	dur := func(k, v string, into *time.Duration, lo, hi time.Duration) {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			rt.Bad = append(rt.Bad, k+"="+v)
			return
		}
		if rt.Unbounded {
			lo, hi = 0, 0
		}
		if lo > 0 && d < lo {
			rt.Clamped = append(rt.Clamped, fmt.Sprintf("%s=%s raised to %s", k, v, lo))
			d = lo
		}
		if hi > 0 && d > hi {
			rt.Clamped = append(rt.Clamped, fmt.Sprintf("%s=%s lowered to %s", k, v, hi))
			d = hi
		}
		*into = d
	}
	for _, l := range strings.Split(config, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		v = strings.TrimSpace(v)
		switch strings.ToLower(k) {
		case "tafereel.flushafter":
			dur(k, v, &rt.FlushAfter, MinFlushAfter, 0)
		case "tafereel.syncgap":
			dur(k, v, &rt.SyncGap, MinSyncGap, MaxSyncGapMax)
		case "tafereel.syncgapmax":
			dur(k, v, &rt.SyncGapMax, MinSyncGap, MaxSyncGapMax)
		case "tafereel.backoff":
			var b []time.Duration
			for _, p := range strings.Split(v, ",") {
				d, err := time.ParseDuration(strings.TrimSpace(p))
				if err != nil || d < 0 {
					b = nil
					rt.Bad = append(rt.Bad, k+"="+v)
					break
				}
				b = append(b, d)
			}
			clamped := false
			for i := range b {
				if !rt.Unbounded && b[i] < MinBackoffStep {
					b[i], clamped = MinBackoffStep, true
				}
			}
			if clamped {
				rt.Clamped = append(rt.Clamped, fmt.Sprintf("%s=%s: each step raised to at least %s", k, v, MinBackoffStep))
			}
			if len(b) > 0 {
				rt.Backoff = b
			}
		}
	}
	return rt
}

// FlushDelay is how long this clone lets lane events wait before pushing.
func (r Repo) FlushDelay() time.Duration {
	if r.Rates.FlushAfter > 0 {
		return r.Rates.FlushAfter
	}
	return FlushAfter
}

func (r Repo) backoff() []time.Duration {
	if len(r.Rates.Backoff) > 0 {
		return r.Rates.Backoff
	}
	return pushBackoff
}

// NextSyncGap is how long after the last sync a background sync is due.
// It doubles with each sync in a row that brought nothing, failed ones
// included, up to the maximum, and drops back once one brings something: a
// quiet workspace or an unreachable host is asked less and less often.
func (r Repo) NextSyncGap() time.Duration { return r.gapAfter(r.LastSync()) }

func (r Repo) gapAfter(last SyncState) time.Duration {
	base, max := SyncGap, SyncGapMax
	if r.Rates.SyncGap > 0 {
		base = r.Rates.SyncGap
	}
	if r.Rates.SyncGapMax > 0 {
		max = r.Rates.SyncGapMax
	}
	gap := base
	for i := 0; i < last.Quiet && gap < max; i++ {
		gap *= 2
	}
	if gap > max {
		gap = max
	}
	return gap
}

// SyncDue reports whether a background sync should run now.
func (r Repo) SyncDue() bool { return r.SyncDueAfter(r.LastSync()) }

// SyncDueAfter is SyncDue for a sync record the caller already read, so a
// hot path reads it once.
func (r Repo) SyncDueAfter(last SyncState) bool {
	return !r.LocalOnly() && time.Since(time.Unix(last.At, 0)) >= r.gapAfter(last)
}

// Flush pushes every lane event this clone holds that the remote does not,
// in one atomic push. With nothing pending it makes no request.
func (r Repo) Flush() error {
	if r.LocalOnly() {
		return nil
	}
	pending, err := r.pendingLanes()
	if err != nil || len(pending) == 0 {
		return err
	}
	return r.pushTransact(pending)
}

// Pending reports whether this clone holds lane events the remote does not.
func (r Repo) Pending() bool {
	p, err := r.pendingLanes()
	return err == nil && len(p) > 0
}

// pendingLanes lists, as transaction lines, each lane ref this clone holds
// ahead of what the last sync or push saw on the remote.
func (r Repo) pendingLanes() ([]string, error) {
	if r.LocalOnly() {
		return nil, nil
	}
	local, _, err := r.Tips(LanePrefix)
	if err != nil {
		return nil, err
	}
	mirror, _, err := r.Tips(MirrorPrefix + "lanes/")
	if err != nil {
		return nil, err
	}
	peers := map[string]bool{} // lanes another fleet's repo holds: theirs, never pushed from here
	if r.Split() {
		if mirror, _, err = r.Tips(LaneMirrorPrefix + r.LaneRemote + "/"); err != nil {
			return nil, err
		}
		for _, src := range r.laneSources()[1:] {
			p := LaneMirrorPrefix + src + "/"
			theirs, _, err := r.Tips(p)
			if err != nil {
				return nil, err
			}
			for ref := range theirs {
				peers[LanePrefix+strings.TrimPrefix(ref, p)] = true
			}
		}
	}
	var out []string
	for ref, oid := range local {
		if peers[ref] {
			continue
		}
		seen := mirror[r.mirrorOf(ref)]
		switch {
		case seen == oid:
		case seen == "":
			out = append(out, "create "+ref+" "+oid)
		case r.isAncestor(seen, oid):
			out = append(out, "update "+ref+" "+oid+" "+seen)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (r Repo) isAncestor(a, b string) bool {
	_, err := r.git("", "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// pushNet runs a push; tests replace it to make a host refuse.
var pushNet = func(r Repo, args ...string) (string, error) { return r.net(args...) }

// pushBackoff is the wait before each retry of a push the host refused;
// its length bounds the attempts.
var pushBackoff = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 0}

// hostBusy matches a host saying it is overloaded, as opposed to one push
// failing: those wait four times longer, so a fleet stops piling on.
var hostBusy = regexp.MustCompile(`repository is too busy|HTTP 429|error: 429`)

// jitter spreads a wait over [d/2, 3d/2), so clones the host refused at
// once do not all retry at once. Tests replace it.
var jitter = func(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return d/2 + time.Duration(rand.Int64N(int64(d)))
}

// backoffFor is the wait before retry attempt+1. git does not pass HTTP
// headers through, so a 429's Retry-After cannot be read; the longer wait
// on a busy host stands in for it.
func backoffFor(schedule []time.Duration, attempt int, out string) time.Duration {
	d := schedule[attempt]
	if hostBusy.MatchString(out) {
		d *= 4
	}
	return jitter(d)
}

// hostRefusal matches the reasons a host gives for refusing a push that has
// nothing to do with the refs it named, as GitHub gave them under load.
var hostRefusal = regexp.MustCompile(`\((failed|Internal Server Error|missing necessary objects)\)|Internal Server Error|repository is too busy|HTTP (429|5\d\d)|index-pack failed|unable to write file|unexpected disconnect|RPC failed|Could not resolve host|Connection (reset|timed out)`)

// hostRefused reports whether a failed push is worth retrying.
func hostRefused(out string) bool { return hostRefusal.MatchString(out) }

// movedLock is GitHub's reason for a ref that moved under the push, or was
// already deleted. The ref name between the quotes is matched as anything.
var movedLock = regexp.MustCompile(`^cannot lock ref '[^']*': (is at [0-9a-f]{40} but expected [0-9a-f]{40}|unable to resolve reference '[^']*')$`)

// atomicAbort is git's message when an atomic push stops client-side before
// sending anything; the number is git's ref status for the first bad ref.
var atomicAbort = regexp.MustCompile(`atomic push failed for ref \S+\. status: (\d+)`)

// clientSawMove reports an atomic push the client refused because a ref had
// moved: status 2 non-fast-forward, 3 already exists, 5 fetch first, 6 needs
// force, 7 stale lease (git's ref status values in remote.h).
func clientSawMove(stderr string) bool {
	m := atomicAbort.FindStringSubmatch(stderr)
	if m == nil {
		return false
	}
	switch m[1] {
	case "2", "3", "5", "6", "7":
		return true
	}
	return false
}

// lostRace reports, from push --porcelain output, that the push reached the
// remote and was refused because a ref had moved, as opposed to never
// arriving or being refused for another reason (no permission, a protected
// ref, a hook), which must not read as a lost race. Only the reason in
// parentheses is read, and only its shape: a ref name inside it never is.
//
// Each refused ref's reason is one of three kinds. A move: "stale info"
// (the client saw it), "atomic transaction failed" (the server saw it and
// failed the batch), or GitHub's "cannot lock ref '<ref>': is at <oid> but
// expected <oid>" and, for a delete of a ref already gone, "cannot lock ref
// '<ref>': unable to resolve reference '<ref>'". Collateral: GitHub fails
// the batch's other refs with "missing necessary objects", and git, having
// stopped client-side, with "atomic push failed"; either counts only beside
// a move. Anything else means the push was not a lost race.
func lostRace(porcelain string) bool {
	moved := false
	for _, l := range strings.Split(porcelain, "\n") {
		if !strings.HasPrefix(l, "!") {
			continue
		}
		// "!<tab>from:to<tab>[status] (reason)": a ref name may hold any
		// character but a tab, so the reason is read from the third field.
		f := strings.SplitN(l, "\t", 3)
		if len(f) < 3 {
			return false
		}
		open := strings.Index(f[2], "(")
		if open < 0 || !strings.HasSuffix(f[2], ")") {
			return false
		}
		reason := f[2][open+1 : len(f[2])-1]
		switch {
		case reason == "stale info", reason == "atomic transaction failed",
			reason == "fetch first", reason == "non-fast-forward",
			movedLock.MatchString(reason):
			moved = true
		case reason == "missing necessary objects", reason == "atomic push failed":
		default:
			return false
		}
	}
	return moved
}
