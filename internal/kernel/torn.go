package kernel

import (
	"fmt"
	"slices"
	"strings"
)

// Torn is a task whose refs on the shared store disagree: a push the host
// applied only in part. git's receive-pack drops from an atomic push every
// command its connectivity check failed and commits the rest, and that check
// fails whenever a ref is deleted while it scans them, so a claim can delete
// the ready marker and create nothing.
type Torn struct {
	Task  string `json:"task"`
	State string `json:"state"` // what the newest marker says: ready, claimed or done; or why it cannot be read
	// Lost: no marker stands where the state says one should, so no queue
	// and no lease shows the task.
	Lost bool `json:"lost"`
	// Repair is one command that puts the task's refs at its newest marker,
	// refused if any of them moved since; "" when that marker cannot be read.
	// Someone with push access runs it.
	Repair string `json:"repair"`
}

// Torn lists every task whose marker and head disagree, in id order. It
// writes nothing. It reads the remote as the last Sync fetched it, never
// this clone's own refs: Sync keeps a marker the remote lost, so a clone that
// held one still shows the task.
func (r Repo) Torn(keys Auth) ([]Torn, error) {
	refs, _, err := r.Tips("refs/tafereel/")
	if !r.LocalOnly() {
		refs, err = r.remoteView()
	}
	if err != nil {
		return nil, err
	}
	states := map[string]string{ReadyPrefix: "ready", ClaimPrefix: "claimed", DonePrefix: "done"}
	var out []Torn
	for ref, head := range refs {
		task, ok := strings.CutPrefix(ref, HeadPrefix)
		if !ok {
			continue // a marker with no head is from before heads
		}
		whole, newest := false, head
		for p := range states {
			oid := refs[p+task]
			whole = whole || oid == head
			if oid != "" && oid != head && r.isAncestor(newest, oid) {
				newest = oid // the marker landed and the head did not
			}
		}
		if whole && newest == head {
			continue
		}
		l, err := r.readLease(newest, keys)
		if err != nil {
			// No key vouches for it, so its state cannot be believed and
			// no repair is offered; named, or the answer would read as whole.
			out = append(out, Torn{Task: task, State: "unreadable: " + err.Error()})
			continue
		}
		for p, state := range states {
			if l.State != state {
				continue // withdrawn, closed and filed tasks have no marker
			}
			args := []string{"git", "-C", shellQuote(r.Dir), "push", "--atomic", shellQuote(r.Remote)}
			for _, ref := range []string{p + task, HeadPrefix + task} {
				args = append(args, "--force-with-lease="+ref+":"+refs[ref])
			}
			args = append(args, newest+":"+p+task, newest+":"+HeadPrefix+task)
			out = append(out, Torn{Task: task, State: state, Lost: refs[p+task] == "", Repair: strings.Join(args, " ")})
		}
	}
	slices.SortFunc(out, func(a, b Torn) int { return strings.Compare(a.Task, b.Task) })
	return out, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// String is one line for a person, then the command.
func (t Torn) String() string {
	if t.Repair == "" {
		return fmt.Sprintf("%s: no marker matches its head, which is %s", t.Task, t.State)
	}
	what := "its head and its marker disagree"
	if t.Lost {
		what = "on no queue and held by nobody"
	}
	return fmt.Sprintf("%s: %s; its newest marker says %s\n  %s", t.Task, what, t.State, t.Repair)
}
