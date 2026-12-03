package kernel

import (
	"strings"
	"testing"
)

func commentEv(id string, at int64, agent, text string, mentions []string, replyTo string) Recorded {
	return Recorded{Event: Event{V: 1, Kind: KindComment, Task: "t1", Text: text, Mentions: mentions, ReplyTo: replyTo}, ID: id, Agent: agent, At: at}
}

// Comments fold onto the task in fold order, each with its author, mentions
// and what it answers; nothing is edited or removed.
func TestCommentsFoldOntoTheTaskInOrderWithTheirMentionsAndReplies(t *testing.T) {
	c1, c2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	st := Fold([]Recorded{filed(),
		commentEv(c1, 2, "justin", "ship it Friday", []string{"w1@justin"}, ""),
		commentEv(c2, 3, "w1@justin", "will do", nil, c1),
		commentEv(strings.Repeat("c", 40), 4, "w1@justin", "done early", []string{"justin", "ana"}, c2),
	})
	cs := st.Tasks["t1"].Comments
	if len(cs) != 3 || len(st.Orphans) != 0 {
		t.Fatalf("comments %+v, orphans %v", cs, st.Orphans)
	}
	if cs[0].By != "justin" || cs[0].Text != "ship it Friday" || len(cs[0].Mentions) != 1 || cs[0].Mentions[0] != "w1@justin" || cs[0].ReplyTo != "" {
		t.Fatalf("first %+v", cs[0])
	}
	if cs[1].ReplyTo != c1 || cs[2].ReplyTo != c2 || len(cs[2].Mentions) != 2 {
		t.Fatalf("thread %+v %+v", cs[1], cs[2])
	}
}

// A reply written in the same second as the comment it answers folds after
// it, whichever id sorts first and whichever order the events arrive in.
func TestAReplyInTheSameSecondFoldsAfterItsComment(t *testing.T) {
	c1, reply := strings.Repeat("f", 40), strings.Repeat("1", 40)
	a := commentEv(c1, 2, "justin", "ship it", nil, "")
	b := commentEv(reply, 2, "w1@justin", "will do", nil, c1)
	for _, in := range [][]Recorded{{filed(), a, b}, {b, a, filed()}} {
		st := Fold(in)
		cs := st.Tasks["t1"].Comments
		if len(cs) != 2 || len(st.Orphans) != 0 || cs[1].ReplyTo != c1 {
			t.Fatalf("comments %+v, orphans %v", cs, st.Orphans)
		}
	}
}

// A reply to something that is not an earlier comment on the task is
// orphaned with the reason, and the comment is not placed.
func TestAReplyToACommentTheTaskLacksIsOrphanedWithAReason(t *testing.T) {
	c1 := strings.Repeat("a", 40)
	ghost := strings.Repeat("9", 40)
	askID := strings.Repeat("d", 40)
	st := Fold([]Recorded{filed(),
		askEv(askID, 2, "Which region?", ""),
		commentEv(c1, 3, "w", "first", nil, ""),
		commentEv(strings.Repeat("e", 40), 4, "w", "to nothing", nil, ghost),
		commentEv(strings.Repeat("f", 40), 5, "w", "to a question", nil, askID),
		commentEv(strings.Repeat("1", 40), 6, "w", "fine", nil, c1),
	})
	if cs := st.Tasks["t1"].Comments; len(cs) != 2 || cs[1].Text != "fine" {
		t.Fatalf("comments %+v", cs)
	}
	var why []string
	for _, o := range st.Orphans {
		why = append(why, o.Reason)
	}
	all := strings.Join(why, " | ")
	if len(st.Orphans) != 2 || !strings.Contains(all, "reply_to names no comment on t1: "+ghost) || !strings.Contains(all, askID) {
		t.Fatalf("orphans: %s", all)
	}
}

// A reply names a comment on its own task: another task's comment id is not
// one the task has.
func TestAReplyCannotNameAnotherTasksComment(t *testing.T) {
	other := strings.Repeat("a", 40)
	filed2 := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "s"}}, ID: "g", Agent: "p", At: 1}
	c := commentEv(other, 2, "w", "on t2", nil, "")
	c.Task = "t2"
	st := Fold([]Recorded{filed(), filed2, c, commentEv(strings.Repeat("b", 40), 3, "w", "on t1", nil, other)})
	if len(st.Tasks["t1"].Comments) != 0 || len(st.Tasks["t2"].Comments) != 1 || len(st.Orphans) != 1 {
		t.Fatalf("t1 %+v t2 %+v orphans %v", st.Tasks["t1"].Comments, st.Tasks["t2"].Comments, st.Orphans)
	}
}

func TestACommentOutOfShapeIsRefused(t *testing.T) {
	oid := strings.Repeat("a", 40)
	many := make([]string, MaxMentions+1)
	for i := range many {
		many[i] = "u" + strings.Repeat("x", i)
	}
	bad := map[string]Event{
		"no text":                   {Kind: KindComment},
		"blank text":                {Kind: KindComment, Text: " \n"},
		"mention with a space":      {Kind: KindComment, Text: "x", Mentions: []string{"two people"}},
		"mention with a comma":      {Kind: KindComment, Text: "x", Mentions: []string{"a,b"}},
		"empty mention":             {Kind: KindComment, Text: "x", Mentions: []string{""}},
		"mention named twice":       {Kind: KindComment, Text: "x", Mentions: []string{"ana", "ana"}},
		"too many mentions":         {Kind: KindComment, Text: "x", Mentions: many},
		"reply to a number":         {Kind: KindComment, Text: "x", ReplyTo: "Q1"},
		"mentions on an evidence":   {Kind: KindEvidence, Text: "x", Mentions: []string{"ana"}},
		"reply_to on a handoff":     {Kind: KindHandoff, Text: "x", ReplyTo: oid},
		"reply_to on an answer":     {Kind: KindAnswer, Text: "x", Answers: "Q1", ReplyTo: oid},
		"mentions on an ask":        {Kind: KindAsk, Text: "x", Mentions: []string{"ana"}},
		"mentions on a fields item": {Kind: KindFields, Mentions: []string{"ana"}, Set: map[string]string{"priority": "high"}},
	}
	for name, e := range bad {
		e.V, e.Task = 1, "t1"
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := Event{V: 1, Kind: KindComment, Task: "t1", Text: "x", Mentions: []string{"ana", "w1@justin"}, ReplyTo: oid}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a well-formed comment: %v", err)
	}
}

// Any current agent comments, a personal agent included, with no task role;
// a retired agent's comment stops counting like any of its events.
func TestAnyCurrentAgentMayComment(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "v1@justin": {RoleVerifier}})
	doc := f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	desk := newSigner("desk@justin")
	doc.Agents["desk@justin"] = Delegation{Key: pubOf(desk), Personal: true}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, f.agents["v1@justin"], Event{Kind: KindComment, Task: "t1", Text: "looks fine"}, 101)
	mustAppend(t, f.r, desk, Event{Kind: KindComment, Task: "t1", Text: "ship it Friday"}, 102)
	st := stateOf(t, f.r, p)
	if cs := st.Tasks["t1"].Comments; len(cs) != 2 || cs[1].By != "desk@justin" {
		t.Fatalf("comments %+v; orphans %v", cs, st.Orphans)
	}
	d := doc.Agents["desk@justin"]
	d.RetiredAt = 101
	doc.Agents["desk@justin"] = d
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 30); err != nil {
		t.Fatal(err)
	}
	if cs := stateOf(t, f.r, f.policy(t)).Tasks["t1"].Comments; len(cs) != 1 {
		t.Fatalf("a retired agent's comment still counts: %+v", cs)
	}
}
