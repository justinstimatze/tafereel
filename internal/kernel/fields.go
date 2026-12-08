package kernel

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// KindFields sets a task's fields: who it is assigned to, its priority,
// labels, links and its relations to other tasks. Fields describe a task;
// they never change what it says (sections) or where it stands in the
// lifecycle (ready, claimed, done, closed).
const KindFields = "fields"

// ScalarFields hold one value each; setting one to "" clears it. The last
// write in the fold's order wins, except assignee and delegate (TakeOver).
var ScalarFields = map[string]string{
	"priority":  "none, urgent, high, medium or low",
	"assignee":  "who the work is assigned to",
	"delegate":  "the agent a person handed the work to",
	"cycle":     "the cycle it is planned in",
	"project":   "the project it belongs to",
	"milestone": "the milestone within its project",
	"parent":    "the task it is part of, by id or short name",
	"due":       "YYYY-MM-DD",
	"start":     "YYYY-MM-DD; next does not offer it before then",
	"estimate":  "a whole number of points",
}

// ListFields hold a set; a write adds and removes members.
var ListFields = map[string]string{
	"labels":     "label names",
	"related":    "related tasks, by id or short name",
	"blocks":     "tasks this one blocks",
	"blocked-by": "tasks that block this one",
	"links":      "URLs, such as the pull requests that carry the work",
}

// Priorities are the values the priority field takes.
var Priorities = []string{"none", "urgent", "high", "medium", "low"}

const fieldMax = 200 // bytes in one value

var (
	dueRe      = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`)
	estimateRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})$`)
	linkRe     = regexp.MustCompile(`^https?://[^\s]+$`)
)

