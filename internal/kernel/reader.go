package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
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
		// Copies: a substring keeps the whole listing alive, and a reader
		// keeps the tips of refs that did not move from listing to listing,
		// so each write would pin another listing of every ref.
		if ref, oid, ok := strings.Cut(l, " "); ok {
			tips[strings.Clone(ref)] = strings.Clone(oid)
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
	// walks and pos are how far each lane has been walked and where each
	// lane commit sits, for the cutoffs a lease end or a retirement names.
	walks map[string]*laneWalk
	pos   map[[20]byte]lanePos
	also  map[[20]byte][]string // the other lanes a commit was read in, the rare case
	// heldUntil is when the earliest event the last read held back for
	// being dated ahead of the reader's clock may count; 0 when none was.
	heldUntil int64
	held      []heldEvent
	heldTasks map[string]bool // tasks the last read marked Held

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
		texts: map[string]map[string]string{}, textTip: map[string]string{},
		walks: map[string]*laneWalk{}, pos: map[[20]byte]lanePos{}}
}

// Pulse reports whether anything tafereel derives from has moved since the last
// Read, without reading a single object.
func (rd *Reader) Pulse() (bool, error) {
	_, h, err := rd.Repo.Tips("refs/tafereel/")
	if err != nil {
		return false, err
	}
	return h != rd.vector || rd.heldDue(), nil
}

// Read returns the folded state, reusing everything that did not move.
func (rd *Reader) Read() (*State, []Dropped, error) {
	all, h, err := rd.Repo.Tips("refs/tafereel/")
	if err != nil {
		return nil, nil, err
	}
	if h == rd.vector && rd.state != nil && !rd.heldDue() {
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
	rd.heldUntil, rd.held = 0, nil
	if rd.Slim && rd.tips != nil {
		st, ok, err := rd.refold(all, h)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			rd.Refolds++
			rd.markHeld(st)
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
		if why := laneRefShape(ref); why != "" {
			rd.events[ref], rd.dropped[ref] = nil, []Dropped{{Lane: ref, Reason: why}}
			continue
		}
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
		stop, dropped, err := rd.readRange(ref, rng, func(e Recorded) { rd.events[ref] = append(rd.events[ref], e) })
		if err != nil {
			return nil, nil, err
		}
		rd.dropped[ref] = append(rd.dropped[ref], dropped...)
		rd.lanes[ref] = stop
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
	read := rd.readTips(all, rd.lanes)
	if rd.Slim { // keep none of what the state is folded from
		rd.tips, rd.idx, rd.objs, rd.snapDropped = read, newSlimIndex(), nil, dropped
		rd.lanes, rd.events, rd.dropped = map[string]string{}, map[string][]Recorded{}, map[string][]Dropped{}
		rd.texts, rd.textTip = map[string]map[string]string{}, map[string]string{}
	}
	rd.state, rd.vector = FoldWith(evs, Opts{Fences: fences, Markers: markers, Auth: rd.Keys, Done: done, Objectives: objs, Place: rd.lanePlace}), h
	rd.state.Tip = h
	rd.seen.save()
	if rd.heldUntil == 0 { // a fold that held an event back is not the fold of h
		rd.Repo.saveSnapshot(h, rd.Keys, rd.state, dropped, all)
	}
	if rd.Slim { // and the state slim
		rd.state = rd.state.Slimmed()
	}
	rd.markHeld(rd.state)
	return rd.state, dropped, nil
}

// foldGCPercent is the collector's target while a reader folds whole,
// unless the operator set GOGC. A full fold allocates several times what it
// keeps; at the default 100 the heap reaches twice the live data before a
// collection, and at 20 a fold of thousands of tasks takes no longer.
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

// readRange reads the lane commits in rng along first parents, oldest
// first, handing each event that checks out to each and returning the ones
// dropped, and the last commit it walked: rng's start, or "", when it walked
// none. A commit merged in from the side is never read. An event dated
// further back than ClockSkew before the latest event the lane kept is
// dropped; at one dated further ahead than ClockSkew of the reader's clock
// the walk stops, so it and everything after it wait for a later read.
func (rd *Reader) readRange(ref, rng string, each func(Recorded)) (string, []Dropped, error) {
	agent := laneAgent(ref)
	from, _, incremental := strings.Cut(rng, "..")
	w := rd.walks[ref]
	if incremental && w == nil { // a reader that has not walked up to from: walk there first
		if _, _, err := rd.readRange(ref, from, func(Recorded) {}); err != nil {
			return "", nil, err
		}
		w = rd.walks[ref]
	}
	if !incremental || w == nil {
		w = &laneWalk{}
		rd.walks[ref] = w
		from = ""
	}
	list, err := rd.Repo.git("", "rev-list", "--reverse", "--first-parent", rng)
	if err != nil {
		return "", nil, err
	}
	oids := strings.Fields(list)
	var dropped []Dropped
	stop, now := from, readerNow()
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
			return "", nil, err
		}
		rd.CommitsRead += n
		for i := 0; i < len(objs); i += 2 {
			oid := objs[i].oid
			rec, reason := checkCommit(agent, objs[i], objs[i+1], rd.Keys, rd.seen)
			if reason == "" && rec.At > now+ClockSkew {
				due := rec.At - ClockSkew
				if rd.heldUntil == 0 || due < rd.heldUntil {
					rd.heldUntil = due
				}
				rd.held = append(rd.held, heldEvent{task: rec.Task, entry: Entry{ID: oid, By: agent, At: rec.At,
					Text: fmt.Sprintf("%s dated %ds ahead of this reader's clock; it and what follows it in %s's lane count from %s",
						rec.Kind, rec.At-now, agent, time.Unix(due, 0).UTC().Format(time.RFC3339))}})
				return stop, dropped, nil
			}
			w.seq++
			if reason == "" { // a commit placed only by the lane it checks out in
				rd.place(oid, ref, w.seq)
			}
			stop = oid
			if reason == "" && rec.At < w.hw-ClockSkew {
				reason = fmt.Sprintf("dated %ds before an earlier event in its lane", w.hw-rec.At)
			}
			if reason != "" {
				dropped = append(dropped, Dropped{ID: oid, Lane: ref, Reason: reason})
				continue
			}
			w.hw = max(w.hw, rec.At)
			rec.Lane, rec.Seq = ref, w.seq
			each(rec)
		}
	}
	return stop, dropped, nil
}

