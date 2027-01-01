package kernel

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// Exclusive state lives in refs, one per task:
//
//	refs/tafereel/ready/<task>   a marker commit while the task is claimable
//	refs/tafereel/claims/<task>  a lease commit while someone holds it
//
// Every transition is one atomic ref transaction that deletes one of these
// and creates the other, each conditioned on the exact oid the writer read,
// so exactly one writer wins any race. The marker and lease commits chain
// through their parents (ready -> lease -> ready ...), so either tip carries
// the task's whole lease history.
const (
	ReadyPrefix = "refs/tafereel/ready/"
	ClaimPrefix = "refs/tafereel/claims/"
	// HeadPrefix names each task's head: the newest marker of its lease
	// chain. Every transition (ready, claim, renew, release, reap, done)
	// moves it, conditioned on the head read before the task's state, so
	// two transitions of one task can never both land, here or through a
	// remote, whichever refs each one touches.
	HeadPrefix = "refs/tafereel/head/"
)

// headOf reads a task's head. Read it before anything else about the task:
// a transition conditioned on it then fails if the task moved after.
func (r Repo) headOf(task string) string { return r.resolve(HeadPrefix + task) }

// moveHead is the transaction line that moves a task's head from the one read.
func moveHead(task, to, read string) string {
	if read == "" {
		read = zeroOID
	}
	return "update " + HeadPrefix + task + " " + to + " " + read
}

var (
	ErrNotReady = errors.New("not ready: claimed by someone else or never made ready")
	// ErrMoved: a ref changed between this clone's read and its write, here
	// or on the remote. Sync and retry.
	ErrMoved     = errors.New("moved since read")
	ErrLost      = errors.New("claim lost: the lease moved since it was read")
	ErrNotHolder = errors.New("not the holder of this lease")
	// ErrPushFailed: the host refused a transition's push for its own
	// reasons, after the push's own backoff; nothing moved there.
	ErrPushFailed = errors.New("the host refused the push")
	// ErrTorn: the host applied part of a transition and refused the rest
	// past the push's own backoff, so the task may be on no queue (Torn).
	ErrTorn       = errors.New("the host applied only part of the push; tafereel torn names the task and the command that repairs it")
	ErrNotExpired = errors.New("lease has not expired")
	ErrNoHandoff  = errors.New("release needs a handoff note")
	ErrNotClaimed = errors.New("not claimed")
	// ErrLeaseRanOut: the holder's lease expired and nobody reaped it, so
	// the task is still the holder's to renew.
	ErrLeaseRanOut = errors.New("your lease ran out")
	ErrRole        = errors.New("role not held")
	// ErrOtherKey: the policy holds another key for the agent than the one it
	// signs with, so no reader would count what it writes (HoldsKey).
	ErrOtherKey = errors.New("not the key on record")
	// ErrHeld: a person stopped work on the task (KindHold).
	ErrHeld = errors.New("held by a person")
)

// Lease is a decoded marker or lease commit.
type Lease struct {
	OID       string
	Task      string
	Objective string
	Priority  int      // higher first
	Epoch     int      // fencing token: increments with every claim
	Holder    string   // lease only
	Expires   int64    // lease only, unix seconds
	State     string   // "filed" (the id reserved), "ready", "claimed", "done", ...
	At        int64    // commit time
	EndedBy   string   // ready markers after a lease: "release" or "reap"
	Checked   string   // done markers: the Done-when version the verifier checked
	Accepted  string   // done markers: the holder's done-when rewrite the verifier accepted (DroppedClaims)
	Scopes    []string // leases: the semantic scopes the holder declared it will touch (tangle.go)
	Doing     string   // leases: the holder's current step, from its last renewal that named one
	DoingAt   int64    // when that step was written
	By        string   // who signed the marker
	// Upto, on a marker that ends a lease, is the holder's lane tips as the
	// ender saw them: what the holder wrote under the lease is those commits
	// and what came before them in its lanes, whatever later commits say
	// their date is.
	Upto []string
}

// MaxStep caps a lease's step: one line, so it cannot forge a marker field.
const MaxStep = 120

// CheckStep refuses a step a claim marker cannot carry as one line.
func CheckStep(doing string) error {
	if strings.ContainsAny(doing, "\r\n") || utf8.RuneCountInString(doing) > MaxStep || doing != strings.TrimSpace(doing) {
		return fmt.Errorf("a lease's step is one line of at most %d characters with no leading or trailing space", MaxStep)
	}
	return nil
}

// transact applies ref updates atomically: all or none. Each line is an
// update-ref --stdin command (create, delete, update) with its expected old
// value.
func (r Repo) transact(lines ...string) error {
	if !r.LocalOnly() {
		return r.pushTransact(lines)
	}
	_, err := r.git(strings.Join(lines, "\n")+"\n", "update-ref", "--stdin")
	return err
}

