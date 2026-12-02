package view

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

func exportFixture() (*kernel.State, map[string]kernel.Objective, []kernel.Lease) {
	evs := fixture()
	for _, id := range []string{"t2", "t3", "t4"} {
		evs = append(evs, ev("file", "alice", 200, kernel.Event{Task: id, Objective: "o1", Sections: map[string]string{"spec": id}}))
	}
	evs = append(evs, ev("file", "alice", 50, kernel.Event{Task: "t5", Objective: "o2", Sections: map[string]string{"spec": "old"}}))
	st := kernel.Fold(evs)
	st.Tip = "abc"
	st.Tasks["t4"].Done = &kernel.Verdict{ID: "v1", By: "vera", At: 300, Checked: "x"}
	objs := map[string]kernel.Objective{"o1": {Title: "Fast widget", Budget: 10}, "o2": {Title: "Old"}}
	leases := []kernel.Lease{
		{Task: "t1", State: "claimed", Holder: "bob", Expires: 1700000300, Priority: 1},
		{Task: "t2", State: "ready", Priority: 5},
		{Task: "t3", State: "ready", Priority: 9},
	}
	return st, objs, leases
}

// An export joins each task's lease into it, so an agent building a view
// never joins refs itself: claimed tasks first, then ready by priority, then
// open, then done; lists are empty, never null.
func TestExportJoinsLeaseStateIntoEachTask(t *testing.T) {
	st, objs, leases := exportFixture()
	ex := ExportOf(st, objs, leases, Filter{})
	var order, status []string
	for _, x := range ex.Tasks {
		order, status = append(order, x.ID), append(status, x.Status)
	}
	if got := strings.Join(order, " "); got != "t1 t3 t2 t5 t4" {
		t.Fatalf("order %s", got)
	}
	if got := strings.Join(status, " "); got != "claimed ready ready open done" {
		t.Fatalf("status %s", got)
	}
	if t1 := ex.Tasks[0]; t1.Holder != "bob" || t1.Expires != 1700000300 || t1.Sections[0].Name != "spec" || t1.Sections[0].Versions != 2 || len(t1.Contested) != 1 {
		t.Fatalf("t1 %+v", t1)
	}
	if ex.Schema != ExportSchema || ex.Tip != "abc" {
		t.Fatalf("schema %q tip %q", ex.Schema, ex.Tip)
	}
	if o := ex.Objectives[0]; o.ID != "o1" || o.Tasks != 4 || o.Done != 1 || o.Budget != 10 {
		t.Fatalf("objective %+v", o)
	}
	b, _ := json.Marshal(ex)
	if strings.Contains(string(b), "null") {
		t.Fatalf("export carries a null: %s", b)
	}
}

// The same events, folded in any order with leases listed in any order,
// export byte-identical JSON.
func TestExportIsDeterministicInTheEvents(t *testing.T) {
	st, objs, leases := exportFixture()
	evs := fixture()
	st.Tasks["t1"] = kernel.Fold(evs).Tasks["t1"]
	want, _ := json.Marshal(ExportOf(st, objs, leases, Filter{}))
	for i := 0; i < 20; i++ {
		shuffled := append([]kernel.Recorded{}, evs...)
		rand.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		st.Tasks["t1"] = kernel.Fold(shuffled).Tasks["t1"]
		rand.Shuffle(len(leases), func(a, b int) { leases[a], leases[b] = leases[b], leases[a] })
		if got, _ := json.Marshal(ExportOf(st, objs, leases, Filter{})); string(got) != string(want) {
			t.Fatalf("export differs with event order:\n%s\n%s", got, want)
		}
	}
}

// Filters narrow by objective, status, task and time; the limit says how
// many it left out. Done since a date is what shipped in that window.
func TestExportFiltersAndCountsWhatTheLimitLeftOut(t *testing.T) {
	st, objs, leases := exportFixture()
	if ex := ExportOf(st, objs, leases, Filter{Status: "done", Since: 250}); len(ex.Tasks) != 1 || ex.Tasks[0].ID != "t4" {
		t.Fatalf("done since 250: %+v", ex.Tasks)
	}
	if ex := ExportOf(st, objs, leases, Filter{Since: 100}); len(ex.Tasks) != 4 {
		t.Fatalf("since 100 kept %d, want 4 (t5 last moved at 50)", len(ex.Tasks))
	}
	if ex := ExportOf(st, objs, leases, Filter{Objective: "o2"}); len(ex.Tasks) != 1 || ex.Tasks[0].ID != "t5" {
		t.Fatalf("objective o2: %+v", ex.Tasks)
	}
	if ex := ExportOf(st, objs, leases, Filter{Tasks: []string{"t2", "t5"}}); len(ex.Tasks) != 2 {
		t.Fatalf("tasks: %+v", ex.Tasks)
	}
	if ex := ExportOf(st, objs, leases, Filter{Limit: 2}); len(ex.Tasks) != 2 || ex.Omitted != 3 {
		t.Fatalf("limit 2: %d tasks, omitted %d", len(ex.Tasks), ex.Omitted)
	}
}

