package kernel

import (
	"strings"
	"testing"
)

// forgeLane appends e to s's lane dated at, as an agent going around
// tafereel could: no clamp to the lane's tip, no check.
func forgeLane(t *testing.T, r Repo, s Signer, e Event, at int64) string {
	t.Helper()
	return forgeOn(t, r, s, r.resolve(LaneRef(s.Agent, 0)), e, at)
}

// forgeOn is forgeLane on the given parents ("a\nparent b" for a merge).
func forgeOn(t *testing.T, r Repo, s Signer, parent string, e Event, at int64) string {
	t.Helper()
	e.V = 1
	ref := LaneRef(s.Agent, 0)
	old := r.resolve(ref)
	e, blobs := externalize(e, saltKey(s.Key), textPlace(ref, parent, at, e))
	lines := []string{}
	if len(blobs) > 0 {
		tip, old, err := r.writeTexts(s.Agent, blobs, at)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, "update "+TextRef(s.Agent)+" "+tip+" "+orZero(old))
	}
	blob, err := r.git(string(e.canonical()), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tevent.json\n", "mktree")
	if err != nil {
		t.Fatal(err)
	}
	oid, err := r.git(laneCommit(s, strings.TrimSpace(tree), parent, e, at), "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	oid = strings.TrimSpace(oid)
	lines = append(lines, "update "+ref+" "+oid+" "+orZero(old))
	if _, err := r.git(strings.Join(lines, "\n")+"\n", "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	return oid
}

// readers are a reader that folds whole and a slim one, each having read
// once already, so a later Read takes the incremental path.
func readers(t *testing.T, r Repo, a Auth) []*Reader {
	t.Helper()
	whole, slim := NewReader(r, a), NewReader(r, a)
	slim.Slim = true
	for _, rd := range []*Reader{whole, slim} {
		if _, _, err := rd.Read(); err != nil {
			t.Fatal(err)
		}
	}
	return []*Reader{whole, slim}
}

func setNow(t *testing.T, at int64) {
	old := readerNow
	readerNow = func() int64 { return at }
	t.Cleanup(func() { readerNow = old })
}

// An agent that backdates an event past the latest one in its own lane
// has it dropped and named, and so does a second one built on the first to
// step back again; the honest events either side of them count.
func TestAnEventDatedBeforeAnEarlierEventInItsLaneIsDroppedAndNamed(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}})
	p, r, A := f.policy(t), f.r, f.agents
	setNow(t, 5000)
	mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "honest", Ref: "run:1"}, 1000)
	// A writer through tafereel never dates before its lane's tip: a clock
	// that went back signs the tip's date.
	mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "slow clock", Ref: "run:2"}, 90)
	rds := readers(t, r, p)
	forgeLane(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "backdated", Ref: "run:3"}, 100)
	forgeLane(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "backdated again", Ref: "run:4"}, 100)
	forgeLane(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "later", Ref: "run:5"}, 1001)
	for _, rd := range append(rds, NewReader(r, p)) {
		st, dropped, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		var named int
		for _, d := range dropped {
			if strings.Contains(d.Reason, "dated 900s before an earlier event in its lane") {
				named++
			}
		}
		var texts []string
		for _, e := range st.Tasks["t1"].Evidence {
			texts = append(texts, e.Text)
		}
		if named != 2 || strings.Join(texts, ",") != "honest,slow clock,later" {
			t.Fatalf("slim %v: %d named of %+v, evidence %q", rd.Slim, named, dropped, texts)
		}
	}
	if evs, dropped, err := r.ReadLanes(p, r.verified()); err != nil || len(evs) != 4 || len(dropped) != 2 {
		t.Fatalf("ReadLanes: %d events, dropped %+v, %v", len(evs), dropped, err)
	}
}

// An event dated beyond the reader's clock plus the skew waits, with all
// after it in its lane, until the reader's clock reaches its date less the
// skew; a reader that has already read the workspace then counts it
// without anything else moving.
func TestAnEventDatedAheadOfTheReadersClockCountsOnlyOnceThatTimeComes(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}})
	p, r, plan := f.policy(t), f.r, f.agents["plan@justin"]
	setNow(t, 1000)
	fid := mustAppend(t, r, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "now"}}, 100)
	rds := readers(t, r, p)
	mustAppend(t, r, plan, Event{Kind: KindPatch, Task: "t1", Section: "spec", Base: fid, Text: "from the future"}, 1000+ClockSkew+1)
	mustAppend(t, r, plan, Event{Kind: KindComment, Task: "t1", Text: "after it"}, 1000+ClockSkew+2)
	spec := func(st *State) string { return st.Tasks["t1"].Sections["spec"].Current.Text }
	for _, rd := range append(rds, NewReader(r, p)) {
		st, _, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		if spec(st) != "now" || len(st.Tasks["t1"].Comments) != 0 {
			t.Fatalf("slim %v: counted before its time: spec %q, comments %+v", rd.Slim, spec(st), st.Tasks["t1"].Comments)
		}
		if h := st.Tasks["t1"].Held; len(h) != 1 || !strings.Contains(h[0].Text, "patch dated 301s ahead of this reader's clock") ||
			!strings.Contains(h[0].Text, "count from 1970-01-01T00:16:41Z") {
			t.Fatalf("slim %v: the held event is not named on its task: %+v", rd.Slim, h)
		}
		if moved, _ := rd.Pulse(); moved {
			t.Fatalf("slim %v: pulse moved with nothing due", rd.Slim)
		}
	}
	setNow(t, 1002) // the comment, dated 1302, is due then; the patch a second before
	for _, rd := range append(rds, NewReader(r, p)) {
		if moved, _ := rd.Pulse(); !moved && rd.state != nil {
			t.Fatalf("slim %v: pulse did not move once the held event was due", rd.Slim)
		}
		st, _, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		if spec(st) != "from the future" || len(st.Tasks["t1"].Comments) != 1 || len(st.Tasks["t1"].Held) != 0 {
			t.Fatalf("slim %v: not counted once due: spec %q, comments %+v", rd.Slim, spec(st), st.Tasks["t1"].Comments)
		}
	}
}

