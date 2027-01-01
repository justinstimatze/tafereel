package kernel

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// DonePrefix holds one verdict per finished task: refs/tafereel/done/<task>.
const DonePrefix = "refs/tafereel/done/"

// Refusal is a gate's answer with every reason at once. Its text is the
// kind and the reasons joined by "; "; Reasons keeps them apart for a caller
// that reports them one by one, and errors.Is matches the kind.
type Refusal struct {
	Kind    error
	Reasons []string
}

func (r *Refusal) Error() string { return r.Kind.Error() + ": " + strings.Join(r.Reasons, "; ") }
func (r *Refusal) Unwrap() error { return r.Kind }

// ErrNotVerifiable carries every reason a task cannot be marked done, all at
// once: a gate that names one reason per round turns into a loop.
var ErrNotVerifiable = errors.New("not verifiable")

// DoneWhenProblems reads a Done-when section and lists what keeps it from
// being complete: no items, unticked items, ticked items without a citation.
// A citation is a " · " segment after the claim, typed `<kind>:<value>`
// (Citation); internal/gate looks up path: and task: citations.
func DoneWhenProblems(text string) []string {
	var probs []string
	items := 0
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "- [ ]"):
			items++
			probs = append(probs, fmt.Sprintf("line %d not ticked: %s", i+1, line))
		case strings.HasPrefix(line, "- [x]"), strings.HasPrefix(line, "- [X]"):
			items++
			if _, _, ok := Citation(line); !ok {
				probs = append(probs, fmt.Sprintf("line %d ticked without a typed citation after ' · ': %s; %s", i+1, line, CitationFix(line)))
			}
		}
	}
	if items == 0 {
		probs = append(probs, "Done-when has no checklist items")
	}
	return probs
}

// StaleTicks names t's ticked done-when lines when another section, not
// source (the import's copy), changed after t's newest evidence carrying a
// ref: those ticks rest on proof of an older version of the task. A task
// with no such evidence is left to the citation check.
func StaleTicks(t *Task) []string {
	dw := t.Sections["done-when"]
	if dw == nil {
		return nil
	}
	proof := int64(0)
	for _, e := range t.Evidence {
		if e.Ref != "" {
			proof = max(proof, e.At)
		}
	}
	changed, at := "", int64(0)
	for _, name := range slices.Sorted(maps.Keys(t.Sections)) {
		if c := t.Sections[name].Current; name != "done-when" && name != "source" && c.At > at {
			changed, at = name, c.At
		}
	}
	if proof == 0 || at <= proof {
		return nil
	}
	var out []string
	for i, raw := range strings.Split(dw.Current.Text, "\n") {
		if line := strings.TrimSpace(raw); strings.HasPrefix(line, "- [x]") || strings.HasPrefix(line, "- [X]") {
			out = append(out, fmt.Sprintf("line %d is ticked on evidence older than the last change to %s; record evidence against the task as it now reads, then verify again: %s", i+1, changed, line))
		}
	}
	return out
}

// Claims is a done-when's checklist with tick marks and citations removed:
// what the lines claim, so ticking them leaves it the same.
func Claims(text string) string {
	var out []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		for _, m := range []string{"- [ ]", "- [x]", "- [X]"} {
			if c, ok := strings.CutPrefix(line, m); ok {
				c, _, _ = strings.Cut(c, " · ")
				out = append(out, strings.TrimSpace(c))
			}
		}
	}
	return strings.Join(out, "\n")
}

// DroppedClaims are the claim lines agreed before an agent that has held
// the task first rewrote its done-when that the current done-when no
// longer has, word for word: a check it removed or changed. Lines it
// added, and a first fill of an empty done-when, are not among them.
func (t *Task) DroppedClaims() []string {
	if t == nil || t.ClaimsRewritten == nil || t.AgreedClaims == "" || t.Sections["done-when"] == nil {
		return nil
	}
	now := strings.Split(Claims(t.Sections["done-when"].Current.Text), "\n")
	var out []string
	for _, c := range strings.Split(t.AgreedClaims, "\n") {
		if c != "" && !slices.Contains(now, c) {
			out = append(out, c)
		}
	}
	return out
}