// docs/export.schema.json names every field the export carries, at every
// level, and no field it does not, so an agent reading the schema builds on
// exactly what arrives.
func TestExportSchemaNamesEveryField(t *testing.T) {
	b, err := os.ReadFile("../../docs/export.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	if schema["$id"] != ExportSchema {
		t.Fatalf("schema $id %v, want %s", schema["$id"], ExportSchema)
	}
	defs, _ := schema["$defs"].(map[string]any)
	var check func(path string, node map[string]any, typ reflect.Type)
	check = func(path string, node map[string]any, typ reflect.Type) {
		if ref, ok := node["$ref"].(string); ok {
			node, _ = defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		}
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
			if items, ok := node["items"].(map[string]any); ok {
				node = items
				if ref, ok := node["$ref"].(string); ok {
					node, _ = defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
				}
			}
		}
		if typ.Kind() != reflect.Struct {
			return
		}
		props, _ := node["properties"].(map[string]any)
		seen := map[string]bool{}
		for i := 0; i < typ.NumField(); i++ {
			name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
			if name == "" || name == "-" {
				continue
			}
			seen[name] = true
			p, ok := props[name].(map[string]any)
			if !ok {
				t.Errorf("%s.%s is exported but not in the schema", path, name)
				continue
			}
			if d, _ := p["description"].(string); d == "" {
				t.Errorf("%s.%s has no description in the schema", path, name)
			}
			check(path+"."+name, p, typ.Field(i).Type)
		}
		for name := range props {
			if !seen[name] {
				t.Errorf("%s.%s is in the schema but not exported", path, name)
			}
		}
	}
	check("export", schema, reflect.TypeOf(Export{}))
}

// A task closed after a verdict reads as closed: the close is the later,
// deliberate word on it.
func TestExportShowsAClosedTaskAsClosedEvenWithAVerdict(t *testing.T) {
	st, objs, leases := exportFixture()
	st.Tasks["t4"].Closed = &kernel.Entry{ID: "c1", By: "pat", At: 400, Text: "shipped elsewhere"}
	for _, x := range ExportOf(st, objs, leases, Filter{}).Tasks {
		if x.ID == "t4" && x.Status != "closed" {
			t.Fatalf("t4 is %s", x.Status)
		}
	}
}

// Finished work comes newest first, so a limit on "done since" keeps the
// latest shipped tasks and cuts the oldest.
func TestExportCapKeepsTheNewestFinishedWork(t *testing.T) {
	st, objs, leases := exportFixture()
	st.Tasks["t2"].Done = &kernel.Verdict{ID: "v2", By: "vera", At: 400}
	st.Tasks["t3"].Done = &kernel.Verdict{ID: "v3", By: "vera", At: 500}
	leases = leases[:1] // t2 and t3 are no longer queued once done
	ex := ExportOf(st, objs, leases, Filter{Status: "done", Limit: 2})
	if len(ex.Tasks) != 2 || ex.Tasks[0].ID != "t3" || ex.Tasks[1].ID != "t2" || ex.Omitted != 1 {
		t.Fatalf("got %v omitted %d, want t3 t2 with t4 (oldest) cut", []string{ex.Tasks[0].ID, ex.Tasks[1].ID}, ex.Omitted)
	}
}