// marker writes a signed commit carrying lease trailers. Leases and markers
// are signed by whoever made the transition, like every lane event.
func (r Repo) marker(s Signer, parent string, l Lease, at int64) (string, error) {
	tree, err := r.git("", "mktree")
	if err != nil {
		return "", err
	}
	ident := fmt.Sprintf("%s <%s@tafereel> %d +0000", s.Agent, s.Agent, at)
	var head strings.Builder
	fmt.Fprintf(&head, "tree %s\n", strings.TrimSpace(tree))
	if parent != "" {
		fmt.Fprintf(&head, "parent %s\n", parent)
	}
	fmt.Fprintf(&head, "author %s\ncommitter %s\n", ident, ident)
	msg := fmt.Sprintf("\ntafereel %s %s\n\nTafereel-State: %s\nTafereel-Task: %s\nTafereel-Epoch: %d\nTafereel-Priority: %d\n",
		l.State, l.Task, l.State, l.Task, l.Epoch, l.Priority)
	if l.Objective != "" {
		msg += "Tafereel-Objective: " + l.Objective + "\n"
	}
	if l.Holder != "" {
		msg += fmt.Sprintf("Tafereel-Holder: %s\nTafereel-Expires: %d\n", l.Holder, l.Expires)
	}
	if l.EndedBy != "" {
		msg += "Tafereel-Ended-By: " + l.EndedBy + "\n"
	}
	if l.Accepted != "" {
		msg += "Tafereel-Accepted: " + l.Accepted + "\n"
	}
	if l.Checked != "" {
		msg += "Tafereel-Checked: " + l.Checked + "\n"
	}
	for _, sc := range l.Scopes {
		msg += "Tafereel-Scope: " + sc + "\n"
	}
	for _, u := range l.Upto {
		msg += "Tafereel-Upto: " + u + "\n"
	}
	if l.Doing != "" {
		msg += fmt.Sprintf("Tafereel-Doing: %s\nTafereel-Doing-At: %d\n", l.Doing, l.DoingAt)
	}
	payload := head.String() + msg
	sig := sshsig.Sign(s.Key, "git", []byte(payload))
	signed := head.String() + "gpgsig " + strings.ReplaceAll(strings.TrimRight(sig, "\n"), "\n", "\n ") + "\n" + msg
	oid, err := r.git(signed, "hash-object", "-t", "commit", "-w", "--stdin")
	return strings.TrimSpace(oid), err
}

// readLease decodes the commit a ready or claim ref points at, and checks it
// was signed by the agent named as its committer.
func (r Repo) readLease(oid string, keys Auth) (Lease, error) {
	objs, err := r.readObjects([]string{oid})
	if err != nil {
		return Lease{}, err
	}
	if len(objs) != 1 {
		return Lease{}, fmt.Errorf("lease %s: not a commit", oid)
	}
	l, err := leaseFrom(objs[0], keys, r.verified())
	r.verified().save()
	return l, err
}

