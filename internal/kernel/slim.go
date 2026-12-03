package kernel

import (
	"encoding/hex"
	"strings"
)

// slimIndex is what a Slim reader keeps in place of events and texts:
// where each task's events are and where each text blob is, so it can read
// one task's events again by oid, in one batch.
type slimIndex struct {
	lanes   []string         // lane refs, by number
	laneNo  map[string]int32 // lane ref -> its number
	indexed map[string]string
	last    map[string]string // lane ref -> the last event indexed in it
	seg     map[string]int32  // lane ref -> its current unbroken run
	nseg    int32
	tasks   map[string][]evRef    // task -> its events, each lane's in lane order
	texts   map[[32]byte][20]byte // text hash -> blob
}

// evRef is one indexed event: its commit, its lane, and the run of the
// lane it is in. A run breaks where the lane holds a commit the reader
// dropped, as the fold's lane order does (taskParents).
type evRef struct {
	oid            [20]byte
	lane, seg, seq int32
}

func newSlimIndex() *slimIndex {
	return &slimIndex{laneNo: map[string]int32{}, indexed: map[string]string{}, last: map[string]string{},
		seg: map[string]int32{}, tasks: map[string][]evRef{}, texts: map[[32]byte][20]byte{}}
}

func (ix *slimIndex) add(ref string, e Recorded) {
	n, ok := ix.laneNo[ref]
	if !ok {
		n = int32(len(ix.lanes))
		ix.lanes = append(ix.lanes, ref)
		ix.laneNo[ref] = n
	}
	if e.Parent == "" || e.Parent != ix.last[ref] {
		ix.nseg++
		ix.seg[ref] = ix.nseg
	}
	ix.last[ref] = e.ID
	var oid [20]byte
	hex.Decode(oid[:], []byte(e.ID))
	ix.tasks[e.Task] = append(ix.tasks[e.Task], evRef{oid: oid, lane: n, seg: ix.seg[ref], seq: int32(e.Seq)})
}

// index brings the index of one lane or text store up to tip, adding each
// new event's task to touched (when it is not nil) and returning the
// events it dropped.
func (rd *Reader) index(ref, tip string, touched map[string]bool) ([]Dropped, error) {
	ix := rd.idx
	from := ix.indexed[ref]
	if from == tip {
		return nil, nil
	}
	rng := tip
	if from != "" {
		rng = from + ".." + tip
	}
	if isTextRef(ref) {
		ix.indexed[ref] = tip
		return nil, rd.indexTexts(rng)
	}
	stop, dropped, err := rd.readRange(ref, rng, func(e Recorded) {
		ix.add(ref, e)
		if touched != nil {
			touched[e.Task] = true
		}
	})
	ix.indexed[ref] = stop
	return dropped, err
}

// indexTexts records where each text blob in the text store commits rng is.
func (rd *Reader) indexTexts(rng string) error {
	list, err := rd.Repo.git("", "rev-list", rng)
	if err != nil {
		return err
	}
	commits := strings.Fields(list)
	for len(commits) > 0 {
		n := min(len(commits), readChunk)
		specs := make([]string, n)
		for i, c := range commits[:n] {
			specs[i] = c + "^{tree}"
		}
		commits = commits[n:]
		trees, err := rd.Repo.readObjects(specs)
		if err != nil {
			return err
		}
		for _, t := range trees {
			if t.typ != "tree" {
				continue
			}
			es, err := parseTree(t.body)
			if err != nil {
				return err
			}
			for _, e := range es {
				if hashRe.MatchString(e.name) {
					var h [32]byte
					var b [20]byte
					hex.Decode(h[:], []byte(e.name))
					hex.Decode(b[:], []byte(e.oid))
					rd.idx.texts[h] = b
				}
			}
		}
	}
	return nil
}

