package kernel

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// PolicyChange says who changed the policy after version since and what
// changed, in one line for a pulse: "policy changed by pat: venus@pat
// roles worker,verifier -> worker". It reads the policy a already verified
// and one blob. A since outside the verified history names the signers of
// every version, and the difference only if that version can be read.
// Empty when a is no policy or nothing changed.
func (r Repo) PolicyChange(a Auth, since string) string {
	p, ok := a.(*Policy)
	if !ok || p.OID == "" || since == p.OID {
		return ""
	}
	from := slices.Index(p.History, since)
	var by []string
	for _, s := range p.Signers[from+1:] {
		if !slices.Contains(by, s) {
			by = append(by, s)
		}
	}
	line := "policy changed by " + strings.Join(by, ", ")
	objs, err := r.readObjects([]string{since + ":policy.json"})
	if err != nil || len(objs) != 1 {
		return line
	}
	var prev PolicyDoc
	if json.Unmarshal(objs[0].body, &prev) != nil {
		return line
	}
	d := PolicyDiff(prev, p.Doc)
	if len(d) > policyChangeMax {
		d = append(d[:policyChangeMax], fmt.Sprintf("%d more (git show refs/tafereel/policy:policy.json)", len(d)-policyChangeMax))
	}
	if len(d) > 0 {
		line += ": " + strings.Join(d, "; ")
	}
	return line
}

// policyChangeMax is how many changes a pulse's policy line names.
const policyChangeMax = 6

// PolicyDiff names what next changes from prev: people and agents added
// or removed, roles granted or taken, keys replaced, and the workspace's
// own settings.
func PolicyDiff(prev, next PolicyDoc) []string {
	var out []string
	for _, id := range unionIDs(prev.People, next.People) {
		was, wok := prev.People[id]
		is, iok := next.People[id]
		switch {
		case !wok:
			out = append(out, "person "+id+" added")
		case !iok:
			out = append(out, "person "+id+" removed")
		case was != is:
			out = append(out, "person "+id+"'s key replaced")
		}
	}
	for _, id := range unionIDs(prev.Agents, next.Agents) {
		was, wok := prev.Agents[id]
		is, iok := next.Agents[id]
		switch {
		case !wok:
			out = append(out, fmt.Sprintf("%s granted %s", id, rolesOf(is)))
		case !iok:
			out = append(out, id+" removed")
		case sameDelegation(was, is):
		case is.RetiredAt != 0 && was.RetiredAt == 0:
			out = append(out, id+" retired")
		case sortedJoin(was.Roles) != sortedJoin(is.Roles):
			out = append(out, fmt.Sprintf("%s roles %s -> %s", id, rolesOf(was), rolesOf(is)))
		case was.Key != is.Key:
			out = append(out, id+"'s key replaced")
		default:
			out = append(out, id+"'s limits changed")
		}
	}
	if prev.IndependentVerify != next.IndependentVerify {
		if next.IndependentVerify {
			out = append(out, "independent verify on")
		} else {
			out = append(out, "independent verify off")
		}
	}
	if len(prev.Members) != len(next.Members) || !sameMembers(prev.Members, next.Members) {
		out = append(out, "members changed")
	}
	if string(policyJSON(prev.Statuses)) != string(policyJSON(next.Statuses)) {
		out = append(out, "statuses changed")
	}
	return out
}

func rolesOf(d Delegation) string {
	switch {
	case d.Personal:
		return "a personal agent"
	case len(d.Roles) == 0:
		return "no roles"
	}
	return sortedJoin(d.Roles)
}

func unionIDs[V any](a, b map[string]V) []string {
	var ids []string
	for id := range a {
		ids = append(ids, id)
	}
	for id := range b {
		if _, ok := a[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func sameMembers(a, b map[string]Member) bool {
	for id, m := range a {
		n, ok := b[id]
		if !ok || m.Name != n.Name || sortedJoin(m.Aliases) != sortedJoin(n.Aliases) {
			return false
		}
	}
	return true
}

func policyJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
