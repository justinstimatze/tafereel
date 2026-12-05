package drift

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// clean is three sources that agree: every objective names its Notion row
// and Linear project, every row's Linear URL names its project once, the
// fields match, and the one decided decision is cited.
func clean() Inputs {
	return Inputs{
		Objectives: []Objective{
			{ID: "lin-p1", Title: "Onboarding", Refs: map[string]string{"notion": "aaaa-1111"}},
			{ID: "billing", Title: "Billing", Refs: map[string]string{"notion": "bbbb2222", "linear": "p2"}},
		},
		Workstreams: []Workstream{
			{PageID: "aaaa1111", URL: "https://www.notion.so/a", Title: "Onboarding", LinearURL: "https://linear.app/acme/project/onboarding-s1",
				Owner: "Ana", Start: "2027-01-05", End: "2027-02-01", Status: "In progress", Key: "lin-p1"},
			{PageID: "bbbb-2222", URL: "https://www.notion.so/b", Title: "Billing", LinearURL: "https://linear.app/acme/project/billing-s2/overview",
				Owner: "Ben", Status: "Live", Key: "billing"},
		},
		HasKey:    true,
		Decisions: []Decision{{PageID: "dddd-3333", URL: "https://www.notion.so/d", Title: "Price tiers", Status: "Decided"}, {PageID: "eeee", Title: "Open one", Status: "Open"}},
		Projects: []Project{
			{ID: "p1", SlugID: "s1", URL: "https://linear.app/acme/project/onboarding-s1", Name: "Onboarding", Lead: "Ana",
				Start: "2027-01-05", Target: "2027-02-01", Status: "In Progress", StatusType: "started", HasIssues: true},
			{ID: "p2", SlugID: "s2", URL: "https://linear.app/acme/project/billing-s2", Name: "Billing", Lead: "Ben",
				Status: "Completed", StatusType: "completed", HasIssues: true},
		},
		Cited: func(s string) bool { return s == "dddd3333" },
	}
}

