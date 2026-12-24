package view

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Budget priorities: lower is served first.
const (
	prioDoneWhen = iota
	// The latest handoff is the note the last holder left for the next:
	// served before any evidence, so a long log line is cut before it.
	prioHandoff
	prioLatestEvidence
	prioSpec
	prioContest
	// Comments are short and written to someone; older evidence on an
	// imported task is every Linear comment, so it yields to them.
	prioComment
	prioEvidence
	// Sections past spec and done-when come last: an imported task carries
	// long ones (observed, source), and a verifier must see the evidence
	// before them.
	prioSection
)

// sectionOrder puts spec and done-when first, then every other section by
// name, so the order never depends on map iteration.
func sectionOrder(t *kernel.Task) []string {
	var rest []string
	for name := range t.Sections {
		if name != "spec" && name != "done-when" {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	var out []string
	for _, n := range []string{"spec", "done-when"} {
		if t.Sections[n] != nil {
			out = append(out, n)
		}
	}
	return append(out, rest...)
}

func sectionPrio(name string) int {
	switch name {
	case "done-when":
		return prioDoneWhen
	case "spec":
		return prioSpec
	}
	return prioSection
}

// Brief is a task's folded spec, Done-when and other sections, then its
// volatile state: lease, verdict, the latest handoff, open contests and
// evidence, newest first. It is capped at max bytes; whatever does not fit
// is named in Omitted, and the full record is one `tafereel log` away.
// statuses is the workspace's workflow (kernel.StatusesOf), the default when
// none is given: a task that has ended shows that workflow's done or closed
// status, never the open one a release left it in.
func Brief(t *kernel.Task, l *kernel.Lease, max int, statuses ...kernel.StatusDef) Rendered {
	head := "task " + t.ID
	if t.Objective != "" {
		head += " · objective " + t.Objective
	}
	head += " · filed by " + t.FiledBy
	if t.Status != "" || t.Done != nil || t.Closed != nil {
		if len(statuses) == 0 {
			statuses = kernel.DefaultStatuses
		}
		if n := kernel.StatusName(statuses, t, false); n != "" {
			head += " · status " + n
		}
	}
	blocks := []block{{head: head}}
	if c := t.Closed; c != nil {
		// First, so an agent that reads one line does not work a closed task.
		blocks = []block{{
			head: fmt.Sprintf("CLOSED as %s by %s (%s); do not work it", t.ClosedAs, c.By, c.ID),
			body: c.Text, prio: prioHandoff, name: "close reason",
		}, blocks[0]}
	}
	if h := kernel.Hold(t); h != nil && t.Closed == nil {
		// Second only to a close: a holder that reads one line stops.
		blocks = append(blocks, block{head: fmt.Sprintf("HELD by %s at %s; release it, do no more work: %s", h.By, time.Unix(h.At, 0).UTC().Format(time.RFC3339), oneLine(h.Text))})
	}
	if l := importedLine(t); l != "" {
		blocks = append(blocks, block{head: l})
	}
	if f := FieldsLine(t); f != "" {
		blocks = append(blocks, block{head: f})
	}
	for _, q := range t.OpenQuestions() {
		to := ""
		if q.To != "" {
			to = " to " + q.To
		}
		kind := "open question"
		if q.Check != "" {
			kind, to = "defective check", to+", verify waits on it; on: "+q.Check
		}
		blocks = append(blocks, block{head: fmt.Sprintf("%s Q%d (%s by %s%s):", kind, q.N, q.ID, q.By, to), body: q.Text, name: fmt.Sprintf("question Q%d", q.N)})
	}
	if n := len(t.Questions) - len(t.OpenQuestions()); n > 0 {
		blocks = append(blocks, block{head: fmt.Sprintf("answered questions: %d (tafereel export -task %s)", n, t.ID)})
	}
	for _, name := range sectionOrder(t) {
		cur := t.Sections[name].Current
		blocks = append(blocks, block{
			head: fmt.Sprintf("## %s (version %s by %s)", name, cur.ID, cur.By),
			body: cur.Text, prio: sectionPrio(name), name: "section " + name,
			optional: name != "spec" && name != "done-when",
		})
	}
	blocks = append(blocks, block{head: "---"}, block{head: leaseLine(l)}, block{head: doneLine(t)})
	if l := reopenedLine(t); l != "" {
		blocks = append(blocks, block{head: l})
	}
	if d := t.DroppedClaims(); len(d) > 0 && t.Done == nil {
		blocks = append(blocks, block{head: fmt.Sprintf("done-when lines %s removed or changed, having held the task (%s); verify needs accept_rewrite once they are judged against the spec as asked:", t.ClaimsRewritten.By, t.ClaimsRewritten.ID),
			body: "- " + strings.Join(d, "\n- "), prio: sectionPrio("done-when"), name: "rewritten done-when"})
	}
	if a := t.AgreedSpec; a != nil && t.Done == nil {
		blocks = append(blocks, block{head: fmt.Sprintf("spec as asked, before an agent that held the task edited it (version %s by %s):", a.ID, a.By),
			body: a.Text, prio: sectionPrio("spec"), name: "spec as asked", optional: true})
	}
	if b, ok := recordBlock(t); ok {
		blocks = append(blocks, b)
	}
	if n := len(t.Handoffs); n > 0 {
		h := t.Handoffs[n-1]
		blocks = append(blocks, block{
			head: fmt.Sprintf("handoff %d of %d (%s by %s%s):", n, n, h.ID, h.By, reasonNote(h.Reason)),
			body: h.Text, prio: prioHandoff, name: "latest handoff",
		})
	}
	for _, c := range t.Contested {
		blocks = append(blocks, contestBlock(c))
	}
	for i := len(t.Comments) - 1; i >= 0 && i >= len(t.Comments)-BriefComments; i-- {
		c := t.Comments[i]
		blocks = append(blocks, block{head: commentHead(c, "comment"), body: c.Text, prio: prioComment, group: "comments"})
	}
	importer := ""
	if src := t.Sections["source"]; src != nil {
		importer = src.Current.By // its evidence copies Linear's comments
	}
	latest := true
	for i := len(t.Evidence) - 1; i >= 0; i-- {
		e := t.Evidence[i]
		b := block{
			head: fmt.Sprintf("evidence %s by %s%s:", e.ID, e.By, refNote(e.Ref)),
			body: e.Text, prio: prioEvidence, group: "evidence", name: "evidence " + e.ID,
		}
		if latest && e.By != importer {
			// The newest an agent wrote is what a verifier checks against
			// the done-when: served after the latest handoff, before the
			// spec and long sections, and never cut below its floor.
			b.prio, b.name, b.floor, latest = prioLatestEvidence, "latest evidence", EvidenceFloor, false
		}
		blocks = append(blocks, b)
	}
	var notes []string
	if n := len(t.Handoffs); n > 1 {
		notes = append(notes, fmt.Sprintf("earlier handoffs: %d (tafereel log -task %s)", n-1, t.ID))
	}
	if n := len(t.Comments) - BriefComments; n > 0 {
		notes = append(notes, fmt.Sprintf("earlier comments: %d (tafereel log -task %s)", n, t.ID))
	}
	r := assemble(blocks, max, "")
	if len(r.Omitted) > 0 {
		// The way to what was cut, and the notes beside it, are paid for from
		// the bodies, so naming them does not take the brief past its cap.
		notes = append(notes, "what was cut: tafereel log -task "+t.ID+" (-order "+strings.Join(LogKinds, "|")+")")
		r = assemble(blocks, max-len(strings.Join(notes, "; "))-len("; "), "")
	}
	for _, n := range notes {
		r = withNote(r, n)
	}
	return r
}

// EvidenceFloor is how many bytes of the newest evidence the brief keeps
// however long the latest handoff is: the handoff is served first, and
// evidence is trimmed before it, but a verifier still sees what was run.
const EvidenceFloor = 400

// RecordCommits is how many cited commits the record line names.
const RecordCommits = 5

// recordBlock is what the record says about a task's progress, computed
// from the fold so no handoff has to carry it: how many done-when lines are
// ticked, the commits its evidence cites (newest first, each once), and, as
// its body, the lines still open. It sits right above the latest handoff;
// its head is always kept, and its body yields only to the done-when itself.
func recordBlock(t *kernel.Task) (block, bool) {
	var open []string
	ticked, items := 0, 0
	if dw := t.Sections["done-when"]; dw != nil {
		for _, raw := range strings.Split(dw.Current.Text, "\n") {
			line := strings.TrimSpace(raw)
			switch {
			case strings.HasPrefix(line, "- [ ]"):
				items++
				open = append(open, line)
			case strings.HasPrefix(line, "- [x]"), strings.HasPrefix(line, "- [X]"):
				items, ticked = items+1, ticked+1
			}
		}
	}
	var commits []string
	for i := len(t.Evidence) - 1; i >= 0; i-- {
		sha, ok := strings.CutPrefix(t.Evidence[i].Ref, "commit:")
		if f := strings.Fields(sha); ok && len(f) > 0 {
			if c := f[0][:min(12, len(f[0]))]; !slices.Contains(commits, c) {
				commits = append(commits, c)
			}
		}
	}
	if items == 0 && len(commits) == 0 {
		return block{}, false
	}
	head := fmt.Sprintf("record: done-when %d of %d ticked", ticked, items)
	if len(commits) > 0 {
		head += "; commits cited, newest first: " + strings.Join(commits[:min(RecordCommits, len(commits))], ", ")
		if n := len(commits) - RecordCommits; n > 0 {
			head += fmt.Sprintf(" and %d older", n)
		}
	}
	if len(open) > 0 {
		head += "; open:"
	}
	return block{head: head, body: strings.Join(open, "\n"), prio: prioDoneWhen, name: "record open lines"}, true
}

// BriefComments is how many of a task's newest comments the brief shows;
// the log holds the rest.
const BriefComments = 3

// commentHead is a comment's line: who wrote it, whom it names and what it
// answers.
func commentHead(c kernel.Comment, label string) string {
	h := fmt.Sprintf("%s %s by %s", label, c.ID, c.By)
	if len(c.Mentions) > 0 {
		h += " @" + strings.Join(c.Mentions, " @")
	}
	if c.ReplyTo != "" {
		h += " re " + c.ReplyTo
	}
	return h + ":"
}

// withNote adds a standing omission that is not a cut: something the read
// leaves out by design, named so the reader knows it exists.
func withNote(r Rendered, note string) Rendered {
	if len(r.Omitted) > 0 {
		r.Text = strings.TrimSuffix(r.Text, "omitted: "+strings.Join(r.Omitted, "; ")+"\n")
	}
	r.Omitted = append(r.Omitted, note)
	sort.Strings(r.Omitted)
	r.Text += "omitted: " + strings.Join(r.Omitted, "; ") + "\n"
	return r
}

func contestBlock(c kernel.Contest) block {
	return block{
		head: fmt.Sprintf("contested %s: %s by %s, built on %s; current is %s",
			c.Section, c.Proposed.ID, c.Proposed.By, c.Base, c.Current),
		body: c.Proposed.Text, prio: prioContest, name: "contest " + c.Proposed.ID,
	}
}

// leaseLine prints absolute times only, so the line is the same whenever it
// is rendered.
func leaseLine(l *kernel.Lease) string {
	switch {
	case l == nil:
		return "lease: none (not ready)"
	case l.State == "claimed":
		line := fmt.Sprintf("lease: claimed by %s, epoch %d, expires %s", l.Holder, l.Epoch, time.Unix(l.Expires, 0).UTC().Format(time.RFC3339))
		if l.Doing != "" {
			line += fmt.Sprintf("; doing since %s: %s", time.Unix(l.DoingAt, 0).UTC().Format(time.RFC3339), l.Doing)
		}
		return line
	default:
		return fmt.Sprintf("lease: ready, priority %d, epoch %d", l.Priority, l.Epoch)
	}
}

func doneLine(t *kernel.Task) string {
	switch {
	case t.Done != nil:
		return fmt.Sprintf("done: verified by %s (%s), checked done-when %s", t.Done.By, t.Done.ID, t.Done.Checked)
	case t.NotDone != "":
		return "done: no; a recorded verdict does not count: " + t.NotDone
	default:
		return "done: no"
	}
}

// reopenedLine says a task was reopened before, by whom and why, naming the
// read that shows each time. A later verdict or edit replaces the done
// line's reason, and this line keeps the earlier miss in sight. Empty when
// the done line already tells all of it, or nothing was reopened.
func reopenedLine(t *kernel.Task) string {
	n := len(t.Reopens) + len(t.Uncloses)
	if n == 0 || n == 1 && t.Done == nil && strings.HasPrefix(t.NotDone, "reopened by ") {
		return ""
	}
	return "reopened before: " + reopenedNote(t) + " (tafereel log -task " + t.ID + " -order reopens)"
}

// reopenedNote is how often t was reopened and the latest reason: a verdict
// revoked, or, where none was, a close taken back.
func reopenedNote(t *kernel.Task) string {
	var parts []string
	if ro := t.LastReopen(); ro != nil {
		parts = append(parts, fmt.Sprintf("%d verdict(s) revoked, last %s's by %s: %s", len(t.Reopens), ro.Verifier, ro.By, oneLine(ro.Text)))
	}
	if u := t.LastUnclose(); u != nil {
		parts = append(parts, fmt.Sprintf("%d close(s) taken back, last by %s: %s", len(t.Uncloses), u.By, oneLine(u.Text)))
	}
	return strings.Join(parts, "; ")
}

// LogMax caps one page of a log.
const LogMax = 2700

// The orders a log can be read in. Newest first is the default, so an agent
// that reads one page sees the latest handoff and evidence.
const (
	LogNewest = "newest" // by time, newest first
	LogOldest = "oldest" // by time, oldest first
	LogByKind = "kind"   // the kinds in LogKinds' order
)

// LogKinds are the kinds of entry; an order naming one reads only that
// kind, newest first.
var LogKinds = []string{"sections", "rejected", "contests", "handoffs", "comments", "questions", "reopens", "evidence"}

// LogOrders lists them, for flags and schemas.
var LogOrders = append([]string{LogNewest, LogOldest, LogByKind}, LogKinds...)

// ValidLogOrder reports whether order names one; "" means newest.
func ValidLogOrder(order string) bool {
	for _, o := range append(LogOrders, "") {
		if order == o {
			return true
		}
	}
	return false
}

// Log is a task's whole record: every version of every section, rejected
// proposals, open contests, every handoff, comment, question and answer, every
// reopen, and every piece of evidence, newest first by default. It is the read a brief points at, never pushed. It comes in pages so
// no one response outgrows the others: a page starts at entry from, holds as
// many whole entries as fit in max (always at least one), and ends by naming
// how many entries remain and the from that reads them. Read page after page
// and nothing is left out. max 0 means one page holds everything.
func Log(t *kernel.Task, l *kernel.Lease, order string, from, max int) Rendered {
	if order == "" {
		order = LogNewest
	}
	head := fmt.Sprintf("task %s · objective %s · filed by %s\n", t.ID, t.Objective, t.FiledBy)
	foot := fmt.Sprintf("%s\n%s\n", leaseLine(l), doneLine(t))
	entries := logEntries(t, order)
	if max > 0 {
		// Room for one entry on a page with every fixed line on it; the 64
		// covers the "earlier pages" and "log continues" lines.
		entries = splitLong(entries, max-len(head)-len(nowLine(t))-len(foot)-footerReserve-64)
	}
	if from < 0 {
		from = 0
	}
	if from > len(entries) {
		from = len(entries)
	}
	var w strings.Builder
	w.WriteString(head)
	w.WriteString(nowLine(t))
	if from > 0 {
		fmt.Fprintf(&w, "(entries 1-%d are on earlier pages)\n", from)
	}
	room := max - w.Len() - len(foot) - footerReserve
	end := from
	for end < len(entries) && (max == 0 || end == from || room >= len(entries[end])) {
		room -= len(entries[end])
		w.WriteString(entries[end])
		end++
	}
	var omitted []string
	if end < len(entries) {
		fmt.Fprintf(&w, "log continues: %d more entries; read again with order %s from %d\n", len(entries)-end, order, end)
		omitted = []string{fmt.Sprintf("log entries %d-%d", end+1, len(entries))}
	}
	w.WriteString(foot)
	return Rendered{Text: Printable(w.String()), Omitted: omitted}
}

// nowLine is the task's current state in one line, on every page, so a
// single page read alone is never an old picture: what is current is never
// paged, only the history of how it got there.
func nowLine(t *kernel.Task) string {
	var parts []string
	for _, name := range sectionOrder(t) {
		parts = append(parts, name+" "+t.Sections[name].Current.ID)
	}
	if n := len(t.Handoffs); n > 0 {
		h := t.Handoffs[n-1]
		parts = append(parts, fmt.Sprintf("latest handoff %s by %s at %d", h.ID, h.By, h.At))
	}
	if n := len(t.Evidence); n > 0 {
		e := t.Evidence[n-1]
		parts = append(parts, fmt.Sprintf("newest evidence %s by %s at %d", e.ID, e.By, e.At))
	}
	if n := len(t.Contested); n > 0 {
		parts = append(parts, fmt.Sprintf("%d open contest(s)", n))
	}
	return "now: " + strings.Join(parts, "; ") + "\n"
}

// splitLong cuts any entry longer than limit into pieces that fit, at a
// line or word break where there is one and never inside a UTF-8 character,
// and marks each later piece as continued, so one huge section version
// cannot make a page outgrow the cap.
func splitLong(entries []string, limit int) []string {
	const mark = "(continued) "
	if limit < 2*len(mark) {
		return entries
	}
	var out []string
	for _, e := range entries {
		prefix := ""
		for len(prefix)+len(e) > limit {
			n := limit - len(prefix) - 1
			if i := strings.LastIndexAny(e[:n], "\n "); i > n/2 {
				n = i + 1
			}
			for n > 0 && !utf8.RuneStart(e[n]) {
				n--
			}
			out = append(out, prefix+e[:n]+"\n")
			e, prefix = e[n:], mark
		}
		out = append(out, prefix+e)
	}
	return out
}

// logEntries is the log's body as whole entries, oldest first within each
// kind, so a page never splits one.
func logEntries(t *kernel.Task, order string) []string {
	type entry struct {
		kind string
		at   int64
		id   string
		text string
	}
	var es []entry
	kind := "sections"
	add := func(at int64, id, format string, a ...any) {
		es = append(es, entry{kind, at, id, fmt.Sprintf(format, a...)})
	}
	for _, name := range sectionOrder(t) {
		s := t.Sections[name]
		for _, v := range append(append([]kernel.Version{}, s.History...), s.Current) {
			mark := ""
			if v.ID == s.Current.ID {
				mark = " (current)"
			}
			add(v.At, v.ID, "## %s version %s by %s at %d%s\n%s\n", name, v.ID, v.By, v.At, mark, v.Text)
		}
	}
	kind = "rejected"
	for _, v := range t.Rejected {
		add(v.At, v.ID, "rejected %s by %s at %d:\n%s\n", v.ID, v.By, v.At, v.Text)
	}
	kind = "contests"
	for _, c := range t.Contested {
		b := contestBlock(c)
		add(c.Proposed.At, c.Proposed.ID, "%s\n%s\n", b.head, b.body)
	}
	kind = "handoffs"
	for i, h := range t.Handoffs {
		add(h.At, h.ID, "handoff %d of %d (%s by %s at %d%s):\n%s\n", i+1, len(t.Handoffs), h.ID, h.By, h.At, reasonNote(h.Reason), h.Text)
	}
	kind = "comments"
	for _, c := range t.Comments {
		add(c.At, c.ID, "%s\n%s\n", strings.TrimSuffix(commentHead(c, "comment"), ":")+fmt.Sprintf(" at %d:", c.At), c.Text)
	}
	kind = "questions"
	for _, q := range t.Questions {
		to := ""
		if q.To != "" {
			to = " to " + q.To
		}
		if q.Check != "" {
			to += ", calling a check defective: " + q.Check
		}
		state := "open"
		if q.Answer != nil {
			state = "answered"
		}
		add(q.At, q.ID, "question Q%d (%s) %s by %s at %d%s:\n%s\n", q.N, state, q.ID, q.By, q.At, to, q.Text)
		if a := q.Answer; a != nil {
			add(a.At, a.ID, "answer to Q%d %s by %s at %d:\n%s\n", q.N, a.ID, a.By, a.At, a.Text)
		}
	}
	kind = "reopens"
	for _, ro := range t.Reopens {
		add(ro.At, ro.ID, "reopened %s by %s at %d, revoking %s's verdict:\n%s\n", ro.ID, ro.By, ro.At, ro.Verifier, ro.Text)
	}
	for _, u := range t.Uncloses {
		add(u.At, u.ID, "reopened %s by %s at %d, taking back the close %s by %s as %s (%s):\n%s\n", u.ID, u.By, u.At, u.Closed.ID, u.Closed.By, u.ClosedAs, oneLine(u.Closed.Text), u.Text)
	}
	kind = "evidence"
	for _, e := range t.Evidence {
		add(e.At, e.ID, "evidence %s by %s at %d%s:\n%s\n", e.ID, e.By, e.At, refNote(e.Ref), e.Text)
	}
	kind = "fenced"
	for _, f := range t.Fenced {
		add(f.At, f.ID, "fenced out %s by %s at %d, not applied: %s\n", f.ID, f.By, f.At, f.Text)
	}
	kind = "held"
	for _, f := range t.Held {
		add(f.At, f.ID, "held back %s by %s, not applied yet: %s\n", f.ID, f.By, f.Text)
	}
	if slices.Contains(LogKinds, order) {
		es = slices.DeleteFunc(es, func(e entry) bool { return e.kind != order })
		order = LogNewest
	}
	if order != LogByKind {
		// By time, ties broken by id, so the order is the same on every read.
		sort.SliceStable(es, func(i, j int) bool {
			if es[i].at != es[j].at {
				return (es[i].at > es[j].at) == (order == LogNewest)
			}
			return (es[i].id > es[j].id) == (order == LogNewest)
		})
	}
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.text
	}
	return out
}

// refNote marks evidence by whether a verifier can check it: a ref names a
// commit or run outside the agent; without one, the text is the agent's own
// account and says so.
func refNote(ref string) string {
	if ref == "" {
		return " (unreferenced: the agent's own account)"
	}
	if strings.HasPrefix(ref, "run:") {
		return " [" + ref + ", not checked by tafereel]"
	}
	return " [" + ref + "]"
}

// FieldsLine is a task's fields on one line, scalars then lists, each in
// name order: "fields: assignee w1 · priority high · labels bug, ui".
func FieldsLine(t *kernel.Task) string {
	var parts []string
	for _, name := range sortedKeys(t.Fields) {
		parts = append(parts, name+" "+t.Fields[name])
	}
	for _, name := range sortedKeys(t.Lists) {
		parts = append(parts, name+" "+strings.Join(t.Lists[name], ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return "fields: " + strings.Join(parts, " · ")
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// importedLine says when the import last wrote to an imported task, so an
// agent can tell minutes-old Linear text from days-old. The import is the
// source section's author. It writes only what changed, so a pass that
// finds the issue unchanged leaves no mark: the time is a floor on how
// fresh the text is, not the last read.
func importedLine(t *kernel.Task) string {
	src := t.Sections["source"]
	if src == nil {
		return ""
	}
	by := src.Current.By
	at := src.Current.At
	later := func(who string, when int64) {
		if who == by && when > at {
			at = when
		}
	}
	for _, s := range t.Sections {
		later(s.Current.By, s.Current.At)
	}
	for _, e := range t.Evidence {
		later(e.By, e.At)
	}
	for _, c := range t.Comments {
		later(c.By, c.At)
	}
	later(t.StatusBy, t.StatusAt)
	return fmt.Sprintf("imported: %s last wrote to it %s, and writes only what changed in Linear",
		by, time.Unix(at, 0).UTC().Format(time.RFC3339))
}

// Age is a duration in seconds as the coarsest whole unit: 45s, 12m, 3h, 2d.
func Age(sec int64) string { return kernel.Age(sec) }

// reasonNote is a handoff's stall reason as the brief shows it.
func reasonNote(reason string) string {
	if reason == "" {
		return ""
	}
	return ", stalled: " + reason
}
