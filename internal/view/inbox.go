package view

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// InboxMax caps the entries one pulse shows; the rest wait for the next.
const InboxMax = 10

// InboxLookback is how far before the last pulse a mention or question is
// still looked for: a sync can deliver an event written before the cursor
// passed its time, and the shown ids keep it from showing twice.
const InboxLookback = 3600

// InboxItem is one thing addressed to a reader.
type InboxItem struct {
	ID   string // stable across pulses: what the store keeps once shown
	At   int64  // 0 for what has no time of its own (an assignment, a decision)
	Line string
	// of names the batch line an item stands under: never listed or counted
	// on its own, and kept as shown only once that line was shown.
	of string
}

// Inbox is what st addresses to reader that it has not been shown: comments
// that mention it, open questions it should answer, answers to questions it
// asked, open tasks assigned or
// delegated to it, and, when person is set (the reader is that person or
// their own agent), the same for person plus the decisions waiting on people.
// since is the last pulse's time and seen the ids shown then. keep is every
// id to save: what this pulse shows and what was shown and is still current,
// so an answered question or a reassigned task drops out of the store; more
// counts what the cap held back for the next pulse.
// extra are items the caller found outside the fold, such as VerifyItems;
// they are shown and kept like the rest.
func Inbox(st *kernel.State, reader, person string, since int64, seen map[string]bool, extra ...InboxItem) (items []InboxItem, more int, keep []string) {
	items, more, keep, _ = inbox(st, reader, person, since, seen, InboxMax, extra)
	return items, more, keep
}

// inbox is Inbox with its cap: max entries shown, or every one when max is
// negative. held is the time of the oldest timed entry the cap held back, 0
// when none was, so the caller's cursor keeps it inside the lookback.
func inbox(st *kernel.State, reader, person string, since int64, seen map[string]bool, max int, extra []InboxItem) (items []InboxItem, more int, keep []string, held int64) {
	me := func(who string) bool { return who == reader || person != "" && who == person }
	from := since - InboxLookback
	all := append([]InboxItem(nil), extra...)
	var assigned []InboxItem
	for _, t := range st.Tasks {
		name := strings.TrimSpace(t.Key + " " + TitleOf(t))
		if name == "" {
			name = t.ID
		}
		for _, c := range t.Comments {
			if c.At < from || c.By == reader {
				continue
			}
			for _, m := range c.Mentions {
				if me(m) {
					all = append(all, InboxItem{ID: "mention:" + c.ID, At: c.At,
						Line: fmt.Sprintf("%s mentioned %s on %s: %s", c.By, m, name, oneLine(c.Text))})
					break
				}
			}
		}
		for _, q := range t.Questions {
			// An answer to a question the reader asked is news to the asker,
			// who may be waiting on it to go on.
			if a := q.Answer; a != nil && me(q.By) && a.By != reader && a.At >= from {
				all = append(all, InboxItem{ID: "answer:" + a.ID, At: a.At,
					Line: fmt.Sprintf("Q%d on %s answered by %s: %s", q.N, name, a.By, oneLine(a.Text))})
			}
			// A question shown before stays current until it is answered,
			// however old: notify clears its push only then.
			if q.Answer != nil || q.At < from && !seen["question:"+q.ID] || q.By == reader || !me(q.To) {
				continue
			}
			what := "asks"
			if q.Check != "" {
				what = "calls a done-when check defective (" + oneLine(q.Check) + "), verify waits on your answer;"
			}
			all = append(all, InboxItem{ID: "question:" + q.ID, At: q.At,
				Line: fmt.Sprintf("Q%d on %s: %s %s %s", q.N, name, q.By, what, oneLine(q.Text))})
		}
		if t.Done != nil || t.Closed != nil {
			continue
		}
		for _, f := range []string{"assignee", "delegate"} {
			if v := t.Fields[f]; v != "" && me(v) {
				assigned = append(assigned, InboxItem{ID: "assigned:" + t.ID + ":" + f + ":" + v,
					Line: fmt.Sprintf("%s: you are its %s", name, f)})
			}
		}
	}
	all = append(all, batchAssigned(assigned, seen, cmp.Or(person, reader))...)
	if person != "" {
		for _, d := range st.Decisions {
			if d.Owner != "" && d.Owner != person {
				continue // another person's objective: theirs to decide
			}
			all = append(all, InboxItem{ID: "decision:" + d.Objective + ":" + d.Kind + ":" + oneLine(d.Why),
				Line: fmt.Sprintf("decision on %s (%s): %s", d.Objective, d.Kind, oneLine(d.Why))})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].At != all[j].At {
			return all[i].At > all[j].At
		}
		return all[i].ID < all[j].ID
	})
	kept := map[string]bool{}
	var under []InboxItem
	for _, it := range all {
		switch {
		case it.of != "":
			under = append(under, it)
			continue
		case seen[it.ID]:
		case max < 0 || len(items) < max:
			items = append(items, it)
		default:
			more++
			if it.At != 0 && (held == 0 || it.At < held) {
				held = it.At
			}
			continue
		}
		keep = append(keep, it.ID)
		kept[it.ID] = true
	}
	// A batch line the cap held back is built again next pulse; its
	// assignments stay unshown until then.
	for _, it := range under {
		if kept[it.of] {
			keep = append(keep, it.ID)
		}
	}
	return items, more, keep, held
}

