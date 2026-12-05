package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/drift"
	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/linear"
)

// driftInputs reads what the drift report compares. A source that cannot
// be read (no token, no initiative named, an API error) is reported by
// drift.Compare as not readable, and the rest still runs.
func driftInputs(ctx context.Context, st *kernel.State, objs map[string]kernel.Objective, initiative, workstreams, decisions, snapshot string) drift.Inputs {
	var in drift.Inputs
	ids := make([]string, 0, len(objs))
	for id := range objs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	open := map[string]int{}
	for _, t := range st.Tasks {
		if t.Done == nil && t.Closed == nil {
			open[t.Objective]++
		}
	}
	for _, id := range ids {
		in.Objectives = append(in.Objectives, drift.Objective{ID: id, Title: objs[id].Title, Refs: objs[id].Refs, Open: open[id]})
	}
	in.Cited = citedIn(st)

	// Rows come from a snapshot file when one is named, else from the API.
	var n interface {
		Query(context.Context, string) ([]drift.Page, error)
	}
	tok := os.Getenv("NOTION_DRIFT_TOKEN")
	switch {
	case snapshot != "":
		s, err := drift.LoadSnapshot(snapshot, time.Now(), drift.SnapshotMaxAge)
		var stale *drift.StaleError
		if errors.As(err, &stale) {
			in.NotionWhy = fmt.Sprintf("Notion skipped (snapshot %d h old)", int(stale.Age.Hours()))
			in.NotionSkipped = true
			break
		}
		if err != nil {
			in.NotionWhy = "Notion not readable: " + err.Error()
			break
		}
		n, in.NotionAsOf = s, s.TakenAt
	case tok == "":
		in.NotionWhy = "Notion not readable: NOTION_DRIFT_TOKEN unset and no -notion-snapshot named"
	default:
		n = &drift.Notion{URL: endpoint("TAFEREEL_NOTION_URL", ""), Token: tok}
	}
	switch {
	case n == nil:
	case workstreams == "":
		in.NotionWhy = "Notion not readable: no -notion-workstreams named"
	default:
		pages, err := n.Query(ctx, workstreams)
		if err != nil {
			in.NotionWhy = "Notion not readable: " + err.Error()
			break
		}
		in.Workstreams, in.HasKey = drift.Workstreams(pages, drift.DefaultColumns)
		if decisions != "" {
			pages, err := n.Query(ctx, decisions)
			if err != nil {
				in.Workstreams, in.NotionWhy = nil, "Notion not readable: "+err.Error()
				break
			}
			in.Decisions = drift.Decisions(pages, drift.DefaultColumns)
		}
	}

	switch key := os.Getenv("LINEAR_API_KEY"); {
	case key == "":
		in.LinearWhy = "Linear not readable: LINEAR_API_KEY unset"
	case initiative == "":
		in.LinearWhy = "Linear not readable: no -initiative named"
	default:
		c := &linear.Client{URL: endpoint("TAFEREEL_LINEAR_URL", ""), Key: key}
		ps, err := c.InitiativeProjects(ctx, initiative)
		if err != nil {
			in.LinearWhy = "Linear not readable: " + err.Error()
			break
		}
		in.Projects = []drift.Project{}
		under := map[string]bool{}
		for _, p := range ps {
			under[p.ID] = true
			in.Projects = append(in.Projects, drift.Project{ID: p.ID, SlugID: p.SlugID, URL: p.URL, Name: p.Name, Lead: p.Lead,
				Start: p.Start, Target: p.Target, Status: p.Status, StatusType: p.StatusType, Archived: p.Archived, HasIssues: p.HasIssues})
		}
		// The projects of objectives with open work outside the initiative,
		// read in one query, so one Linear finished with is still reported.
		var away []string
		for _, o := range in.Objectives {
			l := o.Refs["linear"]
			if l == "" && strings.HasPrefix(o.ID, "lin-") {
				l = strings.TrimPrefix(o.ID, "lin-")
			}
			if l != "" && !under[l] && o.Open > 0 {
				away = append(away, l)
			}
		}
		if len(away) > 0 {
			// On an error these objectives are only counted as outside the
			// initiative, as they were before this read.
			if es, err := c.ProjectsByID(ctx, away); err == nil {
				for _, p := range es {
					in.Elsewhere = append(in.Elsewhere, drift.Project{ID: p.ID, SlugID: p.SlugID, URL: p.URL, Name: p.Name,
						Status: p.Status, StatusType: p.StatusType, Archived: p.Archived})
				}
			}
		}
	}
	return in
}

// citedIn reports whether any task's sections, evidence, comments or links
// mention s, ignoring case.
func citedIn(st *kernel.State) func(string) bool {
	var b strings.Builder
	for _, t := range st.Tasks {
		for _, sec := range t.Sections {
			b.WriteString(sec.Current.Text)
			b.WriteByte('\n')
		}
		for _, e := range t.Evidence {
			b.WriteString(e.Text + " " + e.Ref + "\n")
		}
		for _, c := range t.Comments {
			b.WriteString(c.Text)
			b.WriteByte('\n')
		}
		b.WriteString(t.Fields["links"])
		b.WriteByte('\n')
	}
	corpus := strings.ToLower(b.String())
	return func(s string) bool { return s != "" && strings.Contains(corpus, strings.ToLower(s)) }
}
