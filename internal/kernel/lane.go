package kernel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// LanePrefix is where every agent's event log lives:
// refs/tafereel/lanes/<agent>/<epoch>.
const LanePrefix = "refs/tafereel/lanes/"

const zeroOID = "0000000000000000000000000000000000000000"

// LaneRef names an agent's lane for an epoch.
func LaneRef(agent string, epoch int) string {
	return LanePrefix + agent + "/" + strconv.Itoa(epoch)
}

// Signer is an agent identity that can append to its own lane.
type Signer struct {
	Agent string
	Key   ed25519.PrivateKey
}

// Append writes one event to the signer's lane: its free text to the
// signer's text store, a blob, a tree, a signed commit, and one transaction
// moving the lane ref (and the text store, if the event has text) from the
// tips they were built on. Clock, if non-zero, fixes the commit time
// (tests); otherwise now.
func (r Repo) Append(s Signer, epoch int, e Event, clock int64) (string, error) {
	deadline, lastSeen := time.Now().Add(laneRetryFor), r.resolve(LaneRef(s.Agent, epoch))
	for try := 1; ; try++ {
		oid, lines, err := r.laneEvent(s, epoch, e, clock)
		if err != nil {
			return "", err
		}
		// A lane event lands here at once and goes to the remote with the
		// next Flush or transition, so a busy agent costs the host one push
		// per flush interval, not one per event (DESIGN.md "Respect the
		// host").
		// A writer that holds the lane's lock has not moved it yet, so git
		// waits out the lock (its default is 100 ms) for what is left of the
		// budget; a lock left behind by a crash fails once that is spent.
		wait := max(time.Until(deadline).Milliseconds(), 0)
		_, err = r.git(strings.Join(lines, "\n")+"\n", "-c", "core.filesRefLockTimeout="+strconv.FormatInt(wait, 10), "update-ref", "--stdin")
		if err == nil {
			return oid, nil
		}
		// Two sessions writing as one agent through one clone race here.
		// The loser builds its event again on the tip that won; any other
		// failure is returned at once.
		if !r.movedFrom(lines) || time.Now().After(deadline) && r.resolve(LaneRef(s.Agent, epoch)) == lastSeen {
			return "", fmt.Errorf("lane: %s moved while writing: %w", LaneRef(s.Agent, epoch), err)
		}
		// The lane moved, so some writer is getting through: the budget
		// counts from the last move seen, and runs out only on a lane that
		// stopped moving.
		if at := r.resolve(LaneRef(s.Agent, epoch)); at != lastSeen {
			lastSeen, deadline = at, time.Now().Add(laneRetryFor)
		}
		// A random wait that doubles with each try, up to 100 ms, keeps the
		// losers of one race from meeting again in the next.
		time.Sleep(time.Duration(rand.Int64N(int64(min(5*time.Millisecond<<min(try, 5), 100*time.Millisecond)))))
	}
}

// laneRetryFor bounds how long Append keeps building an event again on a
// lane that moved under it.
var laneRetryFor = 5 * time.Second

// movedFrom reports whether any ref an update-ref transaction was
// conditioned on is no longer at the value it expected.
func (r Repo) movedFrom(lines []string) bool {
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) == 4 && f[0] == "update" && orZero(r.resolve(f[1])) != f[3] {
			return true
		}
	}
	return false
}

