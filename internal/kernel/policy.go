package kernel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// Roles an agent can hold. Each is a scope a person delegates; no agent can
// grant one, to itself or to anyone.
const (
	RolePlanner    = "planner"
	RoleWorker     = "worker"
	RoleVerifier   = "verifier"
	RoleJudge      = "judge"
	RoleGardener   = "gardener"
	RoleReconciler = "reconciler"
	RoleAuditor    = "auditor"
	// RoleDirectory writes the workspace directory (directory.go): who a
	// comment may mention, synced from where people already are. It lets an
	// agent name people, never act for them.
	RoleDirectory = "directory"
)

var knownRoles = map[string]bool{RolePlanner: true, RoleWorker: true, RoleVerifier: true, RoleJudge: true,
	RoleGardener: true, RoleReconciler: true, RoleAuditor: true, RoleDirectory: true}

// RolePersonal admits a person's personal agent, which acts at its person's
// level: it steers the work (files, closes, sets statuses and fields) but
// never does or certifies it (claims, patches, verifies). It is held by a
// personal delegation, never granted as a role.
const RolePersonal = "personal"

// RoleAnyPersonal admits any personal agent, a limited one included (the
// remote connector's, or an invited member's, whose person holds no key).
// It files tasks and, with every agent, asks, answers and comments; the
// rest of a person's level (closing, statuses, fields, redacting, holding,
// objectives) takes RolePersonal: an agent that is not limited, whose
// person holds a key. It is never granted as a role.
const RoleAnyPersonal = "any-personal"

// AnyAgent, in RolesFor, admits every current agent in the policy, personal
// agents included: asking and answering a question is how a person and
// their fleet talk, so it needs no task role. It cannot be granted.
const AnyAgent = "*"

// RolesFor says which roles may write each event kind. Holding any one is
// enough.
var RolesFor = map[string][]string{
	KindFile:     {RolePlanner, RoleWorker, RoleAnyPersonal},
	KindPatch:    {RolePlanner, RoleWorker},
	KindEvidence: {RoleWorker, RoleVerifier, RoleAuditor},
	KindHandoff:  {RoleWorker},
	KindResolve:  {RoleJudge},
	KindClose:    {RolePlanner, RoleGardener, RolePersonal},
	KindRetarget: {RolePlanner},
	KindFields:   {RolePlanner, RoleWorker, RoleGardener, RolePersonal},
	KindStatus:   {RolePlanner, RoleWorker, RoleVerifier, RoleGardener, RolePersonal},
	KindAsk:      {AnyAgent},
	KindAnswer:   {AnyAgent},
	KindComment:  {AnyAgent},
	KindRedact:   {RolePersonal},
	KindHold:     {RolePersonal},
	KindUnhold:   {RolePersonal},
	KindReopen:   {RoleVerifier, RoleAuditor, RolePlanner},
	KindUnclose:  {RolePlanner, RoleGardener, RolePersonal},
}

// PolicyRef holds the policy: a chain of versions, each signed by a person.
const PolicyRef = "refs/tafereel/policy"