// A holder whose lease was reaped writes evidence under it afterwards,
// dated inside its tenure. The reap named the holder's lane tip, so the
// evidence is fenced whatever its date, and what it wrote before counts.
// Neither a reissue of the ready marker, honest or hand-written without
// the tip, nor a merge that brings a backdated commit in from the side
// moves that cutoff.
func TestAReapedHoldersEvidenceWrittenAfterTheReapDoesNotCountWhateverItsDate(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}, "r@justin": {RoleWorker}})
	p, r, A := f.policy(t), f.r, f.agents
	setNow(t, 5000)
	mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	if err := r.MakeReady(p, A["plan@justin"], "t1", "", 0, 101); err != nil {
		t.Fatal(err)
	}
	l, err := r.Claim(A["w@justin"], "t1", 600, 102, p)
	if err != nil {
		t.Fatal(err)
	}
	first := mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "first", Ref: "run:0", Fence: l.Epoch}, 140)
	tip := mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "in time", Ref: "run:1", Fence: l.Epoch}, 150)
	rds := readers(t, r, p)
	if err := r.Reap(A["r@justin"], "t1", 800, p); err != nil {
		t.Fatal(err)
	}
	if err := r.Retarget(A["plan@justin"], "t1", "", p, 801); err != nil {
		t.Fatal(err)
	}
	after := mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "after the reap", Ref: "run:2", Fence: l.Epoch}, 300)
	// A planner's hand-written reissue naming the later tip.
	forge(t, r, A["plan@justin"], r.resolve(ReadyPrefix+"t1"), Lease{Task: "t1", State: "ready", EndedBy: "reap", Epoch: 1, Upto: []string{after}}, 802,
		map[string]string{ReadyPrefix + "t1": "marker"})
	side := forgeOn(t, r, A["w@justin"], first, Event{Kind: KindEvidence, Task: "t1", Text: "from the side", Ref: "run:3", Fence: l.Epoch}, 145)
	forgeOn(t, r, A["w@justin"], after+"\nparent "+side,
		Event{Kind: KindComment, Task: "t1", Text: "merged"}, 900)
	_ = tip
	for _, rd := range rds { // the side commit moved the lane for a moment: read past that
		rd.lanes, rd.events, rd.dropped = map[string]string{}, map[string][]Recorded{}, map[string][]Dropped{}
	}
	for _, rd := range append(rds, NewReader(r, p)) {
		st, _, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		task := st.Tasks["t1"]
		if len(task.Evidence) != 2 || task.Evidence[1].Text != "in time" ||
			len(task.Fenced) != 1 || !strings.Contains(task.Fenced[0].Text, "written after epoch 1 ended, though dated before") {
			t.Fatalf("slim %v: evidence %+v, fenced %+v", rd.Slim, task.Evidence, task.Fenced)
		}
	}
}

// A retired agent's events after the lane tips its retirement named do not
// count, even dated before the retirement; what it wrote before them does.
func TestARetiredAgentsEventsAfterItsCutoffDoNotCountWhateverTheirDate(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}})
	r, A := f.r, f.agents
	setNow(t, 5000)
	mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, r, A["w@justin"], Event{Kind: KindComment, Task: "t1", Text: "before"}, 200)
	rds := readers(t, r, f.policy(t))
	doc := f.policy(t).Doc
	d := doc.Agents["w@justin"]
	upto, err := r.LaneTips("w@justin")
	if err != nil {
		t.Fatal(err)
	}
	d.RetiredAt, d.RetiredUpto = 1000, upto
	doc.Agents["w@justin"] = d
	if _, err := r.WritePolicy(f.people["justin"], doc, f.roots, 1000); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	mustAppend(t, r, A["w@justin"], Event{Kind: KindComment, Task: "t1", Text: "after, dated before"}, 300)
	for _, rd := range append(rds, NewReader(r, p)) {
		rd.Keys = p
		st, _, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, c := range st.Tasks["t1"].Comments {
			texts = append(texts, c.Text)
		}
		var named bool
		for _, o := range st.Orphans {
			named = named || o.Reason == "written after w@justin was retired"
		}
		if strings.Join(texts, ",") != "before" || !named {
			t.Fatalf("slim %v: comments %q, orphans %+v", rd.Slim, texts, st.Orphans)
		}
	}
}