// leaseFrom verifies and parses one lease commit already read.
func leaseFrom(obj object, keys Auth, seen *Verified) (Lease, error) {
	oid := obj.oid
	if obj.typ != "commit" {
		return Lease{}, fmt.Errorf("lease %s: not a commit", oid)
	}
	payload, sig, committer, _ := sshsig.SplitCommit(obj.body)
	who, at := parseIdent(committer)
	pub, ok := keys.Key(who)
	if !ok {
		return Lease{}, fmt.Errorf("lease %s: no key on record for %q", oid, who)
	}
	if !seen.has(oid, pub) {
		atomic.AddInt64(&SignatureChecks, 1)
		got, err := sshsig.Verify(sig, "git", payload)
		if err != nil || !got.Equal(pub) {
			return Lease{}, fmt.Errorf("lease %s: signature does not verify for %q", oid, who)
		}
		seen.add(oid, pub)
	}
	l := Lease{OID: oid, At: at, By: who}
	_, msg, _ := strings.Cut(string(obj.body), "\n\n")
	for _, line := range strings.Split(msg, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch k {
		case "Tafereel-State":
			l.State = v
		case "Tafereel-Task":
			l.Task = v
		case "Tafereel-Objective":
			l.Objective = v
		case "Tafereel-Holder":
			l.Holder = v
		case "Tafereel-Ended-By":
			l.EndedBy = v
		case "Tafereel-Checked":
			l.Checked = v
		case "Tafereel-Accepted":
			l.Accepted = v
		case "Tafereel-Scope":
			l.Scopes = append(l.Scopes, v)
		case "Tafereel-Upto":
			if oidRe.MatchString(v) {
				l.Upto = append(l.Upto, v)
			}
		case "Tafereel-Doing":
			l.Doing = v
		case "Tafereel-Doing-At":
			l.DoingAt, _ = strconv.ParseInt(v, 10, 64)
		case "Tafereel-Epoch":
			l.Epoch, _ = strconv.Atoi(v)
		case "Tafereel-Priority":
			l.Priority, _ = strconv.Atoi(v)
		case "Tafereel-Expires":
			l.Expires, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if m, capped, _ := ReadyLimits(keys, who); capped && l.State == "ready" && l.Priority > m {
		l.Priority = m
	}
	if l.State == "done" {
		l.Holder = who // the verifier
	}
	if l.State == "claimed" && who != l.Holder {
		return Lease{}, fmt.Errorf("lease %s: holder %q did not sign it (%q did)", oid, l.Holder, who)
	}
	return l, nil
}

// MakeReady marks a task claimable. It fails if the task is already ready or
// claimed.
func (r Repo) MakeReady(keys Auth, s Signer, task, objective string, priority int, now int64) error {
	return r.MakeReadyAll(keys, s, []Lease{{Task: task, Objective: objective, Priority: priority}}, now)
}

// MakeReadyAll marks every task in ls claimable (Task, Objective and Priority
// read) in one transaction: all or none, so against a remote it is one push
// however many there are. Should any be ready or claimed already, it fails
// whole.
func (r Repo) MakeReadyAll(keys Auth, s Signer, ls []Lease, now int64) error {
	if !keys.Can(s.Agent, RolePlanner, now) {
		return fmt.Errorf("%w: %s is not a planner", ErrRole, s.Agent)
	}
	return r.makeReady(keys, s, ls, now)
}

// ReadyOwn queues, at no priority, a task a worker filed and wants to take
// itself, without a planner: the gate checks it is the filer's and has a
// done-when. Only a task never queued may be, so a planner's unready or a
// lease's end still stands.
func (r Repo) ReadyOwn(keys Auth, s Signer, task, objective string, now int64) error {
	if !keys.Can(s.Agent, RoleWorker, now) {
		return fmt.Errorf("%w: %s is not a worker", ErrRole, s.Agent)
	}
	if h := r.headOf(task); h != "" {
		if l, err := r.readLease(h, keys); err != nil || l.State != "filed" {
			return fmt.Errorf("%s was queued before: %w", task, ErrNotReady)
		}
	}
	return r.makeReady(keys, s, []Lease{{Task: task, Objective: objective}}, now)
}

func (r Repo) makeReady(keys Auth, s Signer, ls []Lease, now int64) error {
	if err := HoldsKey(keys, s); err != nil {
		return err
	}
	// A task queued again (withdrawn, then back in live work) chains its
	// new marker to its head and goes on from its highest epoch, so its
	// lease history and every write fenced by it survive, and no epoch is
	// handed out twice.
	heads := map[string]string{}
	for _, l := range ls {
		if h := r.headOf(l.Task); h != "" {
			heads[l.Task] = h
		}
	}
	hist, _, err := r.histories(heads, keys)
	if err != nil {
		return err
	}
	var lines []string
	for _, l := range ls {
		if !idRe.MatchString(l.Task) {
			return fmt.Errorf("task id %q invalid", l.Task)
		}
		head := heads[l.Task]
		if r.resolve(ClaimPrefix+l.Task) != "" {
			return fmt.Errorf("%s is claimed: %w", l.Task, ErrMoved)
		}
		// Not ErrMoved: reading it again and retrying would only loop.
		if rd := r.resolve(ReadyPrefix + l.Task); rd != "" {
			p := "?"
			if m, err := r.readLease(rd, keys); err == nil {
				p = strconv.Itoa(m.Priority)
			}
			return fmt.Errorf("%s is already ready at priority %s; prioritize changes its priority", l.Task, p)
		}
		top := 0
		for ep := range hist[l.Task] {
			top = max(top, ep)
		}
		m, err := r.marker(s, head, Lease{Task: l.Task, Objective: l.Objective, Priority: l.Priority, State: "ready", Epoch: top}, now)
		if err != nil {
			return err
		}
		lines = append(lines, "create "+ReadyPrefix+l.Task+" "+m, moveHead(l.Task, m, head))
	}
	if len(lines) == 0 {
		return nil
	}
	return r.transact(lines...)
}

// UnreadyAll withdraws the ready marker of every task in tasks, leaving
// each task open, in one transaction: all or none. A task claimed or
// withdrawn meanwhile fails it whole.
func (r Repo) UnreadyAll(keys Auth, s Signer, tasks []string, now int64) error {
	if err := HoldsKey(keys, s); err != nil {
		return err
	}
	if !keys.Can(s.Agent, RolePlanner, now) {
		return fmt.Errorf("%w: %s is not a planner", ErrRole, s.Agent)
	}
	var lines []string
	for _, task := range tasks {
		ready := r.resolve(ReadyPrefix + task)
		if ready == "" {
			return fmt.Errorf("%s: %w", task, ErrNotReady)
		}
		m, err := r.marker(s, ready, Lease{Task: task, State: "withdrawn"}, now)
		if err != nil {
			return err
		}
		lines = append(lines, "delete "+ReadyPrefix+task+" "+ready, moveHead(task, m, r.headOf(task)))
	}
	if len(lines) == 0 {
		return nil
	}
	return r.transact(lines...)
}

// checkScopes refuses a scope that is empty, spans lines or has surrounding
// space.
func checkScopes(scopes []string) error {
	for _, sc := range scopes {
		if strings.TrimSpace(sc) != sc || sc == "" || strings.ContainsAny(sc, "\n\r") {
			return fmt.Errorf("scope %q: one line, no surrounding space", sc)
		}
	}
	return nil
}

// Claim takes a ready task: one transaction deletes the ready marker it read
// and creates a lease, so of any number of racing claimants exactly one wins.
// scopes are what the holder declares it will touch; a renew keeps them and
// may add more.
func (r Repo) Claim(s Signer, task string, ttl, now int64, keys Auth, scopes ...string) (Lease, error) {
	if err := HoldsKey(keys, s); err != nil {
		return Lease{}, err
	}
	if err := checkScopes(scopes); err != nil {
		return Lease{}, err
	}
	if !keys.Can(s.Agent, RoleWorker, now) {
		return Lease{}, fmt.Errorf("%w: %s is not a worker", ErrRole, s.Agent)
	}
	head := r.headOf(task)
	ready := r.resolve(ReadyPrefix + task)
	if ready == "" {
		return Lease{}, ErrNotReady
	}
	m, err := r.readLease(ready, keys)
	if err != nil {
		return Lease{}, err
	}
	l := Lease{Task: task, Objective: m.Objective, Priority: m.Priority, Epoch: m.Epoch + 1,
		Holder: s.Agent, Expires: now + ttl, State: "claimed", Scopes: scopes}
	oid, err := r.marker(s, ready, l, now)
	if err != nil {
		return Lease{}, err
	}
	if err := r.transact(
		"delete "+ReadyPrefix+task+" "+ready,
		"create "+ClaimPrefix+task+" "+oid,
		moveHead(task, oid, head),
	); err != nil {
		if r.LocalOnly() || errors.Is(err, ErrMoved) {
			return Lease{}, ErrNotReady
		}
		return Lease{}, err // the remote could not be reached: not a lost race
	}
	l.OID, l.At = oid, now
	return l, nil
}

// Renew extends the holder's lease, conditioned on the lease being the one it
// holds. A reap that won first makes this fail with ErrLost.
func (r Repo) Renew(s Signer, task string, ttl, now int64, keys Auth, doing ...string) (Lease, error) {
	return r.RenewWith(s, task, ttl, now, keys, strings.Join(doing, " "), nil)
}

// RenewWith is Renew that also declares scopes: they join the lease's own,
// in the order first declared, and none is ever dropped. An agent learns
// what it will touch only after reading the brief, so this is where a lease
// taken by next gets its scopes.
func (r Repo) RenewWith(s Signer, task string, ttl, now int64, keys Auth, step string, scopes []string) (Lease, error) {
	if err := HoldsKey(keys, s); err != nil {
		return Lease{}, err
	}
	if err := CheckStep(step); err != nil {
		return Lease{}, err
	}
	if err := checkScopes(scopes); err != nil {
		return Lease{}, err
	}
	head := r.headOf(task)
	cur, err := r.current(task, keys)
	if err != nil {
		return Lease{}, err
	}
	if cur.Holder != s.Agent {
		return Lease{}, ErrNotHolder
	}
	if !keys.Can(s.Agent, RoleWorker, now) {
		return Lease{}, fmt.Errorf("%w: %s may no longer work (its delegation expired or was revoked)", ErrRole, s.Agent)
	}
	next := cur
	next.Expires, next.OID = now+ttl, ""
	next.Scopes = slices.Clone(cur.Scopes)
	for _, sc := range scopes {
		if !slices.Contains(next.Scopes, sc) {
			next.Scopes = append(next.Scopes, sc)
		}
	}
	if step != "" {
		next.Doing, next.DoingAt = step, now
	}
	oid, err := r.marker(s, cur.OID, next, now)
	if err != nil {
		return Lease{}, err
	}
	if err := r.transact("update "+ClaimPrefix+task+" "+oid+" "+cur.OID, moveHead(task, oid, head)); err != nil {
		if !r.LocalOnly() && !errors.Is(err, ErrMoved) {
			return Lease{}, err
		}
		return Lease{}, ErrLost
	}
	next.OID, next.At = oid, now
	return next, nil
}

// Release hands the task back. It refuses without a handoff note, writes the
// note to the holder's lane under the lease's fence, then returns the task to
// ready in one transaction conditioned on the lease it held.
func (r Repo) Release(s Signer, task, handoff string, now int64, keys Auth) error {
	return r.ReleaseWhy(s, task, handoff, "", now, keys)
}

// ReleaseWhy is Release with a stall reason on the handoff, one of
// StallReasons, or "" for none.
func (r Repo) ReleaseWhy(s Signer, task, handoff, reason string, now int64, keys Auth) error {
	if err := HoldsKey(keys, s); err != nil {
		return err
	}
	if strings.TrimSpace(handoff) == "" {
		return ErrNoHandoff
	}
	head := r.headOf(task)
	cur, err := r.current(task, keys)
	if err != nil {
		return err
	}
	if cur.Holder != s.Agent {
		return ErrNotHolder
	}
	if _, err := r.Append(s, 0, Event{V: 1, Kind: KindHandoff, Task: task, Text: handoff, Reason: reason, Fence: cur.Epoch}, now); err != nil {
		return err
	}
	return r.reopen(s, cur, head, "release", now)
}

// ReleaseNoted hands the task back when its holder already wrote the
// handoff under this lease; the caller checks that (gate.Release).
func (r Repo) ReleaseNoted(s Signer, task string, now int64, keys Auth) error {
	if err := HoldsKey(keys, s); err != nil {
		return err
	}
	head := r.headOf(task)
	cur, err := r.current(task, keys)
	if err != nil {
		return err
	}
	if cur.Holder != s.Agent {
		return ErrNotHolder
	}
	return r.reopen(s, cur, head, "release", now)
}

// Reap returns an expired lease to ready. Any agent may reap; the
// transaction is conditioned on the exact lease read, so a renewal that
// landed first wins and the reap fails.
func (r Repo) Reap(s Signer, task string, now int64, keys Auth) error {
	if err := HoldsKey(keys, s); err != nil {
		return err
	}
	if _, ok := keys.Key(s.Agent); !ok {
		return fmt.Errorf("%w: %s is not an agent in policy", ErrRole, s.Agent)
	}
	head := r.headOf(task)
	cur, err := r.current(task, keys)
	if err != nil {
		return err
	}
	if now < cur.Expires {
		return ErrNotExpired
	}
	return r.reopen(s, cur, head, "reap", now)
}

func (r Repo) reopen(s Signer, cur Lease, head, why string, now int64) error {
	upto, err := r.LaneTips(cur.Holder)
	if err != nil {
		return err
	}
	if why == "release" {
		// The holder's last writes under the lease (the status undo, the
		// handoff) may be dated a second after the now the release began
		// with, since a lane never goes back. A release is never dated
		// before them, or the fold would fence them out.
		for _, tip := range upto {
			now = max(now, r.commitTime(tip))
		}
	}
	m, err := r.marker(s, cur.OID, Lease{Task: cur.Task, Objective: cur.Objective, Priority: cur.Priority,
		Epoch: cur.Epoch, State: "ready", EndedBy: why, Upto: upto}, now)
	if err != nil {
		return err
	}
	if err := r.transact(
		"delete "+ClaimPrefix+cur.Task+" "+cur.OID,
		"create "+ReadyPrefix+cur.Task+" "+m,
		moveHead(cur.Task, m, head),
	); err != nil {
		// A push the host applied but answered as failed, then tried again,
		// finds its own move already made: that is not a lost claim.
		if why == "release" && r.endedBy(s.Agent, cur, why) {
			return nil
		}
		if !r.LocalOnly() && !errors.Is(err, ErrMoved) {
			return err
		}
		return ErrLost
	}
	return nil
}

// endedBy reports whether lease cur was already ended by agent's own move
// why: after a sync, the marker whose parent is cur in the task's head
// history is signed by agent and ended by why. A reap or another holder's
// move that came first names someone else, or another why.
func (r Repo) endedBy(agent string, cur Lease, why string) bool {
	if !r.LocalOnly() {
		if _, err := r.Sync(); err != nil {
			return false
		}
	}
	tip := r.headOf(cur.Task)
	if tip == "" {
		return false
	}
	out, err := r.git("", "log", "--first-parent", "--format=%H %P", tip)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[1] != cur.OID {
			continue
		}
		info, err := r.git("", "log", "-1", "--format=%cn%n%B", f[0])
		if err != nil {
			return false
		}
		who, body, _ := strings.Cut(info, "\n")
		return who == agent && strings.Contains(body, "\nTafereel-Ended-By: "+why+"\n") && strings.Contains(body, "Tafereel-State: ready\n")
	}
	return false
}

func (r Repo) current(task string, keys Auth) (Lease, error) {
	oid := r.resolve(ClaimPrefix + task)
	if oid == "" {
		return Lease{}, ErrNotClaimed
	}
	return r.readLease(oid, keys)
}

// List reads every lease or marker under a prefix.
func (r Repo) List(prefix string, keys Auth) ([]Lease, error) {
	out, err := r.git("", "for-each-ref", "--format=%(objectname)", prefix)
	if err != nil {
		return nil, err
	}
	return r.leasesAt(strings.Fields(out), keys)
}

// leasesAt reads the leases or markers at oids, in one process, leaving out
// any that does not verify.
func (r Repo) leasesAt(oids []string, keys Auth) ([]Lease, error) {
	objs, err := r.readObjects(oids)
	if err != nil {
		return nil, err
	}
	seen := r.verified()
	defer seen.save()
	var ls []Lease
	for _, obj := range objs {
		l, err := leaseFrom(obj, keys, seen)
		if err != nil {
			continue // an unverifiable marker is not offered as work
		}
		ls = append(ls, l)
	}
	return ls, nil
}

// Tenure is one epoch of a task's lease history: who held it, and when it
// ended (0 while it is current).
type Tenure struct {
	Holder     string
	Start, End int64
	EndedBy    string   // "release" or "reap" once it ended
	Upto       []string // the holder's lane tips when it ended, where the ending marker names them
}

// History walks a task's head back through its parents and returns each
// epoch's tenure, which the fold uses to fence events. The head outlives
// the markers: a task withdrawn or closed keeps no ready or claim ref, and
// the work done under its leases must still land.
func (r Repo) History(task string, keys Auth) (map[int]Tenure, error) {
	tip := r.headOf(task)
	for _, p := range []string{ClaimPrefix, ReadyPrefix, DonePrefix} {
		if tip == "" {
			tip = r.resolve(p + task) // a workspace from before heads
		}
	}
	h := map[int]Tenure{}
	if tip == "" {
		return h, nil
	}
	hs, _, err := r.histories(map[string]string{task: tip}, keys)
	if err != nil {
		return nil, err
	}
	return hs[task], nil
}

// histories walks every task's lease chain at once, first parents only,
// reading one level of every chain per git process: as many processes as
// the longest chain is deep, not three per task. It returns each task's
// tenures and the markers it dropped (checkChain).
func (r Repo) histories(tips map[string]string, keys Auth) (map[string]map[int]Tenure, []Orphan, error) {
	chains, drops, err := r.chains(tips, keys)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]map[int]Tenure{}
	for task := range tips {
		out[task] = tenures(chains[task])
	}
	return out, drops, nil
}