// AssignedEach is how many new assignments the inbox lists one by one;
// past it they are one line, so a reader with a thousand open tasks
// assigned is not paged through them ten a pulse, and the news (mentions,
// questions, decisions, verify offers) is never buried.
const AssignedEach = 3

// batchAssigned is the inbox's assignment items: each one, while at most
// AssignedEach are new to the reader; past that, one line counting the new
// ones under an id naming the first, with every assignment id after it so
// the store marks them shown. A batch line stays current while the
// assignment it names does, so notify clears it only then.
func batchAssigned(items []InboxItem, seen map[string]bool, who string) []InboxItem {
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	current := map[string]bool{}
	var fresh []InboxItem
	for _, it := range items {
		current[it.ID] = true
		if !seen[it.ID] {
			fresh = append(fresh, it)
		}
	}
	var out []InboxItem
	for id := range seen {
		if first, ok := strings.CutPrefix(id, batchPrefix); ok && current[first] {
			out = append(out, InboxItem{ID: id}) // an earlier batch, still current
		}
	}
	if len(fresh) <= AssignedEach {
		return append(out, items...)
	}
	line := batchPrefix + fresh[0].ID
	out = append(out, InboxItem{ID: line,
		Line: fmt.Sprintf("%d tasks newly assigned or delegated to you; list them with export, assignee %s", len(fresh), who)})
	for _, it := range items {
		out = append(out, InboxItem{ID: it.ID, of: line})
	}
	return out
}

const batchPrefix = "assigned-batch:"

// VerifyItems names each task kernel.Repo.VerifyOffers found for a
// verifier: its verdict stopped counting, no queue holds it, and the reader
// never held it, so the reader may check it with verify.
func VerifyItems(st *kernel.State, ids []string) []InboxItem {
	var out []InboxItem
	for _, id := range ids {
		t := st.Tasks[id]
		if t == nil {
			continue
		}
		// The verify takes the id, so it follows the title.
		name := strings.TrimSpace(TitleOf(t) + " (" + strings.TrimSpace(t.Key+" "+t.ID) + ")")
		out = append(out, InboxItem{ID: "verify:" + id,
			Line: fmt.Sprintf("%s waits for a verifier who never held it: its verdict stopped counting (%s); its done-when is ticked and cited", name, oneLine(t.NotDone))})
	}
	return out
}

// PersonOf is the person whose inbox reader also reads: a person reads their
// own, and an agent the policy gives the personal role reads its person's,
// so whichever agent a person works through (a chief of staff, a desk
// agent) sees what waits on them. Any other agent reads only its own; so
// does every agent under bare keys, which grant no roles.
func PersonOf(a kernel.Auth, reader string, at int64) string {
	if !strings.Contains(reader, "@") {
		return reader
	}
	if _, bare := a.(kernel.Keys); !bare && a != nil && a.Can(reader, kernel.RoleAnyPersonal, at) {
		return kernel.Principal(reader)
	}
	return ""
}

