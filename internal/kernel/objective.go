package kernel

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// ObjectivePrefix holds one ref per objective, a chain of versions each
// signed by a person. An objective's id is stable; its content is versioned.
const ObjectivePrefix = "refs/tafereel/objectives/"

// Objective is one version of an objective: what people want, and what it may
// spend getting there.
type Objective struct {
	V      int    `json:"v"`
	Title  string `json:"title"`
	Intent string `json:"intent,omitempty"`
	// Budget is how many debiting events (file and patch) the objective's
	// tasks may carry in all; 0 means no limit. Evidence, handoffs and
	// resolves never debit: a worker at the limit can still report and hand
	// off, and a contest can still be settled.
	Budget int `json:"budget,omitempty"`
	// Refs names the record this objective mirrors in another system, by
	// that system's own id: {"notion": "<page id>", "linear": "<project
	// id>"}. A tool joining tafereel to another system joins on these,
	// never on titles.
	Refs map[string]string `json:"refs,omitempty"`
	// Target is the day, YYYY-MM-DD, the objective aims to land by, and
	// Milestones the dated stops inside it that tasks name in their
	// milestone field. tafereel draws no timeline: export carries both for
	// a person's own view to draw.
	Target     string      `json:"target,omitempty"`
	Milestones []Milestone `json:"milestones,omitempty"`
	// Rank is where a person or planner puts this objective in the fleet's focus: next
	// offers rank 1's ready tasks before rank 2's, and every ranked
	// objective's before an unranked one's (0), after the agent's own
	// delegated and assigned work and ahead of task priority, which then
	// orders urgency inside an objective. Moving focus is one write.
	Rank int `json:"rank,omitempty"`
	// WIP is how many of its tasks may be claimed at once before next
	// stops offering more of them; 0 is no limit. It makes room for the
	// objectives ranked below this one. Work delegated to an agent, and a
	// claim by name, are not held back.
	WIP int `json:"wip,omitempty"`
	// Owner is the person who set the objective: the signer of its oldest
	// valid version, or the person whose personal agent signed it. A later
	// edit by anyone else leaves it. In a workspace two fleets share, next
	// offers an objective's unassigned tasks only to its owner's agents, and
	// its decisions go to its owner alone. Read from the versions, never
	// stored.
	Owner string `json:"-"`
	// Open is the owner's opt-in to collaboration: any fleet's next offers
	// its unassigned tasks, not only the owner's agents'. Off by default,
	// so fleets stay in their own lanes unless an owner invites help.
	Open bool `json:"open,omitempty"`
	// Repos are the repositories, as <owner>/<repo>, its tasks' evidence
	// may cite a commit in by name (commit:<owner>/<repo>@<sha>) when no
	// code checkout has them. A person lists them; none are by default.
	Repos []string `json:"repos,omitempty"`
	// Update is the newest status update: a health from Healths and a
	// short text for a person, written by a person or their own agent. Its
	// earlier updates are the objective's earlier versions.
	Update *Update `json:"update,omitempty"`
	// Unknown names the fields of this version that this build does not
	// know: a newer build wrote them. The version still counts, with what
	// this build knows of it, and this build refuses to edit it, which
	// would sign a version without them. It is never written.
	Unknown []string `json:"-"`
}

// Update is a status update on an objective. By and At are read from the
// oldest version in the run of versions that carry it unchanged, so an
// edit to another field keeps who wrote it and when; they are never
// written.
type Update struct {
	Health string `json:"health"`
	Text   string `json:"text"`
	By     string `json:"-"`
	At     int64  `json:"-"`
}

// Healths are the values an update's health takes, best first.
var Healths = []string{"on-track", "at-risk", "off-track"}

// UpdateMax caps an update's text, in bytes, as a task section.
const UpdateMax = 2025

// Milestone is a named, optionally dated stop inside an objective.
type Milestone struct {
	Name string `json:"name"`
	Date string `json:"date,omitempty"` // YYYY-MM-DD
}

// MaxMilestones caps an objective's milestones.
const MaxMilestones = 50

// objectiveFields are the json names Objective knows.
var objectiveFields = jsonFields(reflect.TypeFor[Objective]())

// jsonFields are the json names a struct type's fields are written under.
func jsonFields(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}