func validateFields(e Event) error {
	if len(e.Set) == 0 && len(e.Add) == 0 && len(e.Remove) == 0 && e.Key == "" {
		return fmt.Errorf("event: fields sets, adds, removes or names nothing")
	}
	var bad []string
	for name, v := range e.Set {
		if _, ok := ScalarFields[name]; !ok {
			bad = append(bad, fmt.Sprintf("%q is not a field one value is set on (%s)", name, names(ScalarFields)))
			continue
		}
		if v == "" {
			continue // clears it
		}
		if why := badValue(name, v); why != "" {
			bad = append(bad, why)
		}
	}
	for _, op := range []map[string][]string{e.Add, e.Remove} {
		for name, vs := range op {
			if _, ok := ListFields[name]; !ok {
				bad = append(bad, fmt.Sprintf("%q is not a field members are added to (%s)", name, names(ListFields)))
				continue
			}
			if len(vs) == 0 {
				bad = append(bad, fmt.Sprintf("%s: empty list", name))
			}
			for _, v := range vs {
				if why := badValue(name, v); why != "" {
					bad = append(bad, why)
				}
			}
		}
	}
	for name, vs := range e.Add {
		for _, v := range vs {
			for _, r := range e.Remove[name] {
				if r == v {
					bad = append(bad, fmt.Sprintf("%s: %q both added and removed", name, v))
				}
			}
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("event: fields: %s", strings.Join(bad, "; "))
	}
	return nil
}

// badValue says what is wrong with one value of a field, or "".
func badValue(name, v string) string {
	switch {
	case v == "" || strings.TrimSpace(v) != v:
		return fmt.Sprintf("%s: %q is empty or has surrounding space", name, v)
	case len(v) > fieldMax || strings.ContainsAny(v, "\n\r"):
		return fmt.Sprintf("%s: a value is one line of at most %d bytes", name, fieldMax)
	}
	ok := true
	switch name {
	case "priority":
		ok = false
		for _, p := range Priorities {
			ok = ok || v == p
		}
	case "due", "start":
		ok = dueRe.MatchString(v)
	case "estimate":
		ok = estimateRe.MatchString(v)
	case "parent", "related", "blocks", "blocked-by":
		ok = idRe.MatchString(v) || keyRe.MatchString(v)
	case "links":
		ok = linkRe.MatchString(v)
	}
	if !ok {
		what := ScalarFields[name]
		if what == "" {
			what = ListFields[name]
		}
		return fmt.Sprintf("%s: %q is not %s", name, v, what)
	}
	return ""
}

func names(m map[string]string) string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// CheckFields refuses a fields write the fold would not apply: moving a
// task's assignee or delegate off someone else without TakeOver. The fold
// runs the same check, so a hand-written event fares no better.
func CheckFields(t *Task, e Event, agent string) error {
	var held []string
	for _, f := range []string{"assignee", "delegate"} {
		v, set := e.Set[f]
		cur := t.Fields[f]
		if set && cur != "" && cur != v && cur != agent && !e.TakeOver {
			held = append(held, fmt.Sprintf("%s is %s", f, cur))
		}
	}
	if len(held) > 0 {
		return fmt.Errorf("%s: %s; taking it over needs take_over", t.ID, strings.Join(held, " and "))
	}
	return nil
}

// FieldsAfter is a task holding t's fields with e applied, t untouched:
// what a fields write leaves, for its reply.
func FieldsAfter(t *Task, e Event) *Task {
	c := &Task{ID: e.Task}
	if t != nil {
		c.Fields = maps.Clone(t.Fields)
		for name, vs := range t.Lists {
			if c.Lists == nil {
				c.Lists = map[string][]string{}
			}
			c.Lists[name] = slices.Clone(vs)
		}
	}
	applyFields(c, e)
	return c
}

// applyFields folds a fields event into t.
func applyFields(t *Task, e Event) {
	for name, v := range e.Set {
		if v == "" {
			delete(t.Fields, name)
			continue
		}
		if t.Fields == nil {
			t.Fields = map[string]string{}
		}
		t.Fields[name] = v
	}
	for name, vs := range e.Remove {
		keep := t.Lists[name][:0]
		for _, have := range t.Lists[name] {
			if !contains(vs, have) {
				keep = append(keep, have)
			}
		}
		if len(keep) == 0 {
			delete(t.Lists, name)
		} else {
			t.Lists[name] = keep
		}
	}
	for name, vs := range e.Add {
		if t.Lists == nil {
			t.Lists = map[string][]string{}
		}
		for _, v := range vs {
			if !contains(t.Lists[name], v) {
				t.Lists[name] = append(t.Lists[name], v)
			}
		}
		sort.Strings(t.Lists[name])
	}
	if len(t.Fields) == 0 {
		t.Fields = nil
	}
	if len(t.Lists) == 0 {
		t.Lists = nil
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Outsider is the assignee or delegate of a task held by someone the
// workspace does not know, such as a coworker on an imported ticket who has
// no member entry. It is no person's or agent's id, so MayTake refuses it to
// every agent: only a truly unassigned task is anyone's.
const Outsider = "@outside"

// CheckWho refuses an assignee that is not a person, a member or an agent
// in the workspace's policy, nor an entry of its directory (dir; nil when
// there is none), or a delegate that is not an agent in the policy. A
// directory entry can be assigned and is mirrored to Linear, but no agent
// works for it: only an agent may be a delegate. Without a policy (Keys)
// any name passes. It runs when a field is written; a name set before a
// person left the policy still stands.
func CheckWho(a Auth, e Event, dir func() (*Directory, error)) error {
	p, ok := a.(*Policy)
	if !ok {
		return nil
	}
	var bad []string
	if v := e.Set["assignee"]; v != "" && v != Outsider && !p.Doc.Known(v) && !inDirectory(dir, v) {
		why := fmt.Sprintf("assignee %q is not a person, member or agent in this workspace's policy, nor in its directory", v)
		if near := nearDirectory(dir, v); len(near) > 0 {
			why += "; nearest: " + strings.Join(near, ", ")
		}
		bad = append(bad, why)
	}
	if v := e.Set["delegate"]; v != "" && v != Outsider {
		if _, agent := p.Doc.Agents[v]; !agent {
			bad = append(bad, fmt.Sprintf("delegate %q is not an agent (<agent>@<person>) in this workspace's policy", v))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s; tafereel directory sync adds the people a GitHub org or Linear workspace lists, and tafereel invite adds a member", strings.Join(bad, "; "))
	}
	return nil
}

// inDirectory says id names an entry of the directory dir reads.
func inDirectory(dir func() (*Directory, error), id string) bool {
	if dir == nil {
		return false
	}
	d, err := dir()
	if err != nil || d == nil {
		return false
	}
	_, ok := d.Entry(id)
	return ok
}

// nearDirectory is up to three directory ids close to want, for a refusal.
func nearDirectory(dir func() (*Directory, error), want string) []string {
	if dir == nil {
		return nil
	}
	d, err := dir()
	if err != nil || d == nil {
		return nil
	}
	ids := make([]string, 0, len(d.Entries))
	names := map[string][]string{}
	for _, e := range d.Entries {
		ids = append(ids, e.ID)
		names[e.ID] = []string{e.Name, e.LinearName}
	}
	return NearestIDs(want, ids, names, 3)
}

// ValidField says what is wrong with one value of a field, as a fields
// event would refuse it, or nil.
func ValidField(name, v string) error {
	if _, ok := ScalarFields[name]; !ok {
		if _, ok := ListFields[name]; !ok {
			return fmt.Errorf("%q is not a field", name)
		}
	}
	if why := badValue(name, v); why != "" {
		return fmt.Errorf("%s", why)
	}
	return nil
}