// keepsAll reports whether claims has every line of agreed.
func keepsAll(claims, agreed string) bool {
	have := strings.Split(claims, "\n")
	for _, c := range strings.Split(agreed, "\n") {
		if c != "" && !slices.Contains(have, c) {
			return false
		}
	}
	return true
}

// doneWhenItems counts a done-when's checklist lines, ticked or not.
func doneWhenItems(text string) int {
	n := 0
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "- [ ]") || strings.HasPrefix(line, "- [x]") || strings.HasPrefix(line, "- [X]") {
			n++
		}
	}
	return n
}

// Citation is the first " · " segment after a done-when line's claim that
// is typed, `<kind>:<value>` with kind one of commit, check, pr, run, path,
// task, fact or url: so "claim · how it was checked · commit:abc" cites
// commit abc. val is the value's first word; prose may follow it.
func Citation(line string) (kind, val string, ok bool) {
	// The claim itself starts "- [x]", which never parses as a kind.
	for _, seg := range strings.Split(line, " · ") {
		k, v, typed := strings.Cut(strings.TrimSpace(seg), ":")
		if f := strings.Fields(v); typed && citationKinds[k] && len(f) > 0 {
			return k, f[0], true
		}
	}
	return "", "", false
}

// CitationFix says how to cite a ticked line that has no typed citation:
// the typed form of a segment written loosely, "PR #12" as pr:12 or
// "file:x" as path:x, or else the kinds there are.
func CitationFix(line string) string {
	for _, seg := range strings.Split(line, " · ")[1:] {
		f := strings.Fields(seg)
		if len(f) == 0 {
			continue
		}
		if v, ok := strings.CutPrefix(f[0], "file:"); ok && v != "" {
			return "write its citation typed, as ' · path:" + v + "'"
		}
		if k := strings.ToLower(strings.TrimSuffix(f[0], ":")); len(f) > 1 && citationKinds[k] {
			return "write its citation typed, as ' · " + k + ":" + strings.TrimPrefix(f[1], "#") + "'"
		}
	}
	return "end it with ' · ' and a typed citation: commit:<sha>, run:<id>, pr:<n>, check:<name>, path:<file>, task:<id>, fact:<what> or url:<link>"
}

var citationKinds = map[string]bool{"commit": true, "check": true, "pr": true, "run": true,
	"path": true, "task": true, "fact": true, "url": true}

// Verify marks a task Done. It refuses, with every reason at once, unless
// the task's Done-when is complete with typed citations and nobody else
// holds it. Under a policy with IndependentVerify it also needs a verifier
// that never held a lease on the task (no key both does and certifies the
// work), and the task released first. Without it, the worker that did the
// work may mark it Done, ending its own claim in the same transaction. The
// verdict names the Done-when version it checked, so an edit after
// verification undoes it.
func (r Repo) Verify(s Signer, task string, st *State, now int64, auth Auth) error {
	return r.VerifyWith(s, task, st, now, auth, nil, false)
}

