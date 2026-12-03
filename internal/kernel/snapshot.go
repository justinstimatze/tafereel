package kernel

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// Two caches let a fresh process skip work an earlier one did. Both live in
// the clone's git directory under tafereel/, beside the sync record, and both
// are only ever an optimisation: a missing, torn or foreign file means the
// work is done again, never that anything is accepted unchecked. Whoever can
// write that directory can already rewrite the clone's refs, so the files
// trust no one the clone does not.
//
//   - verified: a first line naming the checking code (verdictHeader), then one line per signature
//     already checked, "<commit oid> <public key hex>". A commit's bytes are
//     fixed by its oid, so "this commit carries a valid signature by this
//     key" stays true whatever the policy later says (authority is judged on
//     every fold) for as long as the code that checked it is the same: a
//     file written by other checking code is ignored and rewritten.
//   - snapshot: the last fold, keyed by the tip vector, the authority it was
//     judged under, and the binary that folded it. An unchanged workspace
//     loads it and reads no object at all.

// Verified is the process's shared record of checked signatures for one
// clone, loaded from disk the first time a signature is looked up: a reader
// served from the snapshot reads no lane and never needs it.
type Verified struct {
	mu     sync.Mutex
	ok     map[verdictKey]struct{}
	fresh  []string // checked in this process, not yet saved
	path   string
	loaded bool
	stale  bool // the file on disk is missing or another code's: rewrite it
}

// verdictKey is a digest of "<oid> <pub hex>": a fixed 32 bytes where the
// text runs past 100, on a record of one entry per commit.
type verdictKey [32]byte

func keyOf(line string) verdictKey { return sha256.Sum256([]byte(line)) }

var (
	verifiedMu sync.Mutex
	verifiedBy = map[string]*Verified{} // git dir -> its record
)

// newVerified is a record held in memory only.
func newVerified() *Verified { return &Verified{ok: map[verdictKey]struct{}{}, loaded: true} }

// verified returns this clone's record, loading it once per process.
func (r Repo) verified() *Verified {
	verifiedMu.Lock()
	if v := verifiedBy["dir:"+r.Dir]; v != nil { // no git call for a clone already open
		verifiedMu.Unlock()
		return v
	}
	verifiedMu.Unlock()
	dir, err := r.GitDir()
	if err != nil {
		return newVerified()
	}
	verifiedMu.Lock()
	defer verifiedMu.Unlock()
	if v := verifiedBy[dir]; v != nil {
		verifiedBy["dir:"+r.Dir] = v
		return v
	}
	v := &Verified{ok: map[verdictKey]struct{}{}, path: filepath.Join(dir, "tafereel", "verified")}
	verifiedBy[dir], verifiedBy["dir:"+r.Dir] = v, v
	return v
}