// unknownFields names the keys of body Objective does not know.
func unknownFields(body []byte) []string { return unknownKeys(body, objectiveFields) }

// unknownKeys names the top-level keys of body outside known, matched
// without case as encoding/json matches them.
func unknownKeys(body []byte, known map[string]bool) []string {
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return nil
	}
	var out []string
	for k := range raw {
		if !known[strings.ToLower(k)] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// MaxRefs is how many systems one objective may name.
const MaxRefs = 8

var refSystemRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ObjectiveRef is the objective ref names: its id, or failing that the one
// objective whose title contains ref's words as whole words in that order,
// ignoring case and spacing, with a hyphen or underscore read as a space.
// A ref that names none is refused with the closest titles by shared
// words, and one that names more than one with the candidates.
func ObjectiveRef(objs map[string]Objective, ref string) (string, error) {
	if _, ok := objs[ref]; ok || ref == "" {
		return ref, nil
	}
	want := titleKey(ref)
	var hits []string
	for id, o := range objs {
		if strings.Contains(titleKey(o.Title), want) {
			hits = append(hits, id)
		}
	}
	sort.Strings(hits)
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		msg := fmt.Sprintf("objective %s has not been written by a person, and no objective's title has those words", ref)
		if near := nearestObjectives(objs, want, 3); len(near) > 0 {
			msg += "; nearest: " + strings.Join(near, ", ")
		}
		return "", errors.New(msg)
	}
	return "", fmt.Errorf("objective %s matches the titles of %s; name one by id", ref, strings.Join(hits, ", "))
}

// titleKey is s lowercased, hyphens and underscores read as spaces, its
// words joined by single spaces and padded with one on each side.
func titleKey(s string) string {
	s = strings.NewReplacer("-", " ", "_", " ").Replace(strings.ToLower(s))
	return " " + strings.Join(strings.Fields(s), " ") + " "
}

// nearestObjectives is up to n objectives sharing the most words of want
// with their title, as "id (title)", most shared first, then by id.
func nearestObjectives(objs map[string]Objective, want string, n int) []string {
	words := strings.Fields(want)
	type near struct {
		id     string
		shared int
	}
	var ns []near
	for id, o := range objs {
		have := titleKey(o.Title)
		shared := 0
		for _, w := range words {
			if strings.Contains(have, " "+w+" ") {
				shared++
			}
		}
		if shared > 0 {
			ns = append(ns, near{id, shared})
		}
	}
	sort.Slice(ns, func(i, j int) bool {
		if ns[i].shared != ns[j].shared {
			return ns[i].shared > ns[j].shared
		}
		return ns[i].id < ns[j].id
	})
	var out []string
	for i := 0; i < len(ns) && i < n; i++ {
		out = append(out, fmt.Sprintf("%s (%s)", ns[i].id, objs[ns[i].id].Title))
	}
	return out
}

// Debits reports whether an event of this kind spends budget.
func Debits(kind string) bool { return kind == KindFile || kind == KindPatch }

// Validate is the check a version must pass to be written or read.
func (o Objective) Validate() error { return o.validate() }