// Every kind of disagreement is found, and only it: the clean sources give
// nothing, and each change below gives exactly the finding named.
func TestEachKindOfDriftIsFoundAndCleanSourcesGiveNone(t *testing.T) {
	if got := Compare(clean()); len(got) != 0 {
		t.Fatalf("clean sources: %+v", got)
	}
	// An archived project no objective names is finished work, not drift.
	done := clean()
	done.Projects = append(done.Projects, Project{ID: "p4", SlugID: "s4", Name: "Old", Archived: true})
	if got := Compare(done); len(got) != 0 {
		t.Fatalf("an archived project with no objective: %+v", got)
	}
	cases := []struct {
		kind   string
		change func(*Inputs)
	}{
		{NoNotionRef, func(in *Inputs) { delete(in.Objectives[1].Refs, "notion") }},
		{RefMissing, func(in *Inputs) { in.Objectives[1].Refs["notion"] = "cccc" }},
		{RefArchived, func(in *Inputs) {
			in.Workstreams[1].Archived = true
			in.Workstreams[1].LinearURL = "" // an archived row's own URL is not checked
		}},
		{RefArchived, func(in *Inputs) { in.Projects[1].Archived = true }},
		{RefDuplicate, func(in *Inputs) {
			in.Objectives = append(in.Objectives, Objective{ID: "billing-2", Title: "B", Refs: map[string]string{"notion": "bbbb2222", "linear": "p2x"}})
			in.Projects = append(in.Projects, Project{ID: "p2x", SlugID: "sx", Name: "B", HasIssues: true})
		}},
		{NotImported, func(in *Inputs) { in.Projects = append(in.Projects, Project{ID: "p3", SlugID: "s3", Name: "New"}) }},
		{KeyDuplicate, func(in *Inputs) { in.Workstreams[1].Key = "lin-p1" }},
		{KeyUnavailable, func(in *Inputs) { in.HasKey = false }},
		{LinearURLEmpty, func(in *Inputs) { in.Workstreams[1].LinearURL = " " }},
		{LinearURLBad, func(in *Inputs) { in.Workstreams[1].LinearURL = "https://example.com/project/billing-s2" }},
		{LinearURLReused, func(in *Inputs) {
			in.Workstreams = append(in.Workstreams, Workstream{PageID: "ffff", Title: "Billing", LinearURL: "https://linear.app/acme/project/billing-s2",
				Owner: "Ben", Status: "Live"})
		}},
		{LinearURLUnknown, func(in *Inputs) { in.Workstreams[1].LinearURL = "https://linear.app/acme/project/billing-s9" }},
		{FieldDiffers, func(in *Inputs) { in.Workstreams[0].Start = "2027-01-06" }},
		{FieldDiffers, func(in *Inputs) { in.Workstreams[0].End = "" }},
		{FieldDiffers, func(in *Inputs) { in.Workstreams[0].Owner = "Cy" }},
		{FieldDiffers, func(in *Inputs) { in.Workstreams[0].Status = "Live" }},
		{Uncited, func(in *Inputs) { in.Cited = func(string) bool { return false } }},
	}
	// A workstream's name is its own label, not a copy of the project's, so
	// two names that differ are not drift.
	in := clean()
	in.Workstreams[0].Title = "Onboarding v2"
	if got := Compare(in); len(got) != 0 {
		t.Errorf("a workstream named apart from its project: %+v", got)
	}
	// A linear ref naming no project also leaves the project it named
	// before with no objective.
	in = clean()
	in.Objectives[1].Refs["linear"] = "p9"
	if got := Compare(in); len(got) != 2 || got[0].Kind != RefMissing || got[1].Kind != NotImported {
		t.Errorf("a linear ref to no project: %+v", got)
	}
	// Objectives that mirror nothing under the initiative are one line, not
	// one finding each; a canceled project counts as gone, like an
	// archived one.
	in = clean()
	in.Objectives = append(in.Objectives, Objective{ID: "lin-elsewhere", Title: "Elsewhere"}, Objective{ID: "chat", Title: "Chat"})
	if got := Compare(in); len(got) != 1 || got[0].Kind != OutOfScope || got[0].Subject != "2 objectives" {
		t.Errorf("objectives outside the initiative: %+v", got)
	}
	in = clean()
	in.Projects[1].StatusType = "canceled"
	in.Workstreams[1].Status = "" // its status no longer compared
	if got := Compare(in); len(got) != 1 || got[0].Kind != RefArchived || !strings.Contains(got[0].Detail, "canceled") {
		t.Errorf("an objective naming a canceled project: %+v", got)
	}
	in = clean()
	in.Projects = append(in.Projects, Project{ID: "p5", SlugID: "s5", Name: "Dropped", StatusType: "canceled", HasIssues: true})
	if got := Compare(in); len(got) != 0 {
		t.Errorf("a canceled project with no objective: %+v", got)
	}
	// An objective outside the initiative whose project Linear canceled,
	// with work still open, is reported; with none open it is counted.
	in = clean()
	in.Objectives = append(in.Objectives, Objective{ID: "lin-gone", Title: "Merged away", Open: 3}, Objective{ID: "lin-old", Title: "Old", Open: 0},
		Objective{ID: "lin-moved", Title: "Under another initiative", Open: 2})
	in.Elsewhere = []Project{{ID: "gone", Name: "Merged away", StatusType: "canceled"}, {ID: "old", Name: "Old", Archived: true},
		{ID: "moved", Name: "Under another initiative", StatusType: "started"}}
	if got := Compare(in); len(got) != 2 || got[0].Kind != RefArchived || got[0].Subject != "lin-gone" || !strings.Contains(got[0].Detail, "3 tasks open") || got[1].Kind != OutOfScope || got[1].Subject != "2 objectives" {
		t.Errorf("objectives whose project left the initiative: %+v", got)
	}
	// With Linear unreadable nothing can be scoped, so every objective is
	// checked.
	in = clean()
	in.Projects, in.LinearWhy = nil, "Linear not readable"
	in.Objectives = append(in.Objectives, Objective{ID: "chat", Title: "Chat"})
	if got := Compare(in); len(got) != 2 || got[1].Kind != NoNotionRef {
		t.Errorf("unscoped with Linear unreadable: %+v", got)
	}
	for _, c := range cases {
		in := clean()
		c.change(&in)
		got := Compare(in)
		want := []string{c.kind}
		var kinds []string
		for _, f := range got {
			kinds = append(kinds, f.Kind)
		}
		if strings.Join(kinds, "|") != strings.Join(want, "|") {
			t.Errorf("want %q, got %+v", want, got)
		}
	}
}

