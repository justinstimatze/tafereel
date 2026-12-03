package view

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// FleetMax caps the fleet view, in bytes.
const FleetMax = 2700

// Fleet is what a person reads to see who is coordinating what: for each
// agent active in the window ending at now, how many events it wrote, on how
// many tasks, under how many objectives, and how many tasks it filed and
// handed off. Widest first, so an agent that has become a coordinator
// without being appointed one is at the top rather than found afterwards.
func Fleet(st *kernel.State, now, window int64, max int) Rendered {
	type agg struct {
		agent               string
		events, filed, hoff int
		tasks, objs         map[string]bool
		last                int64
	}
	by := map[string]*agg{}
	for _, a := range st.Activity {
		if a.At > now || a.At < now-window {
			continue
		}
		g := by[a.Agent]
		if g == nil {
			g = &agg{agent: a.Agent, tasks: map[string]bool{}, objs: map[string]bool{}}
			by[a.Agent] = g
		}
		g.events++
		g.tasks[a.Task] = true
		if t := st.Tasks[a.Task]; t != nil {
			g.objs[t.Objective] = true
		}
		switch a.Kind {
		case kernel.KindFile:
			g.filed++
		case kernel.KindHandoff:
			g.hoff++
		}
		if a.At > g.last {
			g.last = a.At
		}
	}
	rows := make([]*agg, 0, len(by))
	for _, g := range by {
		rows = append(rows, g)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if len(a.tasks) != len(b.tasks) {
			return len(a.tasks) > len(b.tasks)
		}
		if len(a.objs) != len(b.objs) {
			return len(a.objs) > len(b.objs)
		}
		return a.agent < b.agent
	})
	blocks := []block{{head: fmt.Sprintf("tafereel fleet: %d agents active in the %s to %s; widest first",
		len(rows), dur(window), time.Unix(now, 0).UTC().Format("2006-01-02 15:04Z"))}}
	for i, g := range rows {
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %d events on %d tasks under %d objectives", g.agent, g.events, len(g.tasks), len(g.objs))
		if g.filed > 0 || g.hoff > 0 {
			fmt.Fprintf(&b, " (%d filed, %d handed off)", g.filed, g.hoff)
		}
		fmt.Fprintf(&b, "; last %s", time.Unix(g.last, 0).UTC().Format("15:04Z"))
		blocks = append(blocks, block{head: b.String(), prio: i, group: "agents"})
	}
	return assemble(blocks, max, "")
}

func dur(s int64) string {
	if s%3600 == 0 {
		return fmt.Sprintf("%dh", s/3600)
	}
	return (time.Duration(s) * time.Second).String()
}
