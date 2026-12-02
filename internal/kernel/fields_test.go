package kernel

import (
	"reflect"
	"strings"
	"testing"
)

func fieldsEv(id, agent string, at int64, e Event) Recorded {
	e.V, e.Kind, e.Task = 1, KindFields, "t1"
	return Recorded{Event: e, ID: id, Agent: agent, At: at}
}

func filed() Recorded {
	return Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, ID: "f", Agent: "p", At: 1}
}

func TestAFieldTakesItsLatestValueAndEmptyClearsIt(t *testing.T) {
	st := Fold([]Recorded{filed(),
		fieldsEv("a", "w", 2, Event{Set: map[string]string{"priority": "high", "cycle": "42", "due": "2026-12-01"}}),
		fieldsEv("b", "w", 3, Event{Set: map[string]string{"priority": "urgent", "cycle": ""}}),
	})
	want := map[string]string{"priority": "urgent", "due": "2026-12-01"}
	if got := st.Tasks["t1"].Fields; !reflect.DeepEqual(got, want) {
		t.Fatalf("fields %v, want %v; orphans %v", got, want, st.Orphans)
	}
}

func TestAListFieldGainsAndLosesMembersInOrder(t *testing.T) {
	st := Fold([]Recorded{filed(),
		fieldsEv("a", "w", 2, Event{Add: map[string][]string{"labels": {"ui", "bug"}, "blocks": {"ACME-7"}}}),
		fieldsEv("b", "w", 3, Event{Add: map[string][]string{"labels": {"bug", "api"}}, Remove: map[string][]string{"labels": {"ui"}, "blocks": {"ACME-7"}}}),
	})
	want := map[string][]string{"labels": {"api", "bug"}}
	if got := st.Tasks["t1"].Lists; !reflect.DeepEqual(got, want) {
		t.Fatalf("lists %v, want %v", got, want)
	}
}

func TestAnAssigneeMovesOffSomeoneElseOnlyWithTakeOver(t *testing.T) {
	base := []Recorded{filed(), fieldsEv("a", "w1", 2, Event{Set: map[string]string{"assignee": "w1", "delegate": "w1"}})}
	cases := []struct {
		name string
		ev   Recorded
		want string // assignee after
	}{
		{"another agent without take_over", fieldsEv("b", "w2", 3, Event{Set: map[string]string{"assignee": "w2"}}), "w1"},
		{"another agent clearing it", fieldsEv("b", "w2", 3, Event{Set: map[string]string{"assignee": ""}}), "w1"},
		{"another agent with take_over", fieldsEv("b", "w2", 3, Event{Set: map[string]string{"assignee": "w2"}, TakeOver: true}), "w2"},
		{"the assignee handing it on", fieldsEv("b", "w1", 3, Event{Set: map[string]string{"assignee": "w2"}}), "w2"},
		{"setting the same assignee", fieldsEv("b", "w2", 3, Event{Set: map[string]string{"assignee": "w1"}}), "w1"},
	}
	for _, c := range cases {
		st := Fold(append(append([]Recorded{}, base...), c.ev))
		if got := st.Tasks["t1"].Fields["assignee"]; got != c.want {
			t.Errorf("%s: assignee %q, want %q", c.name, got, c.want)
		}
	}
	st := Fold(append(append([]Recorded{}, base...), fieldsEv("b", "w2", 3, Event{Set: map[string]string{"delegate": "w2"}})))
	if len(st.Orphans) != 1 || !strings.Contains(st.Orphans[0].Reason, "take_over") || st.Tasks["t1"].Fields["delegate"] != "w1" {
		t.Fatalf("a delegate moved off another agent was not refused: %v %v", st.Orphans, st.Tasks["t1"].Fields)
	}
}

func TestAFieldsEventWithABadValueIsRefused(t *testing.T) {
	bad := map[string]Event{
		"nothing":           {},
		"unknown field":     {Set: map[string]string{"colour": "red"}},
		"list as scalar":    {Set: map[string]string{"labels": "bug"}},
		"scalar as list":    {Add: map[string][]string{"priority": {"high"}}},
		"priority word":     {Set: map[string]string{"priority": "p1"}},
		"due date":          {Set: map[string]string{"due": "2026-13-01"}},
		"estimate":          {Set: map[string]string{"estimate": "-1"}},
		"parent":            {Set: map[string]string{"parent": "not a task!"}},
		"relation":          {Add: map[string][]string{"blocked-by": {"Not Valid"}}},
		"link":              {Add: map[string][]string{"links": {"ftp://x"}}},
		"two lines":         {Set: map[string]string{"assignee": "a\nb"}},
		"padded":            {Set: map[string]string{"project": " x"}},
		"too long":          {Set: map[string]string{"project": strings.Repeat("x", fieldMax+1)}},
		"empty list":        {Add: map[string][]string{"labels": {}}},
		"added and removed": {Add: map[string][]string{"labels": {"bug"}}, Remove: map[string][]string{"labels": {"bug"}}},
	}
	for name, e := range bad {
		e.V, e.Kind, e.Task = 1, KindFields, "t1"
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	good := Event{V: 1, Kind: KindFields, Task: "t1",
		Set: map[string]string{"priority": "low", "due": "2026-02-28", "estimate": "3", "parent": "ACME-12", "assignee": "Ana Ruiz", "cycle": ""},
		Add: map[string][]string{"links": {"https://github.com/o/r/pull/1"}, "related": {"lin-abc"}, "labels": {"needs design"}}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	e := Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Set: map[string]string{"priority": "low"}}
	if err := e.Validate(); err == nil {
		t.Error("a patch carrying fields was accepted")
	}
}