// VerifyWith is Verify refusing also for why, the reasons a caller found
// outside the store (internal/gate: commits not yet on main), so one
// refusal lists every reason at once. accept is the verifier's acceptance
// of a holder's rewrite of the done-when (DroppedClaims): without it such a
// task is refused, naming the lines; with it the Done marker names the
// rewrite accepted.
func (r Repo) VerifyWith(s Signer, task string, st *State, now int64, auth Auth, why []string, accept bool) error {
	if err := HoldsKey(auth, s); err != nil {
		return err
	}
	head := r.headOf(task)
	strict := Independent(auth)
	if !mayMarkDone(auth, s.Agent, now) {
		if strict {
			why = append(why, s.Agent+" is not a verifier")
		} else {
			why = append(why, s.Agent+" is neither a worker nor a verifier")
		}
	}
	var claim string // the signer's own claim, ended by marking Done
	if oid := r.resolve(ClaimPrefix + task); oid != "" {
		l, err := r.readLease(oid, auth)
		switch {
		case err != nil:
			return err
		case l.Holder != s.Agent:
			why = append(why, "the task is held by "+l.Holder+"; it marks it Done or releases it for verification")
		default:
			claim = oid
		}
	}
	if strict {
		hist, err := r.History(task, auth)
		if err != nil {
			return err
		}
		for epoch, t := range hist {
			if t.Holder == s.Agent {
				why = append(why, fmt.Sprintf("%s held this task (epoch %d) and cannot verify it: this workspace requires independent verification", s.Agent, epoch))
			}
		}
	}
	t := st.Tasks[task]
	if strict && t != nil {
		if by := wroteUnderLease(t, s.Agent); by != "" {
			why = append(why, by)
		}
	}
	var checked string
	if t != nil && t.Sections["done-when"] != nil {
		checked = t.Sections["done-when"].Current.ID
	}
	why = append(why, taskRefusals(t, s.Agent, now, auth)...)
	var accepted string
	if dropped := t.DroppedClaims(); len(dropped) > 0 {
		if !accept {
			why = append(why, fmt.Sprintf("%s, who has held the task, removed or changed these done-when lines: %q; judge them against the spec as it stood before (the brief shows both), then verify with accept_rewrite", t.ClaimsRewritten.By, dropped))
		}
		accepted = t.ClaimsRewritten.ID
	}
	if len(why) > 0 {
		return &Refusal{Kind: ErrNotVerifiable, Reasons: why}
	}
	ready := r.resolve(ReadyPrefix + task)
	// The done marker continues the lease chain from the head, which a task
	// off the queue still has: a marker with no parent would drop every epoch
	// from the record, and the fold would then fence out the work done under them.
	m, err := r.marker(s, cmp.Or(head, claim, ready), Lease{Task: task, State: "done", Checked: checked, Accepted: accepted}, now)
	if err != nil {
		return err
	}
	// A verdict that stopped counting (reopened, or its done-when edited)
	// is replaced; one that still counts makes this a lost race.
	ops := []string{"create " + DonePrefix + task + " " + m, moveHead(task, m, head)}
	if old := r.resolve(DonePrefix + task); old != "" && t.Done == nil {
		ops[0] = "update " + DonePrefix + task + " " + m + " " + old
	}
	if ready != "" {
		ops = append(ops, "delete "+ReadyPrefix+task+" "+ready)
	}
	if claim != "" {
		ops = append(ops, "delete "+ClaimPrefix+task+" "+claim)
	}
	if err := r.transact(ops...); err != nil {
		return fmt.Errorf("verify lost a race (claimed, or already done): %w", err)
	}
	return nil
}

// taskRefusals is every reason verify refuses agent on t that the fold
// alone decides: the done-when's own state, stale ticks, open defective
// checks, a contested done-when and the status machine's exit. VerifyWith
// and VerifyOffers both read it, so next never offers what verify refuses.
func taskRefusals(t *Task, agent string, now int64, auth Auth) []string {
	switch {
	case t == nil:
		return []string{"no such task"}
	case t.Sections["done-when"] == nil:
		return []string{"the task has no done-when section"}
	}
	why := DoneWhenProblems(t.Sections["done-when"].Current.Text)
	why = append(why, StaleTicks(t)...)
	for _, q := range t.DefectiveChecks() {
		why = append(why, fmt.Sprintf("Q%d by %s calls a done-when check defective (%s); %s answers it, fixing done-when if it agrees, then verify again", q.N, q.By, q.Check, cmp.Or(q.To, t.FiledBy)))
	}
	for _, c := range t.Contested {
		if c.Section == "done-when" {
			why = append(why, "done-when is contested; a judge resolves it first (tafereel_resolve, or tafereel resolve)")
		}
	}
	if err := CheckDone(StatusesOf(auth), t, canFor(auth, agent, now)); err != nil {
		why = append(why, err.Error())
	}
	return why
}

// RewriteGuardSince is when verdicts began to need the verifier's
// acceptance of a holder's done-when rewrite (DroppedClaims); one recorded
// before it is not re-judged, so Dones already marked keep counting.
const RewriteGuardSince = 1796176000 // 2026-12-02 01:46 UTC

// mayMarkDone: a verifier always; a worker too unless the workspace requires
// independent verification.
func mayMarkDone(a Auth, agent string, at int64) bool {
	return canMarkDone(a, agent, at, Independent(a))
}