// chains reads every task's lease chain, newest first, keeping only the
// markers checkChain accepts and naming the rest. A commit that is not a
// lease signed by a key the policy knows is named and stepped over to its
// parent: anyone who can push could write such a ref, and it must neither
// stop the whole workspace from being read nor cut the history under it.
func (r Repo) chains(tips map[string]string, keys Auth) (map[string][]Lease, []Orphan, error) {
	read := map[string][]Lease{}
	var drops []Orphan
	at := map[string]string{} // task -> next commit to read
	for task, tip := range tips {
		at[task] = tip
	}
	for len(at) > 0 {
		var oids []string
		for _, oid := range at {
			oids = append(oids, oid)
		}
		objs, err := r.readObjects(oids)
		if err != nil {
			return nil, nil, err
		}
		byOID := map[string]object{}
		for _, o := range objs {
			byOID[o.oid] = o
		}
		for task, oid := range at {
			o, ok := byOID[oid]
			if !ok || o.typ != "commit" {
				drops = append(drops, Orphan{ID: oid, Task: task, Reason: "lease marker dropped: not a commit"})
				delete(at, task)
				continue
			}
			if l, err := leaseFrom(o, keys, r.verified()); err != nil {
				drops = append(drops, Orphan{ID: oid, Task: task, Reason: "lease marker dropped: " + err.Error()})
			} else {
				read[task] = append(read[task], l)
			}
			_, _, _, parent := sshsig.SplitCommit(o.body)
			if parent == "" {
				delete(at, task)
				continue
			}
			at[task] = parent
		}
	}
	chains := map[string][]Lease{}
	for task, chain := range read {
		kept, dropped := checkChain(task, chain, keys)
		chains[task] = kept
		drops = append(drops, dropped...)
	}
	sort.Slice(drops, func(i, j int) bool {
		if drops[i].Task != drops[j].Task {
			return drops[i].Task < drops[j].Task
		}
		return drops[i].ID < drops[j].ID
	})
	return chains, drops, nil
}