// InboxText renders items as the pulse's "for you" block, naming how many
// wait for the next pulse; empty when there is nothing.
func InboxText(items []InboxItem, more int) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "for you (%d):\n", len(items))
	for _, it := range items {
		b.WriteString("- " + it.Line + "\n")
	}
	if more > 0 {
		fmt.Fprintf(&b, "omitted: %d more for you, shown on your next pulse\n", more)
	}
	return b.String()
}

// InboxFor runs Inbox against this store's cursor and saves the new one at
// now, or earlier when the cap held entries back: no later than the oldest
// held back plus the lookback, so the next pulse still looks for it however
// long the reader waits. The text is what the pulse appends.
func (s Store) InboxFor(st *kernel.State, reader, person string, now int64, extra ...InboxItem) (string, error) {
	return s.inboxFor(st, reader, person, now, false, extra)
}

// PersonInboxFor is InboxFor for a person's pulse, which lists their open
// questions and decisions itself: those are kept as shown, never printed
// twice.
func (s Store) PersonInboxFor(st *kernel.State, reader, person string, now int64, extra ...InboxItem) (string, error) {
	return s.inboxFor(st, reader, person, now, true, extra)
}

func (s Store) inboxFor(st *kernel.State, reader, person string, now int64, listed bool, extra []InboxItem) (string, error) {
	since, seen, err := s.inbox("inbox")
	if err != nil {
		return "", err
	}
	items, more, keep, held := inbox(st, reader, person, since, seen, InboxMax, extra)
	if listed {
		var rest []InboxItem
		for _, it := range items {
			if !strings.HasPrefix(it.ID, "question:") && !strings.HasPrefix(it.ID, "decision:") {
				rest = append(rest, it)
			}
		}
		items = rest
	}
	cursor := now
	if held != 0 {
		cursor = min(now, held+InboxLookback)
	}
	if err := s.saveInbox("inbox", cursor, keep); err != nil {
		return "", err
	}
	return InboxText(items, more), nil
}

// Notify pushes reader's inbox (with person's, as Inbox reads them) through send, an item at a time, and through
// clear each item pushed before that is no longer current (answered,
// reassigned), so its push can be dismissed. Its cursor is apart from the
// pulse's and is saved only once every call succeeded: a failed round is
// sent again whole, never lost.
func (s Store) Notify(st *kernel.State, reader, person string, now int64, send func(InboxItem) error, clear func(id string) error) (sent, cleared int, err error) {
	since, seen, err := s.inbox("notify")
	if err != nil {
		return 0, 0, err
	}
	// Every current item, uncapped: the cap is the pulse's, kept for an
	// agent's context, and a push costs none. An item held back would also
	// be looked for again only within the lookback, so a cap could lose it.
	items, _, keep, _ := inbox(st, reader, person, since, seen, -1, nil)
	current := map[string]bool{}
	for _, id := range keep {
		current[id] = true
	}
	var gone []string
	for id := range seen {
		if !current[id] {
			gone = append(gone, id)
		}
	}
	sort.Strings(gone)
	for _, it := range items {
		if err := send(it); err != nil {
			return sent, cleared, err
		}
		sent++
	}
	for _, id := range gone {
		if err := clear(id); err != nil {
			return sent, cleared, err
		}
		cleared++
	}
	return sent, cleared, s.saveInbox("notify", now, keep)
}

func (s Store) inbox(name string) (int64, map[string]bool, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	since, err := strconv.ParseInt(lines[0], 10, 64)
	if err != nil {
		return 0, nil, fmt.Errorf("%s cursor: %w", name, err)
	}
	seen := map[string]bool{}
	for _, id := range lines[1:] {
		if id != "" {
			seen[id] = true
		}
	}
	return since, seen, nil
}

func (s Store) saveInbox(name string, at int64, ids []string) error {
	sort.Strings(ids)
	return s.write(name, []byte(strconv.FormatInt(at, 10)+"\n"+strings.Join(ids, "\n")+"\n"))
}

// oneLine is text on one line, cut to fit a pulse entry.
func oneLine(t string) string {
	t = strings.Join(strings.Fields(Printable(t)), " ")
	if r := []rune(t); len(r) > 160 {
		t = string(r[:157]) + "..."
	}
	return t
}
