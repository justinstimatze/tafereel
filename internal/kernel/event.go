// Package kernel holds tafereel's core: signed events appended to per-agent lanes,
// read back with every signature checked, and folded into task state.
package kernel

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Event kinds in v0.
const (
	KindFile     = "file"     // create a task with its first sections
	KindPatch    = "patch"    // replace one section, naming the version read
	KindEvidence = "evidence" // append evidence; always safe
	KindHandoff  = "handoff"  // append a handoff note; always safe
	KindResolve  = "resolve"  // settle a contested section
	KindClose    = "close"    // end a task without Done: its gap closed, or it expired
)

// Event is what an agent writes. It is stored as event.json in the commit's
// tree; the commit carries who and when.
type Event struct {
	V         int               `json:"v"`
	Kind      string            `json:"kind"`
	Task      string            `json:"task"`
	Objective string            `json:"objective,omitempty"`
	Sections  map[string]string `json:"sections,omitempty"` // file
	Section   string            `json:"section,omitempty"`  // patch, resolve
	Text      string            `json:"text,omitempty"`     // patch, evidence, handoff
	Base      string            `json:"base,omitempty"`     // patch: the version id the writer read; unclose: the close it takes back; close, status: the unclose it follows
	Winner    string            `json:"winner,omitempty"`   // resolve: the version id that stands
	// Rejects, on a resolve, names the contested proposals it turns down, so
	// the fold orders it after them even when the judge's clock is behind
	// the proposer's. Optional: a resolve without it still closes every open
	// contest on its section, as before.
	Rejects []string `json:"rejects,omitempty"`
	Fence   int      `json:"fence,omitempty"`   // lease epoch the writer held
	Source  string   `json:"source,omitempty"`  // file: the gap a derived task was derived from
	TTL     int64    `json:"ttl,omitempty"`     // file: seconds without activity before it expires; 0 = never
	Outcome string   `json:"outcome,omitempty"` // close: one of CloseOutcomes
	Reason  string   `json:"reason,omitempty"`  // handoff: why unfinished work went back, one of StallReasons
	Ref     string   `json:"ref,omitempty"`     // evidence: commit:<oid> or run:<id>, something a verifier can check without trusting the text
	Key     string   `json:"key,omitempty"`     // file, or fields on a task with none: the task's short name, e.g. ACME-4132, reserved by a key ref first
	// Set, Add and Remove are a fields event's changes: one value per scalar
	// field ("" clears it), members added to or removed from a list field.
	Set      map[string]string   `json:"set,omitempty"`
	Add      map[string][]string `json:"add,omitempty"`
	Remove   map[string][]string `json:"remove,omitempty"`
	TakeOver bool                `json:"take_over,omitempty"` // fields: may move an assignee or delegate off someone else
	Status   string              `json:"status,omitempty"`    // status: the named status, from the workspace's workflow; unclose: the one it restores
	To       string              `json:"to,omitempty"`        // ask: who should answer
	Check    int                 `json:"check,omitempty"`     // ask: the done-when line (1-based) it calls a defective check
	Answers  string              `json:"answers,omitempty"`   // answer: the question it closes, Q3 or the ask's id
	Of       string              `json:"of,omitempty"`        // reopen: the verifier whose verdict it revokes
	Mentions []string            `json:"mentions,omitempty"`  // comment: people, members or agents it names
	ReplyTo  string              `json:"reply_to,omitempty"`  // comment: the comment on this task it answers
	// Texts names, by sha256, the free text kept in the writer's text store
	// ("text" or "sections.<name>"), in place of the text itself; see text.go.
	Texts   map[string]string `json:"texts,omitempty"`
	Redacts string            `json:"redacts,omitempty"` // redact: the event whose text is deleted
	Spent   *Cost             `json:"spent,omitempty"`   // evidence: what the agent reports the work cost
}

// Cost is what an agent reports its work cost: model tokens and dollars,
// the dollars as whole millionths so a signed event never carries a float.
// It is the agent's own account; nothing is refused on it.
type Cost struct {
	Tokens   int64 `json:"tokens,omitempty"`
	MicroUSD int64 `json:"microusd,omitempty"`
}

// Add is c plus d.
func (c Cost) Add(d Cost) Cost { return Cost{c.Tokens + d.Tokens, c.MicroUSD + d.MicroUSD} }