// Delegation is one agent's act-claim: the person it acts for (the part of
// its id after '@'), its key, the roles delegated to it, and when the
// delegation lapses or the agent was retired.
type Delegation struct {
	Key       string   `json:"key"` // "ssh-ed25519 AAAA..."
	Roles     []string `json:"roles"`
	Expires   int64    `json:"expires,omitempty"`    // unix; 0 = none
	RetiredAt int64    `json:"retired_at,omitempty"` // events after this do not count
	// RetiredUpto is the agent's lane tips when it was retired: its events
	// after them in its lanes do not count, whatever date they carry.
	RetiredUpto []string `json:"retired_upto,omitempty"`
	// Personal marks a person's own agent (a chat on a phone): it acts at
	// the person's level and no lower, so it holds no task role and cannot
	// claim, patch or verify. The policy refuses a personal delegation that
	// lists any role.
	Personal bool `json:"personal,omitempty"`
	// Limited keeps a personal agent to filing, asking, answering and
	// commenting, whoever its person is: a key held off the person's own
	// machine, such as the remote connector's, must not carry their whole
	// level, so a stolen host cannot close, redact, hold or set objectives.
	// An invited member's personal agent must be limited.
	Limited bool `json:"limited,omitempty"`
	// Aliases are how other trackers name the agent (AliasOf), so an
	// import can find it.
	Aliases []string `json:"aliases,omitempty"`
	// Objectives, when set, are the only objectives the agent acts on: its
	// events on a task under any other objective do not count (OutOfScope).
	// Empty means every objective.
	Objectives []string `json:"objectives,omitempty"`
	// MaxPriority, when set, is the highest priority the agent may ready
	// or reprioritize a task at: the gate refuses above it, and a ready
	// marker it signs above it reads as MaxPriority (leaseFrom), so a
	// client that skips the gate gains nothing. Someone else, a person or
	// an uncapped planner, raises the task higher.
	MaxPriority *int `json:"max_priority,omitempty"`
	// ReadiesPerDay, when above 0, is how many tasks the agent may ready in
	// one UTC day; the gate refuses past it.
	ReadiesPerDay int `json:"readies_per_day,omitempty"`
}

// Member is someone the workspace knows by name: a task can be assigned to
// them and a view can show them. A member signs nothing and needs no key;
// a member who starts using tafereel is also added to People with one, under
// the same id, and keeps everything assigned to them.
type Member struct {
	Name string `json:"name"`
	// Aliases are how other trackers name the member, hashed (AliasOf), so
	// an import can find them without the policy holding an email.
	Aliases []string `json:"aliases,omitempty"`
}

// PolicyDoc is one version of the policy.
type PolicyDoc struct {
	V      int               `json:"v"`
	People map[string]string `json:"people"` // person id -> key
	// Retired are people removed from the policy, by id, with the key they
	// had: the id comes back only with that key, so nobody removes a person
	// and re-adds the id with a key of their own.
	Retired map[string]string     `json:"retired,omitempty"`
	Agents  map[string]Delegation `json:"agents"` // "<agent>@<person>" -> delegation
	// Members are who a task can be assigned to without signing anything:
	// coworkers who never use tafereel, people invited but not yet joined.
	Members map[string]Member `json:"members,omitempty"`
	// IndependentVerify, when set, lets only a verifier that never held a
	// task mark it Done. Unset, the agent that did the work may mark it
	// Done itself, on the same complete and cited Done-when.
	IndependentVerify bool `json:"independent_verify,omitempty"`
	// IndependentKept are the Done markers that independent verification
	// would stop counting, recorded by the version that turned it on: they
	// were marked under the rule then in force and keep counting. A place,
	// never a date, so a marker signed later and dated back does not join
	// them. Turning it off clears the list.
	IndependentKept []string `json:"independent_kept,omitempty"`
	// Statuses name the workspace's workflow, each mapped onto a stage of
	// tafereel's lifecycle; empty is DefaultStatuses.
	Statuses []StatusDef `json:"statuses,omitempty"`
}

// Independent reports whether a workspace requires independent
// verification. Without a policy (Keys) it does not.
func Independent(a Auth) bool {
	p, ok := a.(*Policy)
	return ok && p.Doc.IndependentVerify
}