// checkChain keeps the markers of one task's chain (newest first, as read)
// whose transition from the marker before them is one tafereel makes, signed
// by an agent whose role allows it, and names the rest as dropped. Each
// marker is judged against its parent as written, so a forged marker drops
// alone and the honest moves made after it still count; a move that ends or
// extends a tenure counts only if that tenure's own marker was kept, and a
// claim's epoch must rise by one over its ready marker and above every
// epoch kept before it, so no tenure is ended, stretched or taken over by a
// marker that was dropped.
func checkChain(task string, chain []Lease, a Auth) ([]Lease, []Orphan) {
	var kept []Lease
	var drops []Orphan
	var p *Lease
	pk := false // p was kept
	top := 0    // the highest epoch of a claim kept so far
	for i := len(chain) - 1; i >= 0; i-- {
		l := chain[i]
		why := markerFault(task, l, p, pk, top, a)
		if why == "" {
			kept = append(kept, l)
			if l.State == "claimed" {
				top = max(top, l.Epoch)
			}
		} else {
			drops = append(drops, Orphan{ID: l.OID, Task: task, Reason: "lease marker dropped: " + why})
		}
		p, pk = &chain[i], why == ""
	}
	slices.Reverse(kept)
	return kept, drops
}

// markerFault says why marker l, following p (nil at the chain's root),
// is not a move tafereel makes, or "" when it is.
func markerFault(task string, l Lease, p *Lease, pk bool, top int, a Auth) string {
	can := func(roles ...string) bool { return canAny(a, l.By, roles, l.At) }
	after := func(states ...string) bool { return p != nil && slices.Contains(states, p.State) }
	switch {
	case l.Task != task:
		return fmt.Sprintf("names task %q", l.Task)
	case l.State == "filed":
		if p != nil || l.By != l.Holder || !MayWrite(a, l.By, KindFile, l.At) {
			return fmt.Sprintf("a filing marker by %s is the root of a chain, signed by a filer", l.By)
		}
	case l.State == "ready" && l.EndedBy != "" && after("claimed"):
		switch {
		case !pk:
			return "ends a lease that was itself dropped"
		case l.Epoch != p.Epoch:
			return fmt.Sprintf("ends epoch %d after a lease of epoch %d", l.Epoch, p.Epoch)
		case l.EndedBy == "release" && l.By != p.Holder:
			return fmt.Sprintf("a release by %s of %s's lease", l.By, p.Holder)
		case l.EndedBy == "reap" && !can(AnyAgent):
			return l.By + " is not an agent in the policy"
		case l.EndedBy == "reap" && l.At < p.Expires:
			return fmt.Sprintf("a reap by %s %ds before the lease expired", l.By, p.Expires-l.At)
		case l.EndedBy != "release" && l.EndedBy != "reap":
			return fmt.Sprintf("ended by %q", l.EndedBy)
		}
	case l.State == "ready" && after("ready"): // reissued: a new priority or objective
		if !pk && l.EndedBy != "" || l.Epoch != p.Epoch || l.EndedBy != p.EndedBy || !can(RolePlanner) {
			return fmt.Sprintf("a reissued ready marker by %s that changes more than a planner's priority or objective", l.By)
		}
	case l.State == "ready" && l.EndedBy == "" && !after("claimed", "ready"):
		own := can(RoleWorker) && (p == nil || p.State == "filed" && p.Holder == l.By)
		switch {
		case !can(RolePlanner) && !own:
			return l.By + " queued it without the planner role"
		case l.Epoch != top:
			return fmt.Sprintf("queued at epoch %d where the last lease was %d", l.Epoch, top)
		}
	case l.State == "claimed" && after("ready"):
		switch {
		case !can(RoleWorker):
			return l.By + " claimed it without the worker role"
		case l.Epoch != p.Epoch+1 || l.Epoch <= top:
			return fmt.Sprintf("a claim at epoch %d after a ready marker at %d, with epoch %d already held", l.Epoch, p.Epoch, top)
		}
	case l.State == "claimed" && after("claimed"): // renewed
		if !pk || l.Epoch != p.Epoch || l.Holder != p.Holder || !can(RoleWorker) {
			return fmt.Sprintf("a renewal by %s of a lease it does not hold", l.By)
		}
	case l.State == "withdrawn" && after("ready"):
		if !can(RolePlanner) {
			return l.By + " withdrew it without the planner role"
		}
	case l.State == "closed" && after("ready"):
		if !MayWrite(a, l.By, KindClose, l.At) && !can(RoleWorker) {
			return l.By + " closed it without a role that may"
		}
	case l.State == "done":
		if !can(RoleVerifier, RoleWorker) {
			return l.By + " marked it done without the verifier or worker role"
		}
	default:
		prev := "nothing"
		if p != nil {
			prev = p.State
		}
		return fmt.Sprintf("a %s marker after %s", l.State, prev)
	}
	return ""
}