// CloseOutcomes are the kinds of ending a close records, so a task's history
// says how it ended and not only that it did: queryable later ("what did we
// abandon, and why") without reading every reason.
var CloseOutcomes = map[string]string{
	"duplicate":      "another task covers it",
	"wontdo":         "decided against",
	"obsolete":       "the need went away",
	"done-elsewhere": "the work landed outside this task",
	"gap-closed":     "a derived task's gap stopped being reported",
	"expired":        "its TTL ran out with no lease or activity",
}

// StallReasons are why a holder gives unfinished work back, so stats can
// count stalls by cause rather than only by number. A handoff without one
// is a plain handoff, finished or not said. LeaseExpired is never written:
// it is what a reaped lease counts as.
var StallReasons = map[string]string{
	"needs-person":   "waits on a person's answer or action",
	"needs-task":     "waits on another task",
	"needs-access":   "lacks a key, permission or account",
	"needs-review":   "waits on a review by a person or another agent",
	"tooling-failed": "a tool, build or service it relies on failed",
	"out-of-context": "the agent ran out of context",
	"out-of-budget":  "the work's budget ran out",
	"wrong-task":     "the task is not what it needs to be",
}

// LeaseExpired is the stall a reaped lease counts as.
const LeaseExpired = "lease-expired"

