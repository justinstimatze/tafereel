package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"sync/atomic"
)

// Tips returns every ref under the prefixes with the oid it points at, and
// the hash of that vector. The hash is the cache key for everything derived
// from those refs: equal hashes mean every cached answer is still exact.
func (r Repo) Tips(prefixes ...string) (map[string]string, string, error) {
	if len(prefixes) == 1 && prefixes[0] == "refs/tafereel/" {
		wholeListings.Add(1)
	}
	args := append([]string{"for-each-ref", "--format=%(refname) %(objectname)"}, prefixes...)
	out, err := r.git("", args...)
	if err != nil {
		return nil, "", err
	}
	tips := map[string]string{}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	sort.Strings(lines)
	for _, l := range lines {
		if ref, oid, ok := strings.Cut(l, " "); ok {
			tips[ref] = oid
		}
	}
	h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return tips, hex.EncodeToString(h[:]), nil
}

// wholeListings counts listings of every workspace ref, for tests and
// measurement: the costliest git call a read makes.
var wholeListings atomic.Int64

// WholeListings is how many times this process has listed every workspace ref.
func WholeListings() int64 { return wholeListings.Load() }

// Reader keeps what it has read between calls, so a read costs in what moved:
// one for-each-ref when nothing did, and only new commits per lane when
// something did. Signature verdicts are cached by oid.
type Reader struct {
	// OpenOnly lets Read skip finished tasks when it loads a snapshot.
	OpenOnly bool
	// Slim makes Read keep, between reads, the state with its finished
	// tasks held Slim and an index of where each task's events and texts
	// are, in place of every event and text: what a long-running reader
	// (the MCP server) holds. A change then refolds only the tasks it
	// touched (Refold); Whole reads a finished task whole.
	Slim bool
	tips map[string]string // Slim: every ref the state was folded from
	idx  *slimIndex
	objs map[string]Objective // Slim: the objectives as of tips
	Repo Repo
	Keys Auth
	seen *Verified
	// snapDropped is what a snapshot said was dropped, while the reader
	// holds a loaded snapshot and has read no lane itself.
	snapDropped []Dropped

	vector  string
	lanes   map[string]string     // lane ref -> tip read
	events  map[string][]Recorded // lane ref -> its events, oldest first
	dropped map[string][]Dropped
	texts   map[string]map[string]string // text store ref -> sha256 -> text
	textTip map[string]string            // text store ref -> tip read
	state   *State

	// Stats, for tests and measurement.
	CommitsRead int
	Refolds     int // Slim: reads that folded only the touched tasks
}

// A Reader with OpenOnly set may return a state without its Done and
// closed tasks (State.OpenOnly), when it can load one from the snapshot
// that fast; a reader that folds the lanes itself returns every task.
func NewReader(r Repo, k Auth) *Reader {
	return &Reader{Repo: r, Keys: k, seen: r.verified(),
		lanes: map[string]string{}, events: map[string][]Recorded{}, dropped: map[string][]Dropped{},
		texts: map[string]map[string]string{}, textTip: map[string]string{}}
}

// Pulse reports whether anything tafereel derives from has moved since the last
// Read, without reading a single object.
func (rd *Reader) Pulse() (bool, error) {
	_, h, err := rd.Repo.Tips("refs/tafereel/")
	if err != nil {
		return false, err
	}
	return h != rd.vector, nil
}