// Summary detail keeps every task field and the counts but drops the bulky
// lists, so a view can list a whole window cheaply and open tasks in full.
func TestSummaryExportKeepsCountsAndDropsTheBulk(t *testing.T) {
	st, objs, leases := exportFixture()
	ex := ExportOf(st, objs, leases, Filter{Detail: Summary, Tasks: []string{"t1"}})
	t1 := ex.Tasks[0]
	if ex.Detail != Summary || t1.Title != "Make the widget fast, and cached." || len(t1.Sections)+len(t1.Evidence)+len(t1.Handoffs)+len(t1.Contested) != 0 {
		t.Fatalf("summary %+v", t1)
	}
	if t1.Counts != (Counts{Sections: 5, Contested: 1, Evidence: 2, Handoffs: 2}) {
		t.Fatalf("counts %+v", t1.Counts)
	}
	if full := ExportOf(st, objs, leases, Filter{Tasks: []string{"t1"}}); full.Detail != Full || len(full.Tasks[0].Evidence) != 2 {
		t.Fatalf("full %+v", full.Tasks[0])
	}
}

// A title is the spec's first line, cut on a rune boundary past TitleMax.
func TestExportTitleIsTheSpecsFirstLineCut(t *testing.T) {
	st, objs, leases := exportFixture()
	st.Tasks["t2"].Sections["spec"].Current.Text = strings.Repeat("é", 300) + "\nsecond line"
	for _, x := range ExportOf(st, objs, leases, Filter{Tasks: []string{"t2"}}).Tasks {
		if r := []rune(x.Title); len(r) != TitleMax || r[len(r)-1] != '…' || strings.Contains(x.Title, "second") {
			t.Fatalf("title %q (%d runes)", x.Title, len(r))
		}
	}
}

// Totals count every task by status whatever the filter and the limit, so a
// status line and a filtered list come from one call.
func TestExportTotalsIgnoreTheFilterAndTheLimit(t *testing.T) {
	st, objs, leases := exportFixture()
	whole := ExportOf(st, objs, leases, Filter{})
	sum := 0
	for _, n := range whole.Totals {
		sum += n
	}
	if sum != len(whole.Tasks) {
		t.Fatalf("totals %v add to %d, export holds %d tasks", whole.Totals, sum, len(whole.Tasks))
	}
	for _, et := range whole.Tasks {
		if whole.Totals[et.Status] == 0 {
			t.Fatalf("no total for status %s: %v", et.Status, whole.Totals)
		}
	}
	narrow := ExportOf(st, objs, leases, Filter{Status: "done", Since: 250, Limit: 1})
	if fmt.Sprint(narrow.Totals) != fmt.Sprint(whole.Totals) {
		t.Fatalf("filtered totals %v, whole %v", narrow.Totals, whole.Totals)
	}
	if empty := ExportOf(&kernel.State{Tasks: map[string]*kernel.Task{}}, nil, nil, Filter{}); len(empty.Totals) != 5 {
		t.Fatalf("an empty workspace still names every status: %v", empty.Totals)
	}
}

// An agent searches with its own criteria: labels it needs, whose work it
// is (none for unassigned), and only what it may claim.
func TestExportFiltersByLabelsAssigneeAndWhatAnAgentMayClaim(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"free":  {ID: "free", Lists: map[string][]string{"labels": {"api", "infra"}}},
		"api":   {ID: "api", Lists: map[string][]string{"labels": {"api"}}},
		"alex":  {ID: "alex", Fields: map[string]string{"assignee": "alex"}, Lists: map[string][]string{"labels": {"api"}}},
		"mine":  {ID: "mine", Fields: map[string]string{"delegate": "w1@justin"}},
		"other": {ID: "other", Fields: map[string]string{"assignee": "justin", "delegate": "w2@justin"}},
	}}
	ids := func(f Filter) string {
		var out []string
		for _, t := range ExportOf(st, nil, nil, f).Tasks {
			out = append(out, t.ID)
		}
		return strings.Join(out, " ")
	}
	for f, want := range map[*Filter]string{
		{Labels: []string{"api", "infra"}}: "free",
		{Labels: []string{"api"}}:          "alex api free",
		{Assignee: "none"}:                 "api free",
		{Assignee: "w2@justin"}:            "other",
		{Assignee: "alex"}:                 "alex",
		{For: "w1@justin"}:                 "api free mine",
	} {
		if got := ids(*f); got != want {
			t.Errorf("%+v kept %q, want %q", *f, got, want)
		}
	}
}