// StallReasonList is StallReasons' names, sorted, for a refusal or a help line.
func StallReasonList() string {
	names := make([]string, 0, len(StallReasons))
	for n := range StallReasons {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// Recorded is an event as read back: verified, with its commit metadata.
type Recorded struct {
	Event
	ID     string // commit oid; also the version id a patch creates
	Parent string // previous event in the same lane, "" for the first
	Agent  string // lane owner, whose key signed it
	At     int64  // committer time, unix seconds
	Lane   string `json:"-"` // the lane ref it was read from
	Seq    int    `json:"-"` // its place in that lane, along first parents, from 1
}

// idPattern is what a task or objective id may be. It names a ref
// (refs/tafereel/head/<task>), so it is also what git takes as one ref
// component: no "..", no ".lock" and no trailing ".".
type idPattern struct{ *regexp.Regexp }

func (p idPattern) MatchString(s string) bool {
	return p.Regexp.MatchString(s) && !strings.Contains(s, "..") && !strings.HasSuffix(s, ".lock") && !strings.HasSuffix(s, ".")
}

var (
	idRe      = idPattern{regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)}
	sectionRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	keyRe     = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}-[1-9][0-9]{0,8}$`)
	prefixRe  = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)
)

// Validate refuses an event before anything is written.
func (e Event) Validate() error {
	if err := e.checkTexts(); err != nil {
		return err
	}
	e = e.filled()
	if e.V != 1 {
		return fmt.Errorf("event: version %d, want 1", e.V)
	}
	if !idRe.MatchString(e.Task) {
		return fmt.Errorf("event: task id %q invalid", e.Task)
	}
	if e.Reason != "" {
		if e.Kind != KindHandoff {
			return fmt.Errorf("event: only a handoff carries a reason, not a %s", e.Kind)
		}
		if _, ok := StallReasons[e.Reason]; !ok {
			return fmt.Errorf("event: reason %q is not one of %s", e.Reason, StallReasonList())
		}
	}
	if e.Key != "" && (e.Kind != KindFile && e.Kind != KindFields || !keyRe.MatchString(e.Key)) {
		return fmt.Errorf("event: key %q invalid: a file or fields event may carry one, like ACME-4132", e.Key)
	}
	if e.Answers != "" && e.Kind != KindAnswer {
		return fmt.Errorf("event: only an answer names a question")
	}
	if (len(e.Mentions) > 0 || e.ReplyTo != "") && e.Kind != KindComment {
		return fmt.Errorf("event: only a comment mentions or replies")
	}
	if (e.Redacts != "") != (e.Kind == KindRedact) {
		return fmt.Errorf("event: a redact, and only a redact, names the event it redacts")
	}
	if e.Redacts != "" && !oidRe.MatchString(e.Redacts) {
		return fmt.Errorf("event: redacts names an event by its id, not %q", e.Redacts)
	}
	if e.Status != "" && e.Kind != KindStatus && e.Kind != KindUnclose {
		return fmt.Errorf("event: only a status event or an unclose names a status")
	}
	if e.Spent != nil && (e.Kind != KindEvidence || e.Spent.Tokens < 0 || e.Spent.MicroUSD < 0 || *e.Spent == (Cost{})) {
		return fmt.Errorf("event: only evidence reports a spend, and it is tokens or dollars above zero, never below")
	}
	if e.Kind != KindFields && (len(e.Set) > 0 || len(e.Add) > 0 || len(e.Remove) > 0 || e.TakeOver) {
		return fmt.Errorf("event: only a fields event sets fields")
	}
	switch e.Kind {
	case KindFile:
		if len(e.Sections) == 0 {
			return fmt.Errorf("event: file needs at least one section")
		}
		for s := range e.Sections {
			if !sectionRe.MatchString(s) {
				return fmt.Errorf("event: section name %q invalid", s)
			}
		}
	case KindPatch:
		if !sectionRe.MatchString(e.Section) {
			return fmt.Errorf("event: section name %q invalid", e.Section)
		}
	case KindRetarget:
		if e.Objective != "" && !idRe.MatchString(e.Objective) {
			return fmt.Errorf("event: objective id %q invalid", e.Objective)
		}
	case KindClose:
		if e.Text == "" {
			return fmt.Errorf("event: close needs a reason")
		}
		if _, ok := CloseOutcomes[e.Outcome]; !ok {
			return fmt.Errorf("event: close outcome %q is not one of duplicate, wontdo, obsolete, done-elsewhere, gap-closed, expired", e.Outcome)
		}
	case KindReopen:
		if e.Text == "" {
			return fmt.Errorf("event: a reopen needs the reason the re-check failed")
		}
	case KindUnclose:
		if e.Status != "" && (strings.TrimSpace(e.Status) != e.Status || len(e.Status) > 32 || strings.ContainsAny(e.Status, "\n\r")) {
			return fmt.Errorf("event: status %q is not a status name", e.Status)
		}
		if e.Text == "" {
			return fmt.Errorf("event: taking back a close needs a reason")
		}
		if !oidRe.MatchString(e.Base) {
			return fmt.Errorf("event: an unclose names the close it takes back by its id, not %q", e.Base)
		}
	case KindEvidence, KindHandoff:
		if e.Text == "" {
			return fmt.Errorf("event: %s needs text", e.Kind)
		}
		if e.Ref != "" && (e.Kind != KindEvidence || !refRe.MatchString(e.Ref)) {
			hint := ""
			if strings.Contains(e.Ref, "/pull/") {
				hint = "; for a pull request, cite its merge commit as commit:<sha> and put the link in the text"
			}
			return fmt.Errorf("event: ref %q is not commit:<7 to 40 hex>, commit:<owner>/<repo>@<7 to 40 hex> or run:<id> on evidence%s", e.Ref, hint)
		}
	case KindFields:
		if err := validateFields(e); err != nil {
			return err
		}
	case KindAsk, KindAnswer:
		if err := validateQuestion(e); err != nil {
			return err
		}
	case KindComment:
		if err := validateComment(e); err != nil {
			return err
		}
	case KindStatus:
		if e.Status == "" || strings.TrimSpace(e.Status) != e.Status || len(e.Status) > 32 || strings.ContainsAny(e.Status, "\n\r") {
			return fmt.Errorf("event: status %q is not a status name", e.Status)
		}
	case KindHold:
		if e.Text == "" {
			return fmt.Errorf("event: a hold needs its reason")
		}
	case KindUnhold:
		if e.Text != "" {
			return fmt.Errorf("event: an unhold carries no text")
		}
	case KindRedact:
		if e.Text != "" || len(e.Sections) > 0 {
			return fmt.Errorf("event: a redact carries no text of its own")
		}
	case KindResolve:
		if !sectionRe.MatchString(e.Section) || e.Winner == "" {
			return fmt.Errorf("event: resolve needs a section and a winner")
		}
	default:
		return fmt.Errorf("event: unknown kind %q", e.Kind)
	}
	return nil
}

// canonical renders the payload byte-stably: struct field order is fixed and
// encoding/json sorts map keys.
func (e Event) canonical() []byte {
	b, _ := json.Marshal(e)
	return b
}

// refRe is what an evidence ref may be: a commit a verifier can check out, or
// a run (a CI run id or URL) it can open. Either points outside the agent's
// own account of what happened.
var refRe = regexp.MustCompile(`^(commit:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+@)?[0-9a-f]{7,40}|run:[^\s]{1,200})$`)