// laneEvent writes the objects of one lane event and returns its commit and
// the update-ref lines that publish it; nothing is moved.
func (r Repo) laneEvent(s Signer, epoch int, e Event, clock int64) (string, []string, error) {
	if !idRe.MatchString(s.Agent) && !agentRe.MatchString(s.Agent) {
		return "", nil, fmt.Errorf("lane: agent id %q invalid", s.Agent)
	}
	if len(e.Texts) > 0 {
		return "", nil, fmt.Errorf("lane: texts are set by the writer, never passed in")
	}
	if err := e.Validate(); err != nil {
		return "", nil, err
	}
	if clock == 0 {
		clock = time.Now().Unix()
	}
	ref := LaneRef(s.Agent, epoch)
	parent := r.resolve(ref)
	clock = max(clock, r.commitTime(parent))
	var lines []string
	e, blobs := externalize(e, saltKey(s.Key), textPlace(ref, parent, clock, e))
	if len(blobs) > 0 {
		tip, old, err := r.writeTexts(s.Agent, blobs, clock)
		if err != nil {
			return "", nil, err
		}
		lines = append(lines, "update "+TextRef(s.Agent)+" "+tip+" "+orZero(old))
	}
	blob, err := r.git(string(e.canonical()), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", nil, err
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tevent.json\n", "mktree")
	if err != nil {
		return "", nil, err
	}
	oid, err := r.git(laneCommit(s, strings.TrimSpace(tree), parent, e, clock), "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		return "", nil, err
	}
	oid = strings.TrimSpace(oid)
	return oid, append(lines, "update "+ref+" "+oid+" "+orZero(parent)), nil
}

// textPlace is where an event sits, for salting its text: its lane, the tip
// it follows, its clock, its task and kind.
func textPlace(ref, parent string, clock int64, e Event) string {
	return ref + "\x00" + parent + "\x00" + strconv.FormatInt(clock, 10) + "\x00" + e.Task + "\x00" + e.Kind
}

func orZero(oid string) string {
	if oid == "" {
		return zeroOID
	}
	return oid
}

// laneCommit is the signed commit text of one lane event: its tree, its
// parent ("" for a lane's first event), the agent as author and committer at
// clock, the trailers, and the agent's signature over the rest. Append and
// AppendBatch both build their commits here, so a batch writes exactly the
// commits that one write at a time would.
func laneCommit(s Signer, tree, parent string, e Event, clock int64) string {
	ident := fmt.Sprintf("%s <%s@tafereel> %d +0000", s.Agent, s.Agent, clock)
	var head strings.Builder
	fmt.Fprintf(&head, "tree %s\n", tree)
	if parent != "" {
		fmt.Fprintf(&head, "parent %s\n", parent)
	}
	fmt.Fprintf(&head, "author %s\ncommitter %s\n", ident, ident)
	msg := fmt.Sprintf("\ntafereel %s %s\n\nTafereel-Kind: %s\nTafereel-Task: %s\n", e.Kind, e.Task, e.Kind, e.Task)
	if e.Base != "" {
		msg += "Tafereel-Base: " + e.Base + "\n"
	}
	if e.Fence != 0 {
		msg += "Tafereel-Fence: " + strconv.Itoa(e.Fence) + "\n"
	}
	sig := sshsig.Sign(s.Key, "git", []byte(head.String()+msg))
	return head.String() + "gpgsig " + strings.ReplaceAll(strings.TrimRight(sig, "\n"), "\n", "\n ") + "\n" + msg
}

// Keys maps each agent to the public key allowed to sign its lane. Under a
// policy this comes from refs/tafereel/policy.
type Keys map[string]ed25519.PublicKey

// Dropped is an event the reader refused, and why. A fold never sees it.
type Dropped struct {
	ID, Lane, Reason string
}

// ReadLanes reads every lane under LanePrefix, checks each commit's signature
// against the lane owner's key, and returns the events that pass, plus the
// ones refused. Order is unspecified; Fold imposes its own.
func (r Repo) ReadLanes(keys Auth, cache *Verified) ([]Recorded, []Dropped, error) {
	out, err := r.git("", "for-each-ref", "--format=%(refname)", LanePrefix)
	if err != nil {
		return nil, nil, err
	}
	rd := NewReader(r, keys)
	rd.seen = cache
	var evs []Recorded
	var dropped []Dropped
	texts := map[string]string{}
	for _, ref := range strings.Fields(out) {
		if why := laneRefShape(ref); why != "" {
			dropped = append(dropped, Dropped{Lane: ref, Reason: why})
			continue
		}
		if isTextRef(ref) {
			got, err := r.readTexts(ref)
			if err != nil {
				return nil, nil, err
			}
			for h, t := range got {
				texts[h] = t
			}
			continue
		}
		_, d, err := rd.readRange(ref, ref, func(e Recorded) { evs = append(evs, e) })
		if err != nil {
			return nil, nil, err
		}
		dropped = append(dropped, d...)
	}
	for i := range evs {
		evs[i].Event = inflate(evs[i].Event, texts)
	}
	return evs, dropped, nil
}

// ClockSkew is how far a signer's clock may sit from a reader's, or from
// the signer's own earlier events, before the date it signs stops being
// taken: an event dated further back than the latest earlier event in its
// lane is dropped, and one dated further ahead than the reader's clock
// waits until then. Five minutes is well above the clock steps seen in
// practice, which stay under a minute.
var ClockSkew int64 = 300

// readerNow is the reader's clock.
var readerNow = func() int64 { return time.Now().Unix() }

// laneWalk is how far a reader has walked one lane: the commits it has
// placed, and the latest date of an event it kept.
type laneWalk struct {
	seq int
	hw  int64
}

// lanePos is where a lane commit sits: its lane and its place in it.
type lanePos struct {
	lane string
	seq  int32
}

// laneRefShape says why a ref under LanePrefix is not a lane or text store
// tafereel writes, <agent>/<epoch> with the epoch in decimal or
// <agent>/text, or "" when it is one. Another ref, such as a second name
// for a lane under a made-up epoch, is read from no further.
func laneRefShape(ref string) string {
	agent, tail, ok := strings.Cut(strings.TrimPrefix(ref, LanePrefix), "/")
	if ok && agent != "" && (tail == TextName || tail == "0" || (tail != "" && tail[0] != '0' && len(tail) <= 9 && strings.Trim(tail, "0123456789") == "")) {
		return ""
	}
	return "lane ref not <agent>/<epoch> or <agent>/text: not read"
}

func checkCommit(agent string, c, blob object, keys Auth, seen *Verified) (Recorded, string) {
	if c.typ != "commit" {
		return Recorded{}, "not a commit"
	}
	payload, sig, committer, parent := sshsig.SplitCommit(c.body)
	name, at := parseIdent(committer)
	if name != agent {
		return Recorded{}, fmt.Sprintf("committer %q is not the lane owner %q", name, agent)
	}
	if sig == "" {
		return Recorded{}, "unsigned"
	}
	if !bytes.Equal(c.body, sshsig.JoinCommit(payload, sig)) {
		return Recorded{}, "commit is not in its one canonical form (a re-encoded copy of a signed event)"
	}
	pub, ok := keys.Key(agent)
	if !ok {
		return Recorded{}, fmt.Sprintf("no key on record for %q", agent)
	}
	if !seen.has(c.oid, pub) {
		atomic.AddInt64(&SignatureChecks, 1)
		got, err := sshsig.Verify(sig, "git", payload)
		if err != nil {
			return Recorded{}, err.Error()
		}
		if !got.Equal(pub) {
			return Recorded{}, fmt.Sprintf("signed by a key that is not %q's", agent)
		}
		seen.add(c.oid, pub)
	}
	if blob.typ != "blob" {
		return Recorded{}, "no event.json in tree"
	}
	var e Event
	dec := json.NewDecoder(bytes.NewReader(blob.body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		return Recorded{}, "event.json: " + err.Error()
	}
	if err := e.Validate(); err != nil {
		return Recorded{}, err.Error()
	}
	return Recorded{Event: e, ID: c.oid, Parent: parent, Agent: agent, At: at}, ""
}

func parseIdent(id string) (string, int64) {
	lt := strings.Index(id, " <")
	gt := strings.LastIndex(id, "> ")
	if lt < 0 || gt < 0 {
		return "", 0
	}
	f := strings.Fields(id[gt+2:])
	var at int64
	if len(f) > 0 {
		at, _ = strconv.ParseInt(f[0], 10, 64)
	}
	return id[:lt], at
}

// commitTime is oid's committer time, 0 for none. A writer never dates an
// event before the one it follows in its lane, so a slow clock does not
// get its own later events dropped (readRange).
func (r Repo) commitTime(oid string) int64 {
	if oid == "" {
		return 0
	}
	out, err := r.git("", "show", "-s", "--format=%ct", oid)
	if err != nil {
		return 0
	}
	at, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return at
}

// LaneTips is the tip of each of agent's lanes, sorted, or the zero oid
// when it has none: where a lease end or a retirement cuts what the agent
// wrote under it.
func (r Repo) LaneTips(agent string) ([]string, error) {
	out, err := r.git("", "for-each-ref", "--format=%(refname) %(objectname)", LanePrefix+agent+"/")
	if err != nil {
		return nil, err
	}
	var tips []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		ref, oid, ok := strings.Cut(line, " ")
		if ok && !isTextRef(ref) {
			tips = append(tips, oid)
		}
	}
	if len(tips) == 0 {
		return []string{zeroOID}, nil
	}
	sort.Strings(tips)
	return tips, nil
}