// An export from an open-only state has the same totals and objective
// counts as one from the whole state, and the same open tasks.
func TestAnOpenOnlyExportCountsTheFinishedTasksItDidNotLoad(t *testing.T) {
	done := &kernel.Task{ID: "d", Objective: "o1", Done: &kernel.Verdict{By: "v"}}
	closed := &kernel.Task{ID: "c", Objective: "o1", Closed: &kernel.Entry{By: "p"}}
	open := &kernel.Task{ID: "a", Objective: "o1"}
	objs := map[string]kernel.Objective{"o1": {V: 1, Title: "o"}}
	full := &kernel.State{Tasks: map[string]*kernel.Task{"d": done, "c": closed, "a": open}}
	part := &kernel.State{Tasks: map[string]*kernel.Task{"a": open}, OpenOnly: true,
		Finished: &kernel.Finished{Done: 1, Closed: 1, ByObj: map[string][2]int{"o1": {2, 1}}}}
	f := Filter{Status: "open"}
	a, b := ExportOf(full, objs, nil, f), ExportOf(part, objs, nil, f)
	if fmt.Sprint(a.Totals) != fmt.Sprint(b.Totals) || fmt.Sprint(a.Objectives) != fmt.Sprint(b.Objectives) || len(b.Tasks) != 1 {
		t.Fatalf("full %v %v, open-only %v %v (%d tasks)", a.Totals, a.Objectives, b.Totals, b.Objectives, len(b.Tasks))
	}
}

// A claimable export counts the tasks it left out because they are someone
// else's, and a filtered export lists only the objectives its tasks belong
// to, with their whole counts; an unfiltered one lists every objective.
func TestAFilteredExportSaysWhatWasHeldForOthersAndListsOnlyItsObjectives(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"free": {ID: "free", Objective: "o1"},
		"alex": {ID: "alex", Objective: "o2", Fields: map[string]string{"assignee": "alex"}},
		"done": {ID: "done", Objective: "o1", Done: &kernel.Verdict{By: "v"}},
	}}
	objs := map[string]kernel.Objective{"o1": {V: 1, Title: "a"}, "o2": {V: 1, Title: "b"}, "o3": {V: 1, Title: "c"}}
	ex := ExportOf(st, objs, nil, Filter{Status: "open", For: "w1@justin"})
	if ex.Held != 1 || len(ex.Tasks) != 1 {
		t.Fatalf("held %d, kept %d tasks", ex.Held, len(ex.Tasks))
	}
	if len(ex.Objectives) != 1 || ex.Objectives[0].ID != "o1" || ex.Objectives[0].Tasks != 2 {
		t.Fatalf("filtered objectives %+v", ex.Objectives)
	}
	if all := ExportOf(st, objs, nil, Filter{}); len(all.Objectives) != 3 || all.Held != 0 {
		t.Fatalf("unfiltered objectives %d, held %d", len(all.Objectives), all.Held)
	}
}

// Every unanswered question on an unfinished task is a decision, newest
// first, whatever the filter or limit, with what an answer needs: the
// task, its short name and Q<n>. Answered ones and those on finished tasks
// are not.
func TestAnExportListsEveryOpenQuestionAsADecision(t *testing.T) {
	ans := &kernel.Entry{By: "me@justin"}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a": {ID: "a", Key: "ACME-1", Questions: []kernel.Question{{N: 1, Text: "old", At: 10, To: "justin", By: "w1@justin"}, {N: 2, Text: "answered", At: 30, Answer: ans}}},
		"b": {ID: "b", Questions: []kernel.Question{{N: 1, Text: "new", At: 20, By: "w2@justin"}}},
		"d": {ID: "d", Done: &kernel.Verdict{By: "v"}, Questions: []kernel.Question{{N: 1, Text: "on finished work", At: 40}}},
		"c": {ID: "c", Closed: &kernel.Entry{}, Questions: []kernel.Question{{N: 1, Text: "on closed work", At: 50}}},
	}}
	ex := ExportOf(st, nil, nil, Filter{Tasks: []string{"none"}, Limit: 1})
	var got []string
	for _, d := range ex.Decisions {
		got = append(got, d.Task+" "+d.Key+" "+d.Q+" "+d.To+" "+d.Why)
	}
	if want := []string{"b  Q1  new", "a ACME-1 Q1 justin old"}; !slices.Equal(got, want) {
		t.Fatalf("decisions %q, want %q", got, want)
	}
}