// place records that oid sits at seq in lane. Two refs naming one chain put
// its shared commits at the same seq in each, so a commit keeps every lane
// it was read in.
func (rd *Reader) place(oid, lane string, seq int) {
	var key [20]byte
	hex.Decode(key[:], []byte(oid))
	p, ok := rd.pos[key]
	if !ok {
		rd.pos[key] = lanePos{lane: lane, seq: int32(seq)}
		return
	}
	if p.lane != lane && !slices.Contains(rd.also[key], lane) {
		if rd.also == nil {
			rd.also = map[[20]byte][]string{}
		}
		rd.also[key] = append(rd.also[key], lane)
	}
}

// lanePlace is where oid sits among the lanes this reader has walked.
func (rd *Reader) lanePlace(oid string) ([]string, int, bool) {
	var key [20]byte
	if _, err := hex.Decode(key[:], []byte(oid)); err != nil {
		return nil, 0, false
	}
	p, ok := rd.pos[key]
	if !ok {
		return nil, 0, false
	}
	return append([]string{p.lane}, rd.also[key]...), int(p.seq), true
}

type heldEvent struct {
	task  string
	entry Entry
}

// markHeld sets Held on each task the last read held an event of back,
// and clears it where an earlier read set it, each on a copy of the task,
// so a state an earlier read returned keeps its own.
func (rd *Reader) markHeld(st *State) {
	want := map[string][]Entry{}
	for _, h := range rd.held {
		want[h.task] = append(want[h.task], h.entry)
	}
	for id := range rd.heldTasks {
		if _, ok := want[id]; !ok {
			want[id] = nil
		}
	}
	rd.heldTasks = map[string]bool{}
	for id, hs := range want {
		t := st.Tasks[id]
		if t == nil || len(t.Held) == 0 && len(hs) == 0 {
			continue
		}
		c := *t
		c.Held = hs
		st.Tasks[id] = &c
		if len(hs) > 0 {
			rd.heldTasks[id] = true
		}
	}
}

// heldDue reports whether an event the last read held back for its date
// may count now.
func (rd *Reader) heldDue() bool {
	return rd.heldUntil != 0 && readerNow() >= rd.heldUntil
}

// readTips is all with each lane at the commit read up to, which is
// short of its tip where an event was held back for its date.
func (rd *Reader) readTips(all, lanes map[string]string) map[string]string {
	if rd.heldUntil == 0 {
		return all
	}
	out := make(map[string]string, len(all))
	for ref, tip := range all {
		if strings.HasPrefix(ref, LanePrefix) && !isTextRef(ref) {
			tip = lanes[ref]
		}
		out[ref] = tip
	}
	return out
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