// Read returns the folded state, reusing everything that did not move.
func (rd *Reader) Read() (*State, []Dropped, error) {
	all, h, err := rd.Repo.Tips("refs/tafereel/")
	if err != nil {
		return nil, nil, err
	}
	if h == rd.vector && rd.state != nil {
		return rd.state, rd.allDropped(), nil
	}
	if rd.state == nil { // a fresh reader: the last fold may still hold
		if st, snap, ok := rd.Repo.loadSnapshot(h, rd.Keys, rd.OpenOnly && !rd.Slim, rd.Slim); ok {
			rd.state, rd.vector, rd.snapDropped = st, snap.Vector, snap.Dropped
			if rd.Slim { // loaded with its finished tasks slim
				rd.tips, rd.idx, rd.objs = snap.Tips, newSlimIndex(), nil
				if rd.tips == nil {
					rd.tips = all
				}
			}
			if rd.vector == h {
				return rd.state, rd.snapDropped, nil
			}
			// An older snapshot: refold from the tips it was made from.
		}
	}
	if rd.Slim && rd.tips != nil {
		st, ok, err := rd.refold(all, h)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			rd.Refolds++
			rd.state, rd.vector = st, h
			return st, rd.snapDropped, nil
		}
		rd.tips, rd.idx, rd.objs = nil, nil, nil // what it cannot refold, it folds whole
	}
	if os.Getenv("GOGC") == "" {
		defer debug.SetGCPercent(debug.SetGCPercent(foldGCPercent))
	}
	rd.snapDropped = nil
	seen := map[string]bool{}
	for ref, tip := range all {
		if !strings.HasPrefix(ref, LanePrefix) {
			continue
		}
		seen[ref] = true
		if isTextRef(ref) {
			if err := rd.readTextStore(ref, tip); err != nil {
				return nil, nil, err
			}
			continue
		}
		old := rd.lanes[ref]
		if old == tip {
			continue
		}
		rng := tip
		if old != "" && rd.isAncestor(old, tip) {
			rng = old + ".." + tip
		} else {
			rd.events[ref], rd.dropped[ref] = nil, nil // rewritten lane: reread it
		}
		dropped, err := rd.readRange(ref, rng, func(e Recorded) { rd.events[ref] = append(rd.events[ref], e) })
		if err != nil {
			return nil, nil, err
		}
		rd.dropped[ref] = append(rd.dropped[ref], dropped...)
		rd.lanes[ref] = tip
	}
	for ref := range rd.lanes {
		if !seen[ref] {
			delete(rd.lanes, ref)
			delete(rd.events, ref)
			delete(rd.dropped, ref)
		}
	}
	for ref := range rd.textTip {
		if !seen[ref] {
			delete(rd.textTip, ref)
			delete(rd.texts, ref)
		}
	}
	fences, markers, err := rd.Repo.LeaseRecord(rd.Keys)
	if err != nil {
		return nil, nil, err
	}
	done, err := rd.Repo.List(DonePrefix, rd.Keys)
	if err != nil {
		return nil, nil, err
	}
	objs, err := rd.Repo.objectivesAt(all, rd.Keys)
	if err != nil {
		return nil, nil, err
	}
	// Texts are looked up across the stores, never merged into one more
	// index, and each event is held once: a slim reader lets each lane go
	// as it is copied, before the fold allocates.
	stores := make([]map[string]string, 0, len(rd.texts))
	for _, m := range rd.texts {
		stores = append(stores, m)
	}
	n := 0
	for _, lane := range rd.events {
		n += len(lane)
	}
	evs := make([]Recorded, 0, n)
	for ref, lane := range rd.events {
		for _, e := range lane {
			e.Event = inflate(e.Event, stores...)
			evs = append(evs, e)
		}
		if rd.Slim {
			delete(rd.events, ref)
		}
	}
	dropped := rd.allDropped()
	if rd.Slim { // keep none of what the state is folded from
		rd.tips, rd.idx, rd.objs, rd.snapDropped = all, newSlimIndex(), nil, dropped
		rd.lanes, rd.events, rd.dropped = map[string]string{}, map[string][]Recorded{}, map[string][]Dropped{}
		rd.texts, rd.textTip = map[string]map[string]string{}, map[string]string{}
	}
	rd.state, rd.vector = FoldWith(evs, Opts{Fences: fences, Markers: markers, Auth: rd.Keys, Done: done, Objectives: objs}), h
	rd.state.Tip = h
	rd.seen.save()
	rd.Repo.saveSnapshot(h, rd.Keys, rd.state, dropped, all)
	if rd.Slim { // and the state slim
		rd.state = rd.state.Slimmed()
	}
	return rd.state, dropped, nil
}

// foldGCPercent is the collector's target while a reader folds whole,
// unless the operator set GOGC. A full fold allocates several times what it
// keeps; at the default 100 the heap reaches twice the live data before a
// collection, and at 20 the fold takes no longer (5,700 tasks, 6-7 s
// either way).
var foldGCPercent = 20

func (rd *Reader) allDropped() []Dropped {
	if rd.snapDropped != nil && len(rd.lanes) == 0 {
		return rd.snapDropped
	}
	var d []Dropped
	refs := make([]string, 0, len(rd.dropped))
	for ref := range rd.dropped {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	for _, ref := range refs {
		d = append(d, rd.dropped[ref]...)
	}
	return d
}

func (rd *Reader) isAncestor(a, b string) bool {
	_, err := rd.Repo.git("", "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// readChunk is how many commits readRange holds raw at once.
var readChunk = 1000

// readRange reads the lane commits in rng, oldest first, handing each
// event that checks out to each and returning the ones dropped.
func (rd *Reader) readRange(ref, rng string, each func(Recorded)) ([]Dropped, error) {
	agent := laneAgent(ref)
	list, err := rd.Repo.git("", "rev-list", "--reverse", rng)
	if err != nil {
		return nil, err
	}
	oids := strings.Fields(list)
	var dropped []Dropped
	// In chunks, so a lane of tens of thousands of events (an importer's)
	// never has all its raw commits in memory at once.
	for len(oids) > 0 {
		n := min(len(oids), readChunk)
		specs := make([]string, 0, 2*n)
		for _, o := range oids[:n] {
			specs = append(specs, o, o+":event.json")
		}
		oids = oids[n:]
		objs, err := rd.Repo.readObjects(specs)
		if err != nil {
			return nil, err
		}
		rd.CommitsRead += n
		for i := 0; i < len(objs); i += 2 {
			rec, reason := checkCommit(agent, objs[i], objs[i+1], rd.Keys, rd.seen)
			if reason != "" {
				dropped = append(dropped, Dropped{ID: objs[i].oid, Lane: ref, Reason: reason})
				continue
			}
			each(rec)
		}
	}
	return dropped, nil
}

func laneAgent(ref string) string {
	agent, _, _ := strings.Cut(strings.TrimPrefix(ref, LanePrefix), "/")
	return agent
}

// readTextStore brings a text store up to tip: only the new commits when it
// moved forward, all of it when a redaction rewrote it.
func (rd *Reader) readTextStore(ref, tip string) error {
	old := rd.textTip[ref]
	if old == tip {
		return nil
	}
	rng := tip
	if old != "" && rd.isAncestor(old, tip) {
		rng = old + ".." + tip
	} else {
		rd.texts[ref] = nil
	}
	got, err := rd.Repo.readTexts(rng)
	if err != nil {
		return err
	}
	if rd.texts[ref] == nil {
		rd.texts[ref] = map[string]string{}
	}
	for h, t := range got {
		rd.texts[ref][h] = t
	}
	rd.textTip[ref] = tip
	return nil
}