// A task whose verdict stopped counting while some of its work was fenced
// out is raised as a decision naming the repair, ahead of open questions.
func TestAnExportRaisesAVerdictLostToFencedWork(t *testing.T) {
	f := []kernel.Entry{{ID: "e1", By: "w", At: 5, Text: "patch done-when: fenced: no lease epoch 1 on record"}}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a": {ID: "a", Key: "ACME-1", Objective: "o", NotDone: "done-when is not complete", Fenced: f},
		"b": {ID: "b", NotDone: "done-when is not complete"},
		"c": {ID: "c", Fenced: f},
		"d": {ID: "d", Questions: []kernel.Question{{N: 1, Text: "q", At: 20}}},
	}}
	ex := ExportOf(st, nil, nil, Filter{})
	if len(ex.Decisions) != 2 || ex.Decisions[0].Kind != "fenced" || ex.Decisions[0].Task != "a" || ex.Decisions[0].Key != "ACME-1" ||
		!strings.Contains(ex.Decisions[0].Why, "1 of its events were fenced out") || !strings.Contains(ex.Decisions[0].Why, "verify once more") ||
		ex.Decisions[1].Kind != "question" {
		t.Fatalf("decisions %+v", ex.Decisions)
	}
}

// A filtered export counts, for each objective, the tasks it matched before
// its limit cut any, and lists every objective with a match, so a view can
// show what a window shipped per objective without listing every task.
func TestAFilteredExportCountsEachObjectivesMatchesPastItsLimit(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	for i, o := range []string{"o1", "o1", "o1", "o2", "o2", "o3"} {
		id := fmt.Sprintf("t%d", i)
		st.Tasks[id] = &kernel.Task{ID: id, Objective: o, Done: &kernel.Verdict{By: "v", At: int64(100 + i)}}
	}
	st.Tasks["open"] = &kernel.Task{ID: "open", Objective: "o3"}
	objs := map[string]kernel.Objective{"o1": {V: 1, Title: "a"}, "o2": {V: 1, Title: "b"}, "o3": {V: 1, Title: "c"}, "o4": {V: 1, Title: "d"}}
	ex := ExportOf(st, objs, nil, Filter{Status: "done", Limit: 1})
	got := map[string]int{}
	for _, o := range ex.Objectives {
		got[o.ID] = o.Matched
	}
	if len(ex.Tasks) != 1 || fmt.Sprint(got) != "map[o1:3 o2:2 o3:1]" {
		t.Fatalf("%d tasks, matched per objective %v", len(ex.Tasks), got)
	}
	if all := ExportOf(st, objs, nil, Filter{}); all.Objectives[0].Matched != 0 {
		t.Fatalf("an unfiltered export counts matches: %+v", all.Objectives[0])
	}
}

// A saved view is an export command, so export filters by the fields a
// Linear view does: any scalar field's value, case folded, "none" for
// unset, several at once and with labels; a field that is not one, or no
// value, is refused naming what may be used.
func TestExportFiltersByFieldValuesAsALinearViewDoes(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a": {ID: "a", Fields: map[string]string{"priority": "high", "cycle": "12"}, Lists: map[string][]string{"labels": {"api"}}},
		"b": {ID: "b", Fields: map[string]string{"priority": "high", "cycle": "13"}},
		"c": {ID: "c", Fields: map[string]string{"cycle": "12", "project": "Billing"}},
		"d": {ID: "d"},
	}}
	ids := func(f Filter) string {
		var out []string
		for _, t := range ExportOf(st, nil, nil, f).Tasks {
			out = append(out, t.ID)
		}
		return strings.Join(out, " ")
	}
	for in, want := range map[string]string{
		"priority=high":          "a b",
		"cycle=12":               "a c",
		"priority=high,cycle=12": "a",
		"priority=none":          "c d",
		"project=billing":        "c",
		"cycle=99":               "",
	} {
		w, err := ParseWhere(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := ids(Filter{Where: w}); got != want {
			t.Errorf("%s kept %q, want %q", in, got, want)
		}
	}
	w, _ := ParseWhere("cycle=12")
	if got := ids(Filter{Where: w, Labels: []string{"api"}}); got != "a" {
		t.Errorf("with a label: %q", got)
	}
	if _, err := ParseWhere("labels=api,cycle="); err == nil || !strings.Contains(err.Error(), `"labels" is not a field`) || !strings.Contains(err.Error(), "cycle has no value") || !strings.Contains(err.Error(), "priority, project") {
		t.Errorf("a bad where: %v", err)
	}
	if _, err := ParseWhere("priority"); err == nil {
		t.Error("a pair with no = was taken")
	}
}