// load reads the record from disk once; v.mu is held.
func (v *Verified) load() {
	if v.loaded {
		return
	}
	v.loaded = true
	v.stale = true
	f, err := os.Open(v.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() || sc.Text() != verdictHeader {
		return
	}
	v.stale = false
	for sc.Scan() {
		if oid, pub, ok := strings.Cut(sc.Text(), " "); ok && isHex(oid, 40, 64) && isHex(pub, 64, 64) {
			v.ok[keyOf(sc.Text())] = struct{}{}
		}
	}
}

func isHex(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (v *Verified) has(oid string, pub ed25519.PublicKey) bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	_, ok := v.ok[keyOf(oid+" "+hex.EncodeToString(pub))]
	return ok
}

func (v *Verified) add(oid string, pub ed25519.PublicKey) {
	if v == nil {
		return
	}
	line := oid + " " + hex.EncodeToString(pub)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	if _, ok := v.ok[keyOf(line)]; !ok {
		v.ok[keyOf(line)] = struct{}{}
		v.fresh = append(v.fresh, line)
	}
}

// save appends what this process checked. One write per call, so concurrent
// processes interleave whole lines; a torn line fails isHex and is skipped.
func (v *Verified) save() {
	if v == nil || v.path == "" {
		return
	}
	v.mu.Lock()
	lines := v.fresh
	v.fresh = nil
	v.mu.Unlock()
	if len(lines) == 0 {
		return
	}
	if os.MkdirAll(filepath.Dir(v.path), 0o700) != nil {
		return
	}
	v.mu.Lock()
	flag, head := os.O_APPEND, ""
	if v.stale {
		flag, head, v.stale = os.O_TRUNC, verdictHeader+"\n", false
	}
	v.mu.Unlock()
	f, err := os.OpenFile(v.path, flag|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	f.WriteString(head + strings.Join(lines, "\n") + "\n")
	f.Close()
}

// verdictHeader opens a verdict file written by this checking code: a hash
// of the Go version and sshsig's source, which holds both the check and the
// split of a commit into its signed bytes and signature. A kernel change
// keeps every verdict (rechecking all 49,193 on the 5,704-task copy takes a
// cold fold from 9.1 s to 16.3 s).
var verdictHeader = "checks " + foldID(runtime.Version(), sshsig.Source)

// forgetVerified drops the process's records, as a new process would start.
func forgetVerified() {
	verifiedMu.Lock()
	verifiedBy = map[string]*Verified{}
	verifiedMu.Unlock()
}

// SignatureChecks counts ed25519 verifications this process ran, for tests
// and measurement.
var SignatureChecks int64

// authFingerprint names the authority a fold was judged under: a policy by
// its tip version (its whole chain is in the refs, so the tip fixes every
// key and role), a key list by its contents. Any other Auth has none, and
// gets no snapshot.
func authFingerprint(a Auth) string {
	switch a := a.(type) {
	case *Policy:
		return "policy " + a.OID
	case Keys:
		ids := make([]string, 0, len(a))
		for id, k := range a {
			ids = append(ids, id+"="+hex.EncodeToString(k))
		}
		sort.Strings(ids)
		h := sha256.Sum256([]byte(strings.Join(ids, "\n")))
		return "keys " + hex.EncodeToString(h[:])
	}
	return ""
}

// FoldID names the code that folded a snapshot, so a build that folds
// differently never reads an older build's result: a hash of the Go
// version, this package's own source (the fold and the state's shape) and
// sshsig's (which signatures the fold accepts). A rebuild that leaves both
// alone keeps the snapshot.
var FoldID = foldID(runtime.Version(), source, sshsig.Source)

//go:embed *.go
var source embed.FS

// foldSources is every file of the package FoldID hashes: its non-test Go
// source.
func foldSources(fsys fs.FS) []string {
	names, _ := fs.Glob(fsys, "*.go")
	var out []string
	for _, n := range names {
		if !strings.HasSuffix(n, "_test.go") {
			out = append(out, n)
		}
	}
	return out
}

func foldID(goVersion string, packages ...fs.FS) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", goVersion)
	for i, fsys := range packages {
		for _, n := range foldSources(fsys) {
			b, err := fs.ReadFile(fsys, n)
			if err != nil {
				return ""
			}
			fmt.Fprintf(h, "%d %s %d\n", i, n, len(b))
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// A snapshot is two files written together: the header with every open
// task, and beside it the finished (Done or closed) tasks, which most reads
// never need. Both carry the vector they were folded at, so a pair from two
// different folds is refused.
type snapshot struct {
	Vector   string    `json:"vector"`
	Auth     string    `json:"auth"`
	Fold     string    `json:"fold"`
	State    *State    `json:"state"`
	Activity []Act     `json:"activity"`
	Dropped  []Dropped `json:"dropped"`
	Finished *Finished `json:"finished"`
	// Tips is every ref the fold was made from, so a Slim reader can load a
	// snapshot older than the refs and refold only what moved since.
	Tips map[string]string `json:"tips,omitempty"`
}

type finishedFile struct {
	Vector string `json:"vector"`
}

// A snapshot file is its header on the first line, then one line per task,
// so neither writing nor reading one holds the whole file in memory: on a
// large workspace that is tens of MB, which would double a server's peak.
type taskLine struct {
	ID   string `json:"id"`
	Task *Task  `json:"task"`
}

// writeLines writes path atomically: header, then each task of tasks in id
// order. It first clears what killed writers of path left behind.
func writeLines(path string, header any, tasks map[string]*Task) bool {
	sweepTemps(path, time.Now())
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return false
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	err = enc.Encode(header)
	for _, id := range slices.Sorted(maps.Keys(tasks)) {
		if err == nil {
			err = enc.Encode(taskLine{id, tasks[id]})
		}
	}
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return false
	}
	return os.Rename(tmp, path) == nil
}

// sweepTemps removes the temporary files that writers of path left when
// they were killed between writing and renaming: siblings named exactly
// <path>.<pid>.tmp and older than an hour. A snapshot writes in seconds, so
// no live writer's file is that old; a killed one's would stay for good, as
// it is named by a pid no later process reuses on purpose. It is best
// effort: whatever it cannot read or remove waits for the next write.
func sweepTemps(path string, now time.Time) {
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		pid, ok := strings.CutPrefix(e.Name(), base+".")
		if pid, ok = strings.CutSuffix(pid, ".tmp"); !ok || pid == "" || strings.Trim(pid, "0123456789") != "" {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > time.Hour {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// readLines reads a file writeLines wrote into header and returns its
// tasks, each passed through keep (when it is not nil) as it is read.
func readLines(path string, header any, keep func(*Task) *Task) (map[string]*Task, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(f))
	if err := dec.Decode(header); err != nil {
		return nil, err
	}
	tasks := map[string]*Task{}
	for {
		var l taskLine
		switch err := dec.Decode(&l); {
		case err == io.EOF:
			return tasks, nil
		case err != nil:
			return nil, err
		case l.Task == nil:
			return nil, fmt.Errorf("%s: a task line without a task", path)
		}
		if keep != nil {
			l.Task = keep(l.Task)
		}
		tasks[l.ID] = l.Task
	}
}

func (r Repo) snapshotPath() string {
	dir, err := r.GitDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "tafereel", "snapshot")
}

// loadSnapshot returns the saved fold if it was made from exactly this
// vector, under this authority, by this binary. openOnly skips the finished
// tasks' file and returns a state marked OpenOnly. slim reads each finished
// task Slim as it goes and leaves out Activity, so the load never holds
// more than one whole finished task; it also takes a snapshot made from an
// older vector, when it records the tips it was made from (s.Tips), for
// the reader to refold from there.
func (r Repo) loadSnapshot(vector string, a Auth, openOnly, slim bool) (*State, *snapshot, bool) {
	fp, p := authFingerprint(a), r.snapshotPath()
	if fp == "" || p == "" || FoldID == "" {
		return nil, nil, false
	}
	var s snapshot
	open, err := readLines(p, &s, nil)
	current := s.Vector == vector || (slim && s.Tips != nil)
	if err != nil || !current || s.Auth != fp || s.Fold != FoldID || s.State == nil {
		return nil, nil, false
	}
	s.State.Activity, s.State.Tip, s.State.Finished = s.Activity, s.Vector, s.Finished
	s.State.Tasks = open
	if openOnly {
		s.State.OpenOnly = true
		return s.State, &s, true
	}
	var f finishedFile
	var keep func(*Task) *Task
	if slim {
		keep = (*Task).Slim
		s.State.Activity = nil
	}
	fin, err := readLines(p+".finished", &f, keep)
	if err != nil || f.Vector != s.Vector {
		return nil, nil, false
	}
	for id, t := range fin {
		s.State.Tasks[id] = t
	}
	st := s.State
	s.State, s.Activity = nil, nil // the caller keeps the state, not these
	return st, &s, true
}

func (r Repo) saveSnapshot(vector string, a Auth, st *State, dropped []Dropped, tips map[string]string) {
	fp, p := authFingerprint(a), r.snapshotPath()
	if fp == "" || p == "" || FoldID == "" || st.OpenOnly {
		return
	}
	open := *st
	open.Tasks = nil
	openTasks, finTasks := map[string]*Task{}, map[string]*Task{}
	counts := &Finished{ByObj: map[string][2]int{}}
	for id, t := range st.Tasks {
		if !t.IsFinished() {
			openTasks[id] = t
			continue
		}
		finTasks[id] = t
		if t.Done != nil {
			counts.Done++
		} else {
			counts.Closed++
		}
		if t.Objective != "" {
			c := counts.ByObj[t.Objective]
			c[0]++
			if t.Done != nil {
				c[1]++
			}
			counts.ByObj[t.Objective] = c
		}
	}
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	if writeLines(p+".finished", finishedFile{Vector: vector}, finTasks) {
		writeLines(p, snapshot{Vector: vector, Auth: fp, Fold: FoldID, State: &open, Activity: st.Activity, Dropped: dropped, Finished: counts, Tips: tips}, openTasks)
	}
}