// Span is a stretch of time, unix seconds, End after Start.
type Span struct{ Start, End int64 }

// ReadySpans is when each task sat ready on the queue: from each ready
// marker to the next move in its chain (a claim, a withdrawal, Done), or to
// now while it is still ready.
func (r Repo) ReadySpans(keys Auth, now int64) (map[string][]Span, error) {
	tips, err := r.tips()
	if err != nil {
		return nil, err
	}
	chains, _, err := r.chains(tips, keys)
	if err != nil {
		return nil, err
	}
	out := map[string][]Span{}
	for task, chain := range chains {
		for i, l := range chain {
			if l.State != "ready" {
				continue
			}
			end := now // the newest marker: still ready
			if i > 0 {
				end = chain[i-1].At
			}
			if end > l.At {
				out[task] = append(out[task], Span{l.At, end})
			}
		}
	}
	return out, nil
}

// tenures folds one chain, newest first: a ready marker ends the epoch below
// it; the oldest lease commit of an epoch is its start.
func tenures(chain []Lease) map[int]Tenure {
	h := map[int]Tenure{}
	ends := map[int]int64{}
	endedBy := map[int]string{}
	upto := map[int][]string{}
	for _, l := range chain {
		switch l.State {
		case "ready":
			if l.EndedBy != "" {
				// The chain runs newest first, so the marker that ended the
				// lease, the oldest, sets these, and a reissue moves neither.
				ends[l.Epoch], endedBy[l.Epoch], upto[l.Epoch] = l.At, l.EndedBy, l.Upto
			}
		case "claimed":
			t := h[l.Epoch]
			t.Holder, t.Start, t.End, t.EndedBy, t.Upto = l.Holder, l.At, ends[l.Epoch], endedBy[l.Epoch], upto[l.Epoch]
			h[l.Epoch] = t
		}
	}
	return h
}