var (
	personRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	agentRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}@[a-z0-9][a-z0-9-]{0,31}$`)
)

// ValidPerson reports whether id is a person id a policy accepts.
func ValidPerson(id string) bool { return personRe.MatchString(id) }

// ValidAgent reports whether id is an agent id, <agent>@<person>, a policy accepts.
func ValidAgent(id string) bool { return agentRe.MatchString(id) }

// Principal is the person an agent id acts for.
// PersonOf is the person id answers for: itself for a person, the person
// after the @ for an agent.
func PersonOf(id string) string {
	if p := Principal(id); p != "" {
		return p
	}
	return id
}

func Principal(agent string) string {
	_, p, _ := strings.Cut(agent, "@")
	return p
}

func (d PolicyDoc) validate() error {
	if d.V != 1 {
		return fmt.Errorf("policy: version %d, want 1", d.V)
	}
	for p, k := range d.People {
		if !personRe.MatchString(p) {
			return fmt.Errorf("policy: person id %q invalid", p)
		}
		if _, err := sshsig.ParseAuthorizedKey(k); err != nil {
			return fmt.Errorf("policy: %s: %w", p, err)
		}
	}
	if err := validateStatuses(d.Statuses); err != nil {
		return err
	}
	if err := d.validateMembers(); err != nil {
		return err
	}
	for a, del := range d.Agents {
		if !agentRe.MatchString(a) {
			return fmt.Errorf("policy: agent id %q is not <agent>@<person>", a)
		}
		// A task agent answers to a person who holds a key. A personal agent
		// may act for an invited member too: the remote connector writes for
		// people who never run keygen (DESIGN.md "Signing through the
		// connector").
		_, person := d.People[Principal(a)]
		_, member := d.Members[Principal(a)]
		if del.Limited && !del.Personal {
			return fmt.Errorf("policy: %s is limited, which only a personal agent can be", a)
		}
		if !person && !(del.Personal && del.Limited && member) {
			return fmt.Errorf("policy: %s acts for %q, who is not a person in this policy", a, Principal(a))
		}
		if _, err := sshsig.ParseAuthorizedKey(del.Key); err != nil {
			return fmt.Errorf("policy: %s: %w", a, err)
		}
		if del.Personal && len(del.Roles) > 0 {
			return fmt.Errorf("policy: %s is a personal agent and cannot hold task roles %v: it acts at its person's level, not a worker's", a, del.Roles)
		}
		for _, r := range del.Roles {
			if !knownRoles[r] {
				return fmt.Errorf("policy: %s: unknown role %q", a, r)
			}
		}
	}
	return nil
}

// Auth answers the two questions every read asks: which key may sign as an
// agent, and whether that agent may act in a role at a time. Keys answers the
// first and allows everything for the second (tests, single-fleet use);
// Policy answers both.
type Auth interface {
	Key(agent string) (ed25519.PublicKey, bool)
	Can(agent, role string, at int64) bool
}

func (k Keys) Key(agent string) (ed25519.PublicKey, bool) { p, ok := k[agent]; return p, ok }
func (k Keys) Can(agent, role string, at int64) bool      { _, ok := k[agent]; return ok }

// Policy is the current, verified policy.
type Policy struct {
	Doc     PolicyDoc
	OID     string // tip version
	keys    map[string]ed25519.PublicKey
	History []string // version oids, oldest first
	Signers []string // the person who signed each version in History
}

func (p *Policy) Key(agent string) (ed25519.PublicKey, bool) { k, ok := p.keys[agent]; return k, ok }

// Can reports whether agent holds role under the current policy at time at.
// Authority is always judged against the current policy, never the one in
// force when something was signed: revoking a role stops every later read
// from counting it.
func (p *Policy) Can(agent, role string, at int64) bool {
	d, ok := p.Doc.Agents[agent]
	if !ok {
		return false
	}
	if d.Expires != 0 && at > d.Expires {
		return false
	}
	if d.RetiredAt != 0 && at > d.RetiredAt {
		return false
	}
	if role == AnyAgent {
		return true
	}
	if role == RoleAnyPersonal {
		return d.Personal
	}
	if role == RolePersonal {
		_, keyed := p.Doc.People[Principal(agent)]
		return d.Personal && keyed && !d.Limited
	}
	for _, r := range d.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// Retired reports that agent's delegation was retired: what it signed
// before still counts, and it may write nothing new.
func Retired(a Auth, agent string) bool {
	p, ok := a.(*Policy)
	if !ok {
		return false
	}
	d, ok := p.Doc.Agents[agent]
	return ok && d.RetiredAt != 0
}

// HoldsKey refuses a signer whose key is not the one a holds for its agent.
// Every write asks it before moving a ref: readers drop an event signed with
// another key, and a lease marker signed with one stops them reading the
// task at all. An agent a does not know is left to the role checks.
func HoldsKey(a Auth, s Signer) error {
	if a == nil {
		return nil
	}
	if k, ok := a.Key(s.Agent); ok && !k.Equal(s.Key.Public()) {
		return fmt.Errorf("%w: %s signs with a key other than the one this workspace granted it, so nothing was written", ErrOtherKey, s.Agent)
	}
	return nil
}

func (p *Policy) index() error {
	p.keys = map[string]ed25519.PublicKey{}
	for a, d := range p.Doc.Agents {
		k, err := sshsig.ParseAuthorizedKey(d.Key)
		if err != nil {
			return err
		}
		p.keys[a] = k
	}
	return nil
}

// WritePolicy appends a new policy version signed by a person. It is checked
// with the same rules a reader applies, so a version no reader would accept
// is never written.
func (r Repo) WritePolicy(person Signer, doc PolicyDoc, roots []ed25519.PublicKey, now int64) (string, error) {
	if err := doc.validate(); err != nil {
		return "", err
	}
	parent := r.resolve(PolicyRef)
	var prev *PolicyDoc
	var cur *Policy
	if parent != "" {
		c, err := r.LoadPolicy(roots)
		if err != nil {
			return "", fmt.Errorf("current policy does not verify: %w", err)
		}
		cur, prev = c, &c.Doc
	}
	doc = retire(prev, doc)
	switch {
	case !doc.IndependentVerify:
		doc.IndependentKept = nil
	case prev != nil && !prev.IndependentVerify:
		kept, err := r.selfMarked(cur)
		if err != nil {
			return "", fmt.Errorf("reading the Dones independent verification would stop counting: %w", err)
		}
		doc.IndependentKept = kept
	}
	if err := checkTransition(prev, doc, person.Agent, person.Key.Public().(ed25519.PublicKey), roots); err != nil {
		return "", err
	}
	body, _ := json.Marshal(doc)
	blob, err := r.git(string(body), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tpolicy.json\n", "mktree")
	if err != nil {
		return "", err
	}
	if now == 0 {
		now = time.Now().Unix()
	}
	oid, err := r.signedCommit(person, strings.TrimSpace(tree), parent, "tafereel policy\n", now)
	if err != nil {
		return "", err
	}
	old := parent
	if old == "" {
		old = zeroOID
	}
	if err := r.transact("update " + PolicyRef + " " + oid + " " + old); err != nil {
		return "", fmt.Errorf("policy moved while writing: %w", err)
	}
	return oid, nil
}

// retire carries the retired people forward and adds everyone the new
// version removes, so a writer never lists them by hand; one who comes back
// with their key leaves the list.
func retire(prev *PolicyDoc, doc PolicyDoc) PolicyDoc {
	if prev == nil {
		return doc
	}
	r := map[string]string{}
	for p, k := range doc.Retired {
		r[p] = k
	}
	for p, k := range prev.Retired {
		r[p] = k
	}
	for p, k := range prev.People {
		if _, ok := doc.People[p]; !ok {
			r[p] = k
		}
	}
	for p, k := range doc.People {
		if r[p] == k {
			delete(r, p)
		}
	}
	doc.Retired = r
	if len(r) == 0 {
		doc.Retired = nil
	}
	return doc
}

// checkTransition is the rule for one policy version following another:
// it is signed by a person of the previous version (for the first version, a
// person whose key is a pinned root), and every agent it adds, changes or
// removes acts for the person who signed it. Only a person mints their own
// agents, so no agent can mint a verifier for itself.
func checkTransition(prev *PolicyDoc, next PolicyDoc, signer string, key ed25519.PublicKey, roots []ed25519.PublicKey) error {
	var authority map[string]string
	if prev == nil {
		authority = next.People
		rooted := false
		for _, r := range roots {
			if r.Equal(key) {
				rooted = true
			}
		}
		if !rooted {
			return fmt.Errorf("policy: first version must be signed by a pinned root key")
		}
	} else {
		authority = prev.People
	}
	want, ok := authority[signer]
	if !ok {
		return fmt.Errorf("policy: %q is not a person in the policy it amends", signer)
	}
	pk, _ := sshsig.ParseAuthorizedKey(want)
	if !pk.Equal(key) {
		return fmt.Errorf("policy: signed by a key that is not %q's", signer)
	}
	// Any person may add or remove people, but only a person changes their
	// own key: a new key for someone else would let its holder grant that
	// person's agents. A removed person stays retired with their key, and
	// returns only with it.
	if prev != nil {
		for p, k := range next.People {
			if was, ok := prev.People[p]; ok && was != k && p != signer {
				return fmt.Errorf("policy: only %q can change %q's key, not %q", p, p, signer)
			}
			if was, ok := prev.Retired[p]; ok && was != k {
				return fmt.Errorf("policy: %q was removed and returns only with the key they had", p)
			}
		}
		for p, k := range prev.People {
			if _, ok := next.People[p]; !ok && next.Retired[p] != k {
				return fmt.Errorf("policy: %q is removed without being retired with their key", p)
			}
		}
		for p, k := range prev.Retired {
			if next.Retired[p] != k && next.People[p] != k {
				return fmt.Errorf("policy: retired %q was dropped or rekeyed", p)
			}
		}
	}
	old := map[string]Delegation{}
	if prev != nil {
		old = prev.Agents
	}
	ids := map[string]bool{}
	for a := range old {
		ids[a] = true
	}
	for a := range next.Agents {
		ids[a] = true
	}
	for a := range ids {
		o, inOld := old[a]
		n, inNew := next.Agents[a]
		if inOld && inNew && sameDelegation(o, n) {
			continue
		}
		// An invited member holds no key to sign with, so any person may
		// grant or retire their personal agent (the connector's); every
		// other agent is its own person's to change.
		_, keyed := next.People[Principal(a)]
		if prev != nil {
			if _, was := prev.People[Principal(a)]; was {
				keyed = true
			}
		}
		if Principal(a) != signer && keyed {
			return fmt.Errorf("policy: %s acts for %q; only %q can change it, not %q", a, Principal(a), Principal(a), signer)
		}
	}
	return nil
}

func sameDelegation(a, b Delegation) bool {
	return a.Key == b.Key && a.Expires == b.Expires && a.RetiredAt == b.RetiredAt && slices.Equal(a.RetiredUpto, b.RetiredUpto) && a.Personal == b.Personal && a.Limited == b.Limited &&
		sortedJoin(a.Roles) == sortedJoin(b.Roles) && sortedJoin(a.Objectives) == sortedJoin(b.Objectives) &&
		capOf(a.MaxPriority) == capOf(b.MaxPriority) && a.ReadiesPerDay == b.ReadiesPerDay
}

func capOf(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

// ReadyLimits gives agent's caps on readying: the highest priority it may
// ready at (ok false when uncapped) and its readies per UTC day (0: none).
func ReadyLimits(a Auth, agent string) (maxPriority int, ok bool, perDay int) {
	p, isPolicy := a.(*Policy)
	if !isPolicy {
		return 0, false, 0
	}
	d := p.Doc.Agents[agent]
	if d.MaxPriority != nil {
		return *d.MaxPriority, true, d.ReadiesPerDay
	}
	return 0, false, d.ReadiesPerDay
}

func sortedJoin(l []string) string {
	c := append([]string(nil), l...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

// Scoped reports whether agent's delegation is limited to some objectives.
func Scoped(a Auth, agent string) bool {
	p, ok := a.(*Policy)
	return ok && len(p.Doc.Agents[agent].Objectives) > 0
}

// OutOfScope says why agent's event e on task t (nil for a new filing) does
// not count because the agent's delegation is limited to other objectives,
// or "" when it is in scope. The objectives checked are the task's and the
// one the event names (a filing's or a retarget's), so a scoped agent can
// neither act on another objective's task nor move a task into or out of
// its own. The fold and the gate share it.
func OutOfScope(a Auth, agent string, t *Task, e Event) string {
	p, ok := a.(*Policy)
	if !ok {
		return ""
	}
	only := p.Doc.Agents[agent].Objectives
	if len(only) == 0 {
		return ""
	}
	var touched []string
	if t != nil {
		touched = append(touched, t.Objective)
	}
	// A filing or retarget names where the task lands, none included: a
	// scoped agent may not leave a task under no objective.
	if (e.Kind == KindFile || e.Kind == KindRetarget || e.Objective != "") && (t == nil || e.Objective != t.Objective) {
		touched = append(touched, e.Objective)
	}
	for _, o := range touched {
		if !slices.Contains(only, o) {
			if o == "" {
				o = "no objective"
			}
			return fmt.Sprintf("out of scope: %s acts only on %s, and this touches %s", agent, strings.Join(only, ", "), o)
		}
	}
	return ""
}

// LoadPolicy verifies the whole policy chain from its first version, against
// the pinned root keys, and returns the newest version. A version that fails
// stops the read: nothing after a broken link is trusted.
func (r Repo) LoadPolicy(roots []ed25519.PublicKey) (*Policy, error) {
	tip := r.resolve(PolicyRef)
	if tip == "" {
		return nil, fmt.Errorf("no policy at %s", PolicyRef)
	}
	list, err := r.git("", "rev-list", "--reverse", "--first-parent", tip)
	if err != nil {
		return nil, err
	}
	oids := strings.Fields(list)
	specs := make([]string, 0, 2*len(oids))
	for _, o := range oids {
		specs = append(specs, o, o+":policy.json")
	}
	objs, err := r.readObjects(specs)
	if err != nil {
		return nil, err
	}
	var prev *PolicyDoc
	p := &Policy{}
	for i := 0; i < len(objs); i += 2 {
		c, blob := objs[i], objs[i+1]
		payload, sig, committer, _ := sshsig.SplitCommit(c.body)
		signer, _ := parseIdent(committer)
		key, err := sshsig.Verify(sig, "git", payload)
		if err != nil {
			return nil, fmt.Errorf("policy version %s: %w", c.oid, err)
		}
		var doc PolicyDoc
		dec := json.NewDecoder(bytes.NewReader(blob.body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("policy version %s: %w", c.oid, err)
		}
		if err := doc.validate(); err != nil {
			return nil, fmt.Errorf("policy version %s: %w", c.oid, err)
		}
		if err := checkTransition(prev, doc, signer, key, roots); err != nil {
			return nil, fmt.Errorf("policy version %s: %w", c.oid, err)
		}
		d := doc
		prev = &d
		p.Doc, p.OID = doc, c.oid
		p.History = append(p.History, c.oid)
		p.Signers = append(p.Signers, signer)
	}
	return p, p.index()
}

// signedCommit writes a commit signed by s, with no trailers beyond msg.
func (r Repo) signedCommit(s Signer, tree, parent, msg string, at int64) (string, error) {
	ident := fmt.Sprintf("%s <%s@tafereel> %d +0000", s.Agent, s.Agent, at)
	var head strings.Builder
	fmt.Fprintf(&head, "tree %s\n", tree)
	if parent != "" {
		fmt.Fprintf(&head, "parent %s\n", parent)
	}
	fmt.Fprintf(&head, "author %s\ncommitter %s\n", ident, ident)
	body := "\n" + msg
	sig := sshsig.Sign(s.Key, "git", []byte(head.String()+body))
	signed := head.String() + "gpgsig " + strings.ReplaceAll(strings.TrimRight(sig, "\n"), "\n", "\n ") + "\n" + body
	oid, err := r.git(signed, "hash-object", "-t", "commit", "-w", "--stdin")
	return strings.TrimSpace(oid), err
}