// A source that cannot be read is named, and the rest still runs: with
// Notion unreadable the Linear and tafereel findings still come.
func TestAnUnreadableSourceIsNamedAndTheRestStillRuns(t *testing.T) {
	in := clean()
	in.Workstreams, in.Decisions, in.NotionWhy = nil, nil, "Notion not readable: NOTION_DRIFT_TOKEN unset"
	in.Projects = append(in.Projects, Project{ID: "p3", SlugID: "s3", Name: "New"})
	got := Compare(in)
	if len(got) != 2 || got[0].Kind != Unreadable || got[0].Detail != in.NotionWhy || got[1].Kind != NotImported || !strings.Contains(got[1].Detail, "no issues") {
		t.Fatalf("findings: %+v", got)
	}
	if s := Summary(got, ""); !strings.Contains(s, "1 source not readable") || !strings.Contains(s, "1 Linear project with no objective") {
		t.Fatalf("summary: %q", s)
	}
	if md := Markdown("Drift", got, ""); !strings.Contains(md, "## source not readable") || !strings.Contains(md, "NOTION_DRIFT_TOKEN unset") {
		t.Fatalf("digest: %s", md)
	}
	// Linear unreadable: the Notion and tafereel findings still come.
	in = clean()
	in.Projects, in.LinearWhy = nil, "Linear not readable: LINEAR_API_KEY unset"
	in.Workstreams[1].LinearURL = ""
	got = Compare(in)
	if len(got) != 2 || got[0].Kind != Unreadable || got[0].Detail != in.LinearWhy || got[1].Kind != LinearURLEmpty {
		t.Fatalf("with Linear unreadable: %+v", got)
	}
}

// The Notion client reads every page of a data source with the 2025-09-03
// version header, through the data_sources path, and flattens each
// property kind the report reads.
func TestTheNotionClientReadsEveryPageOfADataSource(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v1/data_sources/ds1/query" || r.Header.Get("Notion-Version") != "2025-09-03" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, `{"code":"bad","message":"wrong request"}`, 400)
			return
		}
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		if body["start_cursor"] == nil {
			io.WriteString(w, `{"results":[{"id":"r1","url":"https://www.notion.so/r1","properties":{
				"Workstream":{"type":"title","title":[{"plain_text":"On"},{"plain_text":"boarding"}]},
				"Linear project":{"type":"url","url":"https://linear.app/acme/project/onboarding-s1"},
				"Owner (E2E)":{"type":"people","people":[{"name":"Ana"}]},
				"Dates":{"type":"date","date":{"start":"2027-01-05","end":"2027-02-01"}},
				"Status":{"type":"status","status":{"name":"In progress"}},
				"Objective key":{"type":"rich_text","rich_text":[{"plain_text":"lin-p1"}]}}}],
				"has_more":true,"next_cursor":"c2"}`)
			return
		}
		io.WriteString(w, `{"results":[{"id":"r2","in_trash":true,"properties":{"Workstream":{"type":"title","title":[{"plain_text":"Gone"}]}}}],"has_more":false,"next_cursor":null}`)
	}))
	defer srv.Close()
	pages, err := (&Notion{URL: srv.URL, Token: "tok"}).Query(t.Context(), "collection://ds1")
	if err != nil || calls != 2 || len(pages) != 2 {
		t.Fatalf("%d pages in %d calls: %v", len(pages), calls, err)
	}
	rows, hasKey := Workstreams(pages, DefaultColumns)
	w := rows[0]
	if !hasKey || w.Title != "Onboarding" || w.Owner != "Ana" || w.Start != "2027-01-05" || w.End != "2027-02-01" || w.Status != "In progress" || w.Key != "lin-p1" || w.LinearURL == "" {
		t.Fatalf("row: %+v (key column %v)", w, hasKey)
	}
	if !rows[1].Archived {
		t.Fatal("a page in the trash read as live")
	}
	if _, err := (&Notion{URL: srv.URL, Token: "wrong"}).Query(t.Context(), "ds1"); err == nil || !strings.Contains(err.Error(), "wrong request") {
		t.Fatalf("a refused query: %v", err)
	}
}

