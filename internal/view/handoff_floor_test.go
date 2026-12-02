package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A brief over its cap keeps the latest handoff: the newest evidence and
// older entries are cut first, so the note the last holder left for the next
// is never cut to nothing by a long log line. The evidence keeps its start.
func TestABriefOverItsCapKeepsTheStartOfTheLatestHandoffAndTrimsEvidenceFirst(t *testing.T) {
	v := func(s string) *kernel.Section { return &kernel.Section{Current: kernel.Version{Text: s}} }
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{
		"spec": v(strings.Repeat("s", 1200)), "done-when": v("- [ ] a\n- [x] b · commit:abc"),
	},
		Handoffs: []kernel.Entry{{ID: "h1", By: "w1", Text: "HANDOFF-START check the retry path first. " + strings.Repeat("h", 1500)}},
		Evidence: []kernel.Entry{
			{ID: "e0", By: "w1", Text: strings.Repeat("old ", 150)},
			{ID: "e1", By: "w1", Text: "EVIDENCE-START " + strings.Repeat("e", 1500)},
		}}
	r := Brief(task, nil, BriefMax)
	if len(r.Text) > BriefMax {
		t.Fatalf("brief %d bytes, over its cap of %d", len(r.Text), BriefMax)
	}
	if !strings.Contains(r.Text, "HANDOFF-START check the retry path first.") {
		t.Fatalf("the latest handoff lost its start:\n%s\nomitted %v", r.Text, r.Omitted)
	}
	if !strings.Contains(strings.Join(r.Omitted, "; "), "latest evidence: ") || !strings.Contains(r.Text, "EVIDENCE-START") {
		t.Fatalf("the newest evidence was not the one trimmed:\n%s\nomitted %v", r.Text, r.Omitted)
	}
	for _, o := range r.Omitted {
		var kept, of int
		if strings.HasPrefix(o, "latest handoff: ") {
			t.Fatalf("the handoff was cut while evidence was there to trim: %v", r.Omitted)
		}
		if n, _ := fmt.Sscanf(o, "latest evidence: %d of %d bytes", &kept, &of); n == 2 && kept < EvidenceFloor-len(" […]")-1 {
			t.Fatalf("evidence kept %d bytes, under its floor of %d: %v", kept, EvidenceFloor, r.Omitted)
		}
	}
}

// A handoff longer than the whole brief is cut, not the newest evidence to
// nothing: the evidence keeps its floor so a verifier still sees what ran.
func TestAHandoffLongerThanTheBriefLeavesTheNewestEvidenceItsStart(t *testing.T) {
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{
		"done-when": {Current: kernel.Version{Text: "- [ ] a"}},
	},
		Handoffs: []kernel.Entry{{ID: "h1", By: "w1", Text: strings.Repeat("h", 4000)}},
		Evidence: []kernel.Entry{{ID: "e1", By: "w1", Text: "EVIDENCE-START " + strings.Repeat("e", 1500)}}}
	r := Brief(task, nil, BriefMax)
	if len(r.Text) > BriefMax || !strings.Contains(r.Text, "EVIDENCE-START") {
		t.Fatalf("%d bytes; the newest evidence lost its start:\n%s\nomitted %v", len(r.Text), r.Text, r.Omitted)
	}
}
