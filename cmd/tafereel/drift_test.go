package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/drift"
	"github.com/justinstimatze/tafereel/internal/kernel"
)

// With no Notion token the report says Notion is not readable, and still
// reads the initiative's projects from Linear (found by name) and compares
// them with the objectives. Nothing is written to either system: the fake
// Linear answers only the two read queries.
func TestDriftWithoutANotionTokenStillComparesLinearAndTafereel(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		switch {
		case strings.Contains(q, "mutation"):
			t.Errorf("drift wrote to Linear: %s", q)
		case strings.Contains(q, "TafereelInitiatives("):
			queries = append(queries, "initiatives")
			io.WriteString(w, `{"data":{"initiatives":{"nodes":[{"id":"i1","slugId":"ab12","name":"Q1 build"}],"pageInfo":{"hasNextPage":false}}}}`)
		case strings.Contains(q, "TafereelInitiativeProjects") && strings.Contains(q, `"i1"`):
			queries = append(queries, "projects")
			io.WriteString(w, `{"data":{"initiative":{"projects":{"nodes":[
				{"id":"p1","slugId":"s1","url":"https://linear.app/acme/project/a-s1","name":"A","status":{"name":"Started","type":"started"},"issues":{"nodes":[{"id":"x"}]}},
				{"id":"p2","slugId":"s2","url":"https://linear.app/acme/project/b-s2","name":"B","archivedAt":null,"issues":{"nodes":[]}}],
				"pageInfo":{"hasNextPage":false}}}}}`)
		case strings.Contains(q, "TafereelProjectsByID") && strings.Contains(q, `"p9"`) && !strings.Contains(q, `"p8"`):
			queries = append(queries, "by-id")
			io.WriteString(w, `{"data":{"projects":{"nodes":[{"id":"p9","slugId":"s9","url":"https://linear.app/acme/project/c-s9","name":"C","status":{"name":"Canceled","type":"canceled"}}],"pageInfo":{"hasNextPage":false}}}}`)
		default:
			t.Errorf("unexpected query: %s", q)
		}
	}))
	defer srv.Close()
	t.Setenv("NOTION_DRIFT_TOKEN", "")
	t.Setenv("LINEAR_API_KEY", "k")
	t.Setenv("TAFEREEL_LINEAR_URL", srv.URL)
	// lin-p9's project left the initiative, canceled, with a task still
	// open under it; lin-p8's left too, with nothing open, so it is only
	// counted and its project is never read.
	objs := map[string]kernel.Objective{"lin-p1": {V: 1, Title: "A"}, "lin-p9": {V: 1, Title: "C"}, "lin-p8": {V: 1, Title: "D"}}
	st := &kernel.State{Tasks: map[string]*kernel.Task{"t1": {ID: "t1", Objective: "lin-p9"}}}
	in := driftInputs(t.Context(), st, objs, "Q1 build", "ws", "dec", "")
	got := drift.Compare(in)
	var lines []string
	for _, f := range got {
		lines = append(lines, f.Kind+": "+f.Subject+": "+f.Detail)
	}
	want := []string{
		drift.Unreadable + ": Notion: Notion not readable: NOTION_DRIFT_TOKEN unset and no -notion-snapshot named",
		drift.NoNotionRef + `: lin-p1: "A"`,
		drift.NotImported + ": B: https://linear.app/acme/project/b-s2: it has no issues, and the import makes objectives from issues",
		drift.RefArchived + `: lin-p9: linear=p9 is canceled and outside the initiative, with 1 tasks open ("C")`,
		drift.OutOfScope + ": 1 objectives: their Linear project is not under the initiative and no workstream row names them; not checked",
	}
	sortFindings := func(xs []string) string {
		ys := append([]string(nil), xs...)
		sort.Strings(ys)
		return strings.Join(ys, "\n")
	}
	if sortFindings(lines) != sortFindings(want) || strings.Join(queries, ",") != "initiatives,projects,by-id" {
		t.Fatalf("findings:\n%s\nqueries %v", strings.Join(lines, "\n"), queries)
	}
}

// With a snapshot named and no token, drift compares the snapshot's
// workstream rows and gives the time they were read; with the snapshot
// stale, the Notion checks are skipped and the rows are not used.
func TestDriftReadsNotionFromASnapshotWhenNoTokenCanBeHad(t *testing.T) {
	t.Setenv("NOTION_DRIFT_TOKEN", "")
	t.Setenv("LINEAR_API_KEY", "")
	taken := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	snap := func(at time.Time) string {
		p := filepath.Join(t.TempDir(), "snap.json")
		body := `{"taken_at":"` + at.Format(time.RFC3339) + `","sources":{"ws":[{"id":"r1","url":"https://n/r1","archived":false,"props":{"Workstream":{"type":"title","text":"Gap Map"}}}],"dec":[]}}`
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	objs := map[string]kernel.Objective{"o1": {V: 1, Title: "O", Refs: map[string]string{"notion": "r1"}}}
	in := driftInputs(t.Context(), st, objs, "", "ws", "dec", snap(taken))
	if in.NotionWhy != "" || len(in.Workstreams) != 1 || in.Workstreams[0].Title != "Gap Map" || in.Decisions != nil || !in.NotionAsOf.Equal(taken) {
		t.Fatalf("from a fresh snapshot: why %q, rows %+v, as of %v", in.NotionWhy, in.Workstreams, in.NotionAsOf)
	}
	for _, f := range drift.Compare(in) {
		if f.Subject == "o1" {
			t.Errorf("o1 names the snapshot's row, yet: %+v", f)
		}
	}
	// A snapshot refreshed now and then is often stale: that is a skip,
	// named on the summary line, never a finding.
	in = driftInputs(t.Context(), st, objs, "", "ws", "dec", snap(taken.Add(-48*time.Hour)))
	if in.Workstreams != nil || !in.NotionSkipped || in.NotionWhy != "Notion skipped (snapshot 50 h old)" {
		t.Errorf("from a stale snapshot: why %q, skipped %v, rows %+v", in.NotionWhy, in.NotionSkipped, in.Workstreams)
	}
	found := drift.Compare(in)
	for _, f := range found {
		if f.Subject == "Notion" || f.Subject == "o1" {
			t.Errorf("a stale snapshot made a finding: %+v", f)
		}
	}
	if line := drift.Summary(found, drift.Skipped(in)); !strings.HasSuffix(line, "Notion skipped (snapshot 50 h old)") {
		t.Errorf("the summary does not name the skip: %q", line)
	}
	if md := drift.Markdown("Drift", found, drift.Skipped(in)); !strings.Contains(md, "Notion skipped (snapshot 50 h old).") {
		t.Errorf("the digest does not name the skip: %s", md)
	}
}
