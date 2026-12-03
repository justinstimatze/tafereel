package view

import (
	"fmt"
	"sort"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Cursor is what one agent last read of one task: enough to say, next time,
// exactly what moved. Entries are kept by id: the fold orders events
// causally, so a late-arriving event can land before ones already read, and a
// count would miss it.
type Cursor struct {
	Sections  map[string]string `json:"sections"` // section -> current version id
	Entries   []string          `json:"entries"`  // evidence and handoff ids, sorted
	Contested []string          `json:"contested,omitempty"`
	Lease     string            `json:"lease,omitempty"` // lease or marker oid
	Done      string            `json:"done,omitempty"`  // done line as rendered
}

// CursorOf records the state a read just showed.
func CursorOf(t *kernel.Task, l *kernel.Lease) Cursor {
	c := Cursor{Sections: map[string]string{}, Done: doneLine(t)}
	for name, s := range t.Sections {
		c.Sections[name] = s.Current.ID
	}
	for _, e := range t.Evidence {
		c.Entries = append(c.Entries, e.ID)
	}
	for _, e := range t.Handoffs {
		c.Entries = append(c.Entries, e.ID)
	}
	for _, e := range t.Comments {
		c.Entries = append(c.Entries, e.ID)
	}
	sort.Strings(c.Entries)
	for _, x := range t.Contested {
		c.Contested = append(c.Contested, x.Proposed.ID)
	}
	sort.Strings(c.Contested)
	if l != nil {
		c.Lease = l.OID
	}
	return c
}

// Diff is what moved on a task since the cursor: changed sections with their
// new text, new contests and the ones settled, lease and verdict changes, and
// new handoffs and evidence. It renders nothing at all when nothing moved, so
// an unchanged task costs no tokens. With no cursor it is the brief.
func Diff(t *kernel.Task, l *kernel.Lease, since *Cursor, max int) Rendered {
	if since == nil {
		return Brief(t, l, max)
	}
	now := CursorOf(t, l)
	blocks := []block{{head: "task " + t.ID + ": changed since your last read"}}
	moved := false
	for _, name := range sectionOrder(t) {
		cur := t.Sections[name].Current
		was, ok := since.Sections[name]
		if ok && was == cur.ID {
			continue
		}
		moved = true
		from := "new section"
		if ok {
			from = "was " + was
		}
		blocks = append(blocks, block{
			head: fmt.Sprintf("## %s now %s by %s (%s)", name, cur.ID, cur.By, from),
			body: cur.Text, prio: sectionPrio(name), name: "section " + name,
		})
	}
	if now.Lease != since.Lease {
		moved = true
		blocks = append(blocks, block{head: leaseLine(l)})
	}
	if now.Done != since.Done {
		moved = true
		blocks = append(blocks, block{head: now.Done})
	}
	wasContested := set(since.Contested)
	for _, c := range t.Contested {
		if !wasContested[c.Proposed.ID] {
			moved = true
			blocks = append(blocks, contestBlock(c))
		}
	}
	isContested := set(now.Contested)
	var settled []string
	for _, id := range since.Contested {
		if !isContested[id] {
			settled = append(settled, id)
		}
	}
	if len(settled) > 0 {
		moved = true
		blocks = append(blocks, block{head: fmt.Sprintf("contests settled: %v", settled)})
	}
	seen := set(since.Entries)
	for i, h := range t.Handoffs {
		if !seen[h.ID] {
			moved = true
			blocks = append(blocks, block{
				head: fmt.Sprintf("new handoff %d of %d (%s by %s):", i+1, len(t.Handoffs), h.ID, h.By),
				body: h.Text, prio: prioHandoff, name: "handoff " + h.ID,
			})
		}
	}
	for i := len(t.Comments) - 1; i >= 0; i-- {
		c := t.Comments[i]
		if !seen[c.ID] {
			moved = true
			blocks = append(blocks, block{head: commentHead(c, "new comment"), body: c.Text, prio: prioComment, group: "new comments"})
		}
	}
	for i := len(t.Evidence) - 1; i >= 0; i-- {
		e := t.Evidence[i]
		if !seen[e.ID] {
			moved = true
			blocks = append(blocks, block{
				head: fmt.Sprintf("new evidence %s by %s:", e.ID, e.By),
				body: e.Text, prio: prioEvidence, group: "new evidence",
			})
		}
	}
	if !moved {
		return Rendered{}
	}
	return assemble(blocks, max, "")
}

func set(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}