func (o Objective) validate() error {
	if o.V != 1 {
		return fmt.Errorf("objective: version %d, want 1", o.V)
	}
	if strings.TrimSpace(o.Title) == "" {
		return fmt.Errorf("objective: needs a title")
	}
	if o.Budget < 0 {
		return fmt.Errorf("objective: budget %d is negative", o.Budget)
	}
	if o.Rank < 0 {
		return fmt.Errorf("objective: rank %d is negative; 0 is unranked", o.Rank)
	}
	if o.WIP < 0 {
		return fmt.Errorf("objective: wip %d is negative; 0 is no limit", o.WIP)
	}
	if o.Target != "" && !isDay(o.Target) {
		return fmt.Errorf("objective: target %q is not a date, YYYY-MM-DD", o.Target)
	}
	if len(o.Milestones) > MaxMilestones {
		return fmt.Errorf("objective: %d milestones, at most %d", len(o.Milestones), MaxMilestones)
	}
	named := map[string]bool{}
	for _, m := range o.Milestones {
		n := strings.ToLower(strings.TrimSpace(m.Name))
		switch {
		case n == "" || len(m.Name) > 200 || m.Name != strings.TrimSpace(m.Name):
			return fmt.Errorf("objective: milestone %q: a name of 1 to 200 bytes, no space at either end", m.Name)
		case named[n]:
			return fmt.Errorf("objective: milestone %q is named twice", m.Name)
		case m.Date != "" && !isDay(m.Date):
			return fmt.Errorf("objective: milestone %q: date %q is not YYYY-MM-DD", m.Name, m.Date)
		}
		named[n] = true
	}
	if u := o.Update; u != nil {
		if !slices.Contains(Healths, u.Health) {
			return fmt.Errorf("objective: update health %q, want one of %s", u.Health, strings.Join(Healths, ", "))
		}
		if strings.TrimSpace(u.Text) == "" || len(u.Text) > UpdateMax {
			return fmt.Errorf("objective: update text of 1 to %d bytes, got %d", UpdateMax, len(strings.TrimSpace(u.Text)))
		}
	}
	if len(o.Repos) > MaxRepos {
		return fmt.Errorf("objective: %d repos, at most %d", len(o.Repos), MaxRepos)
	}
	for i, r := range o.Repos {
		if why := checkRepoName(r); why != "" {
			return fmt.Errorf("objective: %s", why)
		}
		if listed(o.Repos[:i], r) {
			return fmt.Errorf("objective: repository %s is listed twice", r)
		}
	}
	if len(o.Refs) > MaxRefs {
		return fmt.Errorf("objective: %d refs, at most %d", len(o.Refs), MaxRefs)
	}
	for sys, id := range o.Refs {
		if !refSystemRe.MatchString(sys) {
			return fmt.Errorf("objective: ref system %q: lowercase letters, digits and dashes, starting with a letter", sys)
		}
		if id == "" || len(id) > 200 || strings.ContainsAny(id, " \t\r\n") {
			return fmt.Errorf("objective: ref %s=%q: an id of 1 to 200 bytes with no spaces", sys, id)
		}
	}
	return nil
}

// personKey is the key a person signs with. Under a policy that is the
// people table; under bare Keys (tests, single-fleet use) every key counts.
func personKey(a Auth, id string) (ed25519.PublicKey, bool) {
	switch p := a.(type) {
	case *Policy:
		s, ok := p.Doc.People[id]
		if !ok {
			return nil, false
		}
		k, err := sshsig.ParseAuthorizedKey(s)
		return k, err == nil
	case Keys:
		return p.Key(id)
	}
	return nil, false
}

// objectiveKey is the key that may sign objectives as id at time at: a
// person's own, or a personal agent's (DESIGN.md "Participating from a
// personal agent"), whose delegation is current. Its versions read "<agent>@<person>", which is the via line. A
// planner's versions are checked apart, by plannerVersion.
func objectiveKey(a Auth, id string, at int64) (ed25519.PublicKey, bool) {
	if k, ok := personKey(a, id); ok {
		return k, true
	}
	p, ok := a.(*Policy)
	if !ok {
		return nil, false
	}
	d, ok := p.Doc.Agents[id]
	if _, keyed := p.Doc.People[Principal(id)]; !keyed { // an invited member's agent files, never sets objectives
		return nil, false
	}
	if !ok || !d.Personal || d.Limited || d.Expires != 0 && at > d.Expires || d.RetiredAt != 0 && at > d.RetiredAt {
		return nil, false
	}
	// Its person is in the policy: validation refuses an agent whose person
	// is not, so a person who leaves takes their personal agents with them.
	return p.Key(id)
}

// WriteObjective appends a version of objective id, signed by a person, a
// person's personal agent or a planner. A planner leaves the budget as it
// stands: what the fleet may spend is a person's call. Other task agents
// cannot write objectives.
func (r Repo) WriteObjective(person Signer, id string, o Objective, a Auth, now int64) (string, error) {
	return r.WriteObjectiveFrom(person, id, o, a, now, "", nil)
}

// fromTrailer marks, in a version's signed message, the system a sync
// copied fields from and which fields: "Tafereel-From: linear target".
const fromTrailer = "Tafereel-From: "