// Fences gathers lease history for every task that has one, from each
// task's head, which stays when a withdrawal or close removes its marker.
func (r Repo) Fences(keys Auth) (map[string]map[int]Tenure, error) {
	f, _, err := r.LeaseRecord(keys)
	return f, err
}

// LeaseRecord is Fences with the lease markers it dropped, named.
func (r Repo) LeaseRecord(keys Auth) (map[string]map[int]Tenure, []Orphan, error) {
	tips, err := r.tips()
	if err != nil {
		return nil, nil, err
	}
	return r.histories(tips, keys)
}

// tips is each task's newest lease commit: its head, else its marker.
func (r Repo) tips() (map[string]string, error) {
	out, err := r.git("", "for-each-ref", "--format=%(refname) %(objectname)", ReadyPrefix, ClaimPrefix, DonePrefix, HeadPrefix)
	if err != nil {
		return nil, err
	}
	// A task holds one marker at a time: every transition deletes one and
	// creates the next in the same ref transaction, and moves the head to
	// it. A head wins over a marker; a marker alone is from before heads.
	tips, heads := map[string]string{}, map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if ref, oid, ok := strings.Cut(line, " "); ok {
			task := ref[strings.LastIndex(ref, "/")+1:]
			if strings.HasPrefix(ref, HeadPrefix) {
				heads[task] = oid
			} else {
				tips[task] = oid
			}
		}
	}
	maps.Copy(tips, heads)
	return tips, nil
}