func TestProjectSlugIsTheLastPartOfTheProjectPath(t *testing.T) {
	for raw, want := range map[string]string{
		"https://linear.app/acme/project/billing-s2":                 "s2",
		"https://linear.app/acme/project/q1-launch-plan-9f8e/issues": "9f8e",
		"https://linear.app/acme/issue/ENG-1":                        "",
		"not a url":                                                  "",
	} {
		got, ok := ProjectSlug(raw)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", raw, got, ok, want)
		}
	}
}

// A snapshot written in the documented shape reads as the API's rows would,
// whatever form its data source ids take; one that is stale, has no
// taken_at, carries a field the shape does not name, or lacks a source is
// refused with the reason, and a source with no rows is not an error.
func TestASnapshotReadsAsTheAPIWouldAndABadOneIsRefusedWithItsReason(t *testing.T) {
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	write := func(body string) string {
		p := filepath.Join(t.TempDir(), "snap.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := `{"taken_at":"2026-12-02T14:00:00Z","sources":{
	  "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d":[{"id":"r1","url":"https://n/r1","archived":false,"props":{
	    "Workstream":{"type":"title","text":"Gap Map"},
	    "Linear project":{"type":"url","text":"https://linear.app/acme/project/a-s1"},
	    "Dates":{"type":"date","text":"2026-12-01","start":"2026-12-01","end":"2027-01-29"}}}],
	  "1b2c3d4e5f6a4b7c8d9e0f1a2b3c4d5e":[]}}`
	s, err := LoadSnapshot(write(good), now, SnapshotMaxAge)
	if err != nil {
		t.Fatal(err)
	}
	pages, err := s.Query(t.Context(), "collection://0a1b2c3d4e5f4a6b8c7d9e0f1a2b3c4d")
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := Workstreams(pages, DefaultColumns)
	if len(rows) != 1 || rows[0].Title != "Gap Map" || rows[0].LinearURL != "https://linear.app/acme/project/a-s1" || rows[0].Start != "2026-12-01" || rows[0].End != "2027-01-29" {
		t.Errorf("workstream rows from a snapshot: %+v", rows)
	}
	if pages, err := s.Query(t.Context(), "1b2c3d4e-5f6a-4b7c-8d9e-0f1a2b3c4d5e"); err != nil || len(pages) != 0 {
		t.Errorf("a source with no rows: %v, %v", pages, err)
	}
	if _, err := s.Query(t.Context(), "2c3d4e5f-6a7b-4c8d-9e0f-1a2b3c4d5e6f"); err == nil || !strings.Contains(err.Error(), "no rows for data source") {
		t.Errorf("a source the snapshot lacks: %v", err)
	}
	for name, c := range map[string]struct{ body, says string }{
		"stale":         {strings.Replace(good, "2026-12-02T14", "2026-11-30T14", 1), "ago, more than"},
		"no taken_at":   {strings.Replace(good, `"taken_at":"2026-12-02T14:00:00Z",`, "", 1), "no taken_at"},
		"unknown field": {strings.Replace(good, `"archived":false`, `"archived":false,"in_trash":false`, 1), "unknown field"},
		"not json":      {good[:40], "snapshot"},
	} {
		if _, err := LoadSnapshot(write(c.body), now, SnapshotMaxAge); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