// catchUp indexes everything the state was folded from that the index
// does not hold yet: all of it, after a snapshot load or a full fold.
func (rd *Reader) catchUp() error {
	for ref, tip := range rd.tips {
		if strings.HasPrefix(ref, LanePrefix) && laneRefShape(ref) == "" {
			if _, err := rd.index(ref, tip, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// refold brings a Slim reader's state from rd.tips to all by folding again
// only the tasks the change touched. It says false where only a full fold
// can: the policy or an objective moved, a lane or text store was rewritten
// or removed, or Refold cannot fold the touched tasks alone.
func (rd *Reader) refold(all map[string]string, h string) (*State, bool, error) {
	if err := rd.catchUp(); err != nil {
		return nil, false, err
	}
	touched := map[string]bool{}
	var dropped []Dropped
	refs := map[string]bool{}
	for ref := range all {
		refs[ref] = true
	}
	for ref := range rd.tips {
		refs[ref] = true
	}
	for ref := range refs {
		old, tip := rd.tips[ref], all[ref]
		if old == tip {
			continue
		}
		switch {
		case strings.HasPrefix(ref, LanePrefix) && laneRefShape(ref) != "":
			if tip != "" {
				dropped = append(dropped, Dropped{Lane: ref, Reason: laneRefShape(ref)})
			}
		case strings.HasPrefix(ref, LanePrefix):
			if tip == "" || (old != "" && !rd.isAncestor(old, tip)) {
				return nil, false, nil
			}
			d, err := rd.index(ref, tip, touched)
			if err != nil {
				return nil, false, err
			}
			dropped = append(dropped, d...)
		case strings.HasPrefix(ref, HeadPrefix), strings.HasPrefix(ref, ClaimPrefix),
			strings.HasPrefix(ref, ReadyPrefix), strings.HasPrefix(ref, DonePrefix):
			touched[ref[strings.LastIndex(ref, "/")+1:]] = true // its lease history or verdict
		case strings.HasPrefix(ref, "refs/tafereel/ids/"), ref == DirectoryRef: // an id reserved, or who may be mentioned: not folded
		default:
			return nil, false, nil
		}
	}
	o, err := rd.opts(all, touched)
	if err != nil {
		return nil, false, err
	}
	evs, err := rd.taskEvents(touched)
	if err != nil {
		return nil, false, err
	}
	st, ok := Refold(rd.state, touched, evs, o)
	if !ok {
		return nil, false, nil
	}
	st.Tip = h
	rd.tips = rd.readTips(all, rd.idx.indexed)
	rd.snapDropped = append(rd.snapDropped, dropped...)
	return st.Slimmed(), true, nil
}

// opts is what the fold checks the given tasks' events against, as of
// tips: their lease histories and verdicts, and the objectives, which stay
// as they were while a Slim reader refolds (a change to one is a full fold).
func (rd *Reader) opts(tips map[string]string, tasks map[string]bool) (Opts, error) {
	heads := map[string]string{}
	var done []string
	for task := range tasks {
		for _, p := range []string{DonePrefix, ReadyPrefix, ClaimPrefix, HeadPrefix} { // a head wins
			if oid := tips[p+task]; oid != "" {
				heads[task] = oid
			}
		}
		if oid := tips[DonePrefix+task]; oid != "" {
			done = append(done, oid)
		}
	}
	fences, drops, err := rd.Repo.histories(heads, rd.Keys)
	if err != nil {
		return Opts{}, err
	}
	verdicts, err := rd.Repo.leasesAt(done, rd.Keys)
	if err != nil {
		return Opts{}, err
	}
	if rd.objs == nil {
		if rd.objs, err = rd.Repo.objectivesAt(tips, rd.Keys); err != nil {
			return Opts{}, err
		}
	}
	return Opts{Fences: fences, Markers: drops, Auth: rd.Keys, Done: verdicts, Objectives: rd.objs, Place: rd.lanePlace}, nil
}

// taskEvents reads every event on the given tasks by oid, checked as a
// lane read checks them, with their texts, and with each Parent set to the
// nearest earlier event of the same task in the same run of its lane.
func (rd *Reader) taskEvents(tasks map[string]bool) ([]Recorded, error) {
	ix := rd.idx
	var refs []evRef
	var specs []string
	for task := range tasks {
		for _, r := range ix.tasks[task] {
			o := hex.EncodeToString(r.oid[:])
			refs = append(refs, r)
			specs = append(specs, o, o+":event.json")
		}
	}
	objs, err := rd.Repo.readObjects(specs)
	if err != nil {
		return nil, err
	}
	evs := make([]Recorded, 0, len(refs))
	type run struct {
		task string
		seg  int32
	}
	last := map[run]string{} // the event before, in a task's run of a lane
	var blobs []string
	for i, r := range refs {
		rec, reason := checkCommit(laneAgent(ix.lanes[r.lane]), objs[2*i], objs[2*i+1], rd.Keys, rd.seen)
		if reason != "" {
			continue
		}
		rec.Lane, rec.Seq = ix.lanes[r.lane], int(r.seq)
		k := run{rec.Task, r.seg}
		rec.Parent, last[k] = last[k], rec.ID
		for _, h := range rec.Texts {
			var hb [32]byte
			if _, err := hex.Decode(hb[:], []byte(h)); err == nil {
				if b, ok := ix.texts[hb]; ok {
					blobs = append(blobs, hex.EncodeToString(b[:]))
				}
			}
		}
		evs = append(evs, rec)
	}
	texts := map[string]string{}
	if len(blobs) > 0 {
		got, err := rd.Repo.readObjects(blobs)
		if err != nil {
			return nil, err
		}
		for _, o := range got {
			if h, t, ok := blobText(o.body); ok && o.typ == "blob" {
				texts[h] = t
			}
		}
	}
	for i := range evs {
		evs[i].Event = inflate(evs[i].Event, texts)
	}
	rd.seen.save()
	return evs, nil
}

// Whole returns the task as a full fold has it. A Slim reader holds a
// finished task Partial and folds it again from its own events here; the
// state then holds it whole until the next refold.
func (rd *Reader) Whole(id string) (*Task, error) {
	if rd.state == nil {
		return nil, nil
	}
	t := rd.state.Tasks[id]
	if t == nil || !t.Partial || rd.idx == nil {
		return t, nil
	}
	if err := rd.catchUp(); err != nil {
		return nil, err
	}
	one := map[string]bool{id: true}
	o, err := rd.opts(rd.tips, one)
	if err != nil {
		return nil, err
	}
	evs, err := rd.taskEvents(one)
	if err != nil {
		return nil, err
	}
	st, ok := Refold(rd.state, one, evs, o)
	if !ok {
		// A short name it shares with another task: who holds it is
		// already settled in the state, and nothing else of the task turns
		// on it. A budget is another matter, and the task stays slim.
		if o.Objectives[t.Objective].Budget > 0 {
			return t, nil
		}
		st = FoldWith(evs, o)
		if w := st.Tasks[id]; w != nil {
			w.Key = t.Key
		}
	}
	w := st.Tasks[id]
	if w == nil {
		return t, nil
	}
	rd.state.Tasks[id] = w
	return w, nil
}