func canMarkDone(a Auth, agent string, at int64, strict bool) bool {
	if a == nil {
		return true
	}
	return a.Can(agent, RoleVerifier, at) || (!strict && a.Can(agent, RoleWorker, at))
}

// keptDones are the Done markers turning independent verification on left
// counting (PolicyDoc.IndependentKept).
func keptDones(a Auth) map[string]bool {
	p, ok := a.(*Policy)
	if !ok || len(p.Doc.IndependentKept) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, oid := range p.Doc.IndependentKept {
		out[oid] = true
	}
	return out
}

// selfMarked names the Done markers that counting under pol, with
// independent verification off, would stop counting with it on: marked
// by an agent without the verifier role, by one that held the task, or by
// one that wrote under a lease on it.
func (r Repo) selfMarked(pol *Policy) ([]string, error) {
	st, _, err := NewReader(r, pol).Read()
	if err != nil {
		return nil, err
	}
	var out []string
	for id, t := range st.Tasks {
		if t.Done == nil {
			continue
		}
		self := !pol.Can(t.Done.By, RoleVerifier, t.Done.At) || wroteUnderLease(t, t.Done.By) != ""
		if !self {
			hist, err := r.History(id, pol)
			if err != nil {
				return nil, err
			}
			for _, h := range hist {
				self = self || h.Holder == t.Done.By
			}
		}
		if self {
			out = append(out, t.Done.ID)
		}
	}
	sort.Strings(out)
	return out, nil
}

// wroteUnderLease says why agent counts as a holder of t though its lease
// history shows no tenure of agent's: it wrote under a lease epoch the
// history no longer has, as a holder who rewrote the task's head to erase
// its tenure would have.
func wroteUnderLease(t *Task, agent string) string {
	for _, f := range t.Fenced {
		if f.By == agent {
			return agent + " wrote under a lease on this task (" + f.Text + ") and cannot verify it: this workspace requires independent verification"
		}
	}
	return ""
}

// applyDone sets Task.Done from recorded verdicts, re-checking on read what
// Verify checked on write, against the current policy: the signer still
// may mark Done, the Done-when it checked is still the current one and
// still complete, and, where independent verification is required, the
// signer never held the task. With only set, it sets just those tasks'.
func applyDone(st *State, o Opts, only map[string]bool) {
	independent, kept := Independent(o.Auth), keptDones(o.Auth)
	for _, v := range o.Done {
		strict := independent && !kept[v.OID]
		if only != nil && !only[v.Task] {
			continue
		}
		t := st.Tasks[v.Task]
		if t == nil {
			continue
		}
		why := ""
		dw := t.Sections["done-when"]
		switch {
		case !canMarkDone(o.Auth, v.Holder, v.At, strict) && strict:
			why = v.Holder + " does not hold the verifier role under the current policy"
		case !canMarkDone(o.Auth, v.Holder, v.At, strict):
			why = v.Holder + " holds neither the worker nor the verifier role under the current policy"
		case t.LastReopen() != nil && v.At <= t.LastReopen().At:
			why = "reopened by " + t.LastReopen().By + ": " + t.LastReopen().Text
		case dw == nil:
			why = "no done-when section"
		case dw.Current.ID != v.Checked:
			why = "done-when changed after it was verified"
		case len(DoneWhenProblems(dw.Current.Text)) > 0:
			why = "done-when is not complete"
		case v.At >= RewriteGuardSince && len(t.DroppedClaims()) > 0 && v.Accepted != t.ClaimsRewritten.ID:
			why = fmt.Sprintf("verified without accepting %s's rewrite of the done-when, which removed or changed %q; verify again with accept_rewrite", t.ClaimsRewritten.By, t.DroppedClaims())
		}
		for _, h := range o.Fences[v.Task] {
			if strict && h.Holder == v.Holder {
				why = v.Holder + " held this task and cannot verify it"
			}
		}
		if by := wroteUnderLease(t, v.Holder); strict && by != "" {
			why = by
		}
		if why != "" {
			t.NotDone = why
			continue
		}
		t.Done = &Verdict{ID: v.OID, By: v.Holder, At: v.At, Checked: v.Checked}
	}
}
