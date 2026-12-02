// Package view renders folded state for an agent to read: capped,
// deterministic, stable sections first. The same state renders to the same
// bytes for every agent, so what tafereel injects can sit in a cached prompt prefix.
// Nothing here reads the clock or prints a relative time.
package view

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Caps, in bytes. Rendered text measured 2.7 to 2.9 bytes per token with the
// claude-opus-5-5 tokenizer (`make tokens`), so 2700 bytes keeps a
// brief, and a diff that falls back to one, under 1k tokens.
const (
	BriefMax = 2700
	DiffMax  = 2700
	PulseMax = 1500

	footerReserve = 300 // room kept for the omitted line
	minBody       = 80  // below this a cut body is dropped rather than shown as a stub
)

// Rendered is what a read returns: the text to show, and what it left out.
// Omitted is empty exactly when nothing was cut.
type Rendered struct {
	Text    string   `json:"text"`
	Omitted []string `json:"omitted,omitempty"`
}

// block is one unit of output. Head is the always-shown line unless the block
// is droppable; Body is cut to fit. Blocks display in slice order, stable
// sections first. Budget goes out by prio instead, so a long spec cannot
// starve the Done-when or the latest handoff.
type block struct {
	head  string
	body  string
	prio  int
	name  string // how omitted names a cut body
	group string // droppable blocks: omitted reports "<group> k of n not shown"
	// optional drops the head with the body when none of the body fits, so
	// a reader never sees a heading over nothing.
	optional bool
	// floor is how much of the body is set aside before any block is
	// served, so blocks served earlier are cut first and this one keeps at
	// least its start.
	floor int
}

func assemble(blocks []block, max int, tail string) Rendered {
	remaining := max - footerReserve - len(tail)
	reserved := make([]int, len(blocks))
	for i, b := range blocks {
		if b.group == "" && !b.optional {
			remaining -= len(b.head) + 1
		}
		if b.floor > 0 && b.body != "" {
			reserved[i] = min(b.floor, len(b.body)+1)
			remaining -= reserved[i]
		}
	}
	shown := make([]string, len(blocks))
	keep := make([]bool, len(blocks))
	order := make([]int, len(blocks))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return blocks[order[a]].prio < blocks[order[b]].prio })
	var omitted []string
	groupTotal, groupCut := map[string]int{}, map[string]int{}
	for _, i := range order {
		b := blocks[i]
		remaining += reserved[i]
		cost := 0
		if b.group != "" {
			groupTotal[b.group]++
		}
		if b.group != "" || b.optional {
			cost = len(b.head) + 1
		}
		full := len(b.body)
		if full > 0 {
			full++ // its newline
		}
		switch {
		case cost+full <= remaining:
			shown[i], keep[i] = b.body, true
			remaining -= cost + full
		case remaining-cost-1 >= minBody:
			cut := cutAt(b.body, remaining-cost-1)
			shown[i], keep[i] = cut, true
			remaining -= cost + len(cut) + 1
			omitted = append(omitted, fmt.Sprintf("%s: %d of %d bytes", b.name, len(cut), len(b.body)))
		case b.group != "":
			groupCut[b.group]++
		default:
			keep[i] = !b.optional
			if b.body != "" {
				omitted = append(omitted, fmt.Sprintf("%s: 0 of %d bytes", b.name, len(b.body)))
			}
		}
	}
	var groups []string
	for g := range groupCut {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		omitted = append(omitted, fmt.Sprintf("%s: %d of %d not shown", g, groupCut[g], groupTotal[g]))
	}
	sort.Strings(omitted)
	var w strings.Builder
	for i, b := range blocks {
		if !keep[i] {
			continue
		}
		w.WriteString(Printable(b.head))
		w.WriteByte('\n')
		if shown[i] != "" {
			w.WriteString(bodyText(shown[i]))
			w.WriteByte('\n')
		}
	}
	w.WriteString(tail)
	if len(omitted) > 0 {
		w.WriteString("omitted: " + strings.Join(omitted, "; ") + "\n")
	}
	return Rendered{Text: w.String(), Omitted: omitted}
}

// cutAt shortens s to at most n bytes without splitting a rune, and marks the
// cut so a reader cannot mistake it for the end.
func cutAt(s string, n int) string {
	const mark = " […]"
	n -= len(mark)
	if n <= 0 {
		return ""
	}
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimRight(s[:n], " \n") + mark
}

// Stamp ends a non-empty view with the tip hash it was read from, so two
// agents comparing notes can tell whether they saw the same workspace. An
// empty view stays empty: an unchanged pulse must still print nothing.
func Stamp(text, tip string) string {
	text = Printable(text)
	if text == "" || tip == "" {
		return text
	}
	if len(tip) > 12 {
		tip = tip[:12]
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + "tip " + tip + "\n"
}