// WriteObjectiveFrom is WriteObjective for a sync: from names the system
// and fields the json names of the fields it set from that system, signed
// in the message, so the sync can later tell each value it set from a
// person's edit. The version's other fields are whatever stood.
func (r Repo) WriteObjectiveFrom(person Signer, id string, o Objective, a Auth, now int64, from string, fields []string) (string, error) {
	if !idRe.MatchString(id) {
		return "", fmt.Errorf("objective: id %q invalid", id)
	}
	if err := o.validate(); err != nil {
		return "", err
	}
	if now == 0 {
		now = time.Now().Unix()
	}
	k, ok := objectiveKey(a, person.Agent, now)
	planner := false
	if !ok && a.Can(person.Agent, RolePlanner, now) {
		k, ok = a.Key(person.Agent)
		planner = true
	}
	if !ok || !k.Equal(person.Key.Public()) {
		return "", fmt.Errorf("objective: %s is not a person in the policy, a person's personal agent or a planner; only they write objectives", person.Agent)
	}
	if why := OutOfScope(a, person.Agent, nil, Event{Objective: id}); why != "" {
		return "", fmt.Errorf("objective: %s", why)
	}
	ref := ObjectivePrefix + id
	parent := r.resolve(ref)
	owner := ""
	if parent != "" {
		cur, err := r.objectivesAt(map[string]string{ref: parent}, a)
		if err != nil {
			return "", err
		}
		owner = cur[id].Owner
		if u := cur[id].Unknown; len(u) > 0 {
			return "", fmt.Errorf("objective %s carries fields this build does not know (%s); upgrade tafereel before editing it, or the edit would drop them", id, strings.Join(u, ", "))
		}
	}
	body, _ := json.Marshal(o)
	if planner {
		// A planner sets its own person's objectives the way a project lead
		// does in a tracker, but leaves budget and repos where they stood;
		// on another person's objective it posts a status update and no
		// more. Readers hold its version to the same rule (versionsOf).
		var cur []byte
		if parent != "" {
			b, err := r.git("", "cat-file", "blob", parent+":objective.json")
			if err != nil {
				return "", err
			}
			cur = []byte(b)
		}
		if !plannerMay(owner, person.Agent, cur, body) {
			if cur != nil && owner != PersonOf(person.Agent) {
				return "", fmt.Errorf("objective: %s is a planner and %s is %s's: it may post a status update there and change nothing else", person.Agent, id, owner)
			}
			return "", fmt.Errorf("objective: %s is a planner: it may set everything on its person's objectives but budget and repos, which only a person sets", person.Agent)
		}
	}
	blob, err := r.git(string(body), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	if err != nil {
		return "", err
	}
	if now == 0 {
		now = time.Now().Unix()
	}
	msg := "tafereel objective " + id + "\n"
	if from != "" && len(fields) > 0 {
		msg += "\n" + fromTrailer + from + " " + strings.Join(fields, " ") + "\n"
	}
	oid, err := r.signedCommit(person, strings.TrimSpace(tree), parent, msg, now)
	if err != nil {
		return "", err
	}
	old := parent
	if old == "" {
		old = zeroOID
	}
	if err := r.transact("update " + ref + " " + oid + " " + old); err != nil {
		return "", fmt.Errorf("objective %s moved while writing: %w", id, err)
	}
	return oid, nil
}

// Objectives returns each objective's newest version signed by a person in
// the current policy. A version signed by anyone else is skipped, so an
// agent that pushes onto an objective's ref changes nothing; and authority is
// judged against the current policy, so removing a person stops their
// versions counting.
func (r Repo) Objectives(a Auth) (map[string]Objective, error) {
	tips, _, err := r.Tips(ObjectivePrefix)
	if err != nil {
		return nil, err
	}
	return r.objectivesAt(tips, a)
}

// objectivesAt is Objectives over tips already read; refs outside
// ObjectivePrefix are ignored.
func (r Repo) objectivesAt(tips map[string]string, a Auth) (map[string]Objective, error) {
	out := map[string]Objective{}
	refs := make([]string, 0, len(tips))
	for ref := range tips {
		if strings.HasPrefix(ref, ObjectivePrefix) {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	for _, ref := range refs {
		list, err := r.git("", "rev-list", "--first-parent", tips[ref])
		if err != nil {
			return nil, err
		}
		oids := strings.Fields(list)
		specs := make([]string, 0, 2*len(oids))
		for _, o := range oids {
			specs = append(specs, o, o+":objective.json")
		}
		objs, err := r.readObjects(specs)
		if err != nil {
			return nil, err
		}
		id := strings.TrimPrefix(ref, ObjectivePrefix)
		vs := versionsOf(id, objs, a)
		if len(vs) == 0 {
			continue
		}
		// The newest valid version is current; the oldest names the owner.
		o := vs[len(vs)-1].o
		o.Owner = PersonOf(vs[0].signer)
		// The update's author and time are those of the oldest version in
		// the run that carries it unchanged.
		if o.Update != nil {
			u := *o.Update
			for j := len(vs) - 1; j >= 0; j-- {
				v := vs[j].o.Update
				if v == nil || v.Health != u.Health || v.Text != u.Text {
					break
				}
				u.By, u.At = vs[j].signer, vs[j].at
			}
			o.Update = &u
		}
		out[id] = o
	}
	return out, nil
}

// ObjectiveFrom is, field by field, what a sync from the named system last
// set on objective id: for each field, its value in the newest valid version
// whose trailer names it (WriteObjectiveFrom). set holds the json names of
// the fields found.
func (r Repo) ObjectiveFrom(id, from string, a Auth) (last Objective, set map[string]bool, err error) {
	set = map[string]bool{}
	ref := ObjectivePrefix + id
	tip := r.resolve(ref)
	if tip == "" {
		return Objective{}, set, nil
	}
	list, err := r.git("", "rev-list", "--first-parent", tip)
	if err != nil {
		return Objective{}, set, err
	}
	oids := strings.Fields(list)
	specs := make([]string, 0, 2*len(oids))
	for _, o := range oids {
		specs = append(specs, o, o+":objective.json")
	}
	objs, err := r.readObjects(specs)
	if err != nil {
		return Objective{}, set, err
	}
	for i := 0; i+1 < len(objs); i += 2 {
		fields := trailerFields(objs[i].body, from)
		if len(fields) == 0 {
			continue
		}
		o, ok := checkObjective(id, objs[i], objs[i+1], a)
		if !ok {
			continue
		}
		for _, f := range fields {
			if set[f] {
				continue
			}
			set[f] = true
			switch f {
			case "target":
				last.Target = o.Target
			case "milestones":
				last.Milestones = o.Milestones
			}
		}
	}
	return last, set, nil
}

// trailerFields are the fields a version's signed message says the named
// system set ("Tafereel-From: linear target milestones").
func trailerFields(commit []byte, from string) []string {
	payload, _, _, _ := sshsig.SplitCommit(commit)
	for _, line := range strings.Split(string(payload), "\n") {
		if rest, ok := strings.CutPrefix(line, fromTrailer+from+" "); ok {
			return strings.Fields(rest)
		}
	}
	return nil
}

// version is one valid version of an objective, with who signed it when.
type version struct {
	o      Objective
	signer string
	at     int64
	blob   []byte
}

// versionsOf is objective id's valid versions, oldest first, from objs as
// rev-list reads them (newest first, commit then blob). A person's or
// their personal agent's version is valid on its own; a planner's only
// when plannerMay allows it against the valid version before it, so a
// planner sets its person's objectives but never moves spend or repos.
func versionsOf(id string, objs []object, a Auth) []version {
	var vs []version
	for i := len(objs) - 2; i >= 0; i -= 2 {
		if o, ok := checkObjective(id, objs[i], objs[i+1], a); ok {
			_, _, committer, _ := sshsig.SplitCommit(objs[i].body)
			signer, at := parseIdent(committer)
			vs = append(vs, version{o, signer, at, objs[i+1].body})
			continue
		}
		var prev []byte
		owner := ""
		if len(vs) > 0 {
			prev, owner = vs[len(vs)-1].blob, PersonOf(vs[0].signer)
		}
		if o, signer, at, ok := plannerVersion(id, objs[i], objs[i+1], a, owner, prev); ok {
			vs = append(vs, version{o, signer, at, objs[i+1].body})
		}
	}
	return vs
}

// plannerVersion checks a version signed by a planner against prev, the
// valid version before it, and owner, the objective's owner.
func plannerVersion(id string, c, blob object, a Auth, owner string, prev []byte) (Objective, string, int64, bool) {
	payload, sig, committer, _ := sshsig.SplitCommit(c.body)
	signer, at := parseIdent(committer)
	if !a.Can(signer, RolePlanner, at) || OutOfScope(a, signer, nil, Event{Objective: id}) != "" {
		return Objective{}, "", 0, false
	}
	want, ok := a.Key(signer)
	key, err := sshsig.Verify(sig, "git", payload)
	if !ok || err != nil || !want.Equal(key) {
		return Objective{}, "", 0, false
	}
	var o Objective
	if json.Unmarshal(blob.body, &o) != nil || o.validate() != nil || !plannerMay(owner, signer, prev, blob.body) {
		return Objective{}, "", 0, false
	}
	o.Unknown = unknownFields(blob.body)
	return o, signer, at, true
}

// plannerMay says planner may write next over prev on an objective owner
// owns. A new objective (prev nil) and its own person's objectives take
// any edit that leaves budget and repos as they stood, none on a new one:
// spend, and the repositories whose commits may prove work done, are a
// person's to set. Another person's objective takes a
// status update and nothing else.
func plannerMay(owner, planner string, prev, next []byte) bool {
	if prev != nil && owner != PersonOf(planner) {
		return onlyUpdateDiffers(prev, next)
	}
	type held struct {
		Budget int      `json:"budget"`
		Repos  []string `json:"repos"`
	}
	var n, p held
	if json.Unmarshal(next, &n) != nil || prev != nil && json.Unmarshal(prev, &p) != nil {
		return false
	}
	return n.Budget == p.Budget && slices.Equal(n.Repos, p.Repos)
}

// onlyUpdateDiffers says two version bodies are equal but for "update",
// fields this build does not know included.
func onlyUpdateDiffers(a, b []byte) bool {
	strip := func(body []byte) string {
		var m map[string]json.RawMessage
		if json.Unmarshal(body, &m) != nil {
			return "\x00"
		}
		delete(m, "update")
		out, _ := json.Marshal(m)
		return string(out)
	}
	return strip(a) == strip(b)
}

func checkObjective(id string, c, blob object, a Auth) (Objective, bool) {
	payload, sig, committer, _ := sshsig.SplitCommit(c.body)
	signer, at := parseIdent(committer)
	if OutOfScope(a, signer, nil, Event{Objective: id}) != "" {
		return Objective{}, false
	}
	key, err := sshsig.Verify(sig, "git", payload)
	if err != nil {
		return Objective{}, false
	}
	want, ok := objectiveKey(a, signer, at)
	if !ok || !want.Equal(key) {
		return Objective{}, false
	}
	var o Objective
	if json.Unmarshal(blob.body, &o) != nil || o.validate() != nil {
		return Objective{}, false
	}
	o.Unknown = unknownFields(blob.body)
	return o, true
}

// Decision is something the fold raises for a person to answer.
type Decision struct {
	Objective string `json:"objective"`
	Owner     string `json:"owner,omitempty"` // the objective's owner, who alone is asked
	Kind      string `json:"kind"`            // "budget"
	Why       string `json:"why"`
}

// Spend is an objective's debits counted by the fold.
type Spend struct {
	Spent  int `json:"spent"`
	Budget int `json:"budget"`
	Over   int `json:"over,omitempty"` // debiting events refused for budget
}

// CheckBudget refuses a debiting write that the fold would drop for budget,
// before anything is written. A filing is charged to the objective it names;
// any other event to its task's.
func CheckBudget(st *State, e Event) error {
	if !Debits(e.Kind) || st == nil {
		return nil
	}
	objective := e.Objective
	if t := st.Tasks[e.Task]; t != nil && e.Kind != KindFile {
		objective = t.Objective
	}
	sp, ok := st.Spend[objective]
	if objective == "" || !ok || sp.Budget == 0 || sp.Spent < sp.Budget {
		return nil
	}
	return fmt.Errorf("%w: objective %s has spent %d of %d; a person must raise it", ErrOverBudget, objective, sp.Spent, sp.Budget)
}

// ErrOverBudget: a write would spend past its objective's budget.
var ErrOverBudget = fmt.Errorf("over budget")

// isDay reports whether s is a calendar date written YYYY-MM-DD.
func isDay(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}