// LeaseOf returns a task's exclusive state: its lease while claimed, its
// marker while ready, and nil when it is neither.
func (r Repo) LeaseOf(task string, keys Auth) (*Lease, error) {
	for _, p := range []string{ClaimPrefix, ReadyPrefix} {
		if oid := r.resolve(p + task); oid != "" {
			l, err := r.readLease(oid, keys)
			if err != nil {
				return nil, err
			}
			return &l, nil
		}
	}
	return nil, nil
}

// ReadiedSince counts the tasks agent made ready, or reissued ready, at or
// after since (unix), read from every task's marker history. git prunes
// the walk at since, which it reads wrongly for times near 1970, so tests
// use real dates.
func (r Repo) ReadiedSince(agent string, since int64) (int, error) {
	out, err := r.git("", "log", "--glob="+strings.TrimSuffix(HeadPrefix, "/")+"/*",
		"--format=%an%x00%ct%x00%B%x01", "--since=@"+strconv.FormatInt(since, 10))
	if err != nil {
		return 0, err
	}
	tasks := map[string]bool{}
	for _, c := range strings.Split(out, "\x01") {
		f := strings.SplitN(strings.TrimLeft(c, "\n"), "\x00", 3)
		if len(f) < 3 || f[0] != agent {
			continue
		}
		if at, _ := strconv.ParseInt(f[1], 10, 64); at < since {
			continue
		}
		var task string
		ready := false
		for _, line := range strings.Split(f[2], "\n") {
			k, v, _ := strings.Cut(line, ": ")
			switch k {
			case "Tafereel-State":
				ready = v == "ready"
			case "Tafereel-Task":
				task = v
			}
		}
		if ready && task != "" {
			tasks[task] = true
		}
	}
	return len(tasks), nil
}
