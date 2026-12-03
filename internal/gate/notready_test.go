package gate

import (
	"errors"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A claim refused as not ready names the one cause that applies: claimed by
// whom, ended, no done-when, not queued, or not filed. It still wraps
// kernel.ErrNotReady, and never offers the generic either-or.
func TestANotReadyRefusalNamesWhichCauseApplies(t *testing.T) {
	g, s := batchFixture(t)
	noDW := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "nodw", Sections: map[string]string{"spec": "s"}}
	for _, e := range []kernel.Event{file("held", ""), file("ended", ""), file("unqueued", ""), noDW,
		{V: 1, Kind: kernel.KindClose, Task: "ended", Outcome: "wontdo", Text: "not now"}} {
		if _, err := g.Append(s, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Ready(s, "held", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(s, "held", 600, 20); err != nil {
		t.Fatal(err)
	}
	// Queued and taken back out, so its filer's own claim does not queue it.
	if err := g.Ready(s, "unqueued", "", 0, 11); err != nil {
		t.Fatal(err)
	}
	if err := g.Repo.UnreadyAll(g.Auth, s, []string{"unqueued"}, 12); err != nil {
		t.Fatal(err)
	}
	for task, want := range map[string]string{
		"held":     "claimed by plan until",
		"ended":    "closed as wontdo",
		"nodw":     "has no done-when",
		"unqueued": "not on the ready queue",
		"ghost":    "no task ghost",
	} {
		_, err := g.Claim(s, task, 600, 30)
		if !errors.Is(err, kernel.ErrNotReady) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), " or never made ready") {
			t.Errorf("%s: want %q, got %v", task, want, err)
		}
	}
	if _, err := g.Claim(s, "held", 600, 700); err == nil || !strings.Contains(err.Error(), "lease expired at") {
		t.Errorf("an expired, unreaped claim: %v", err)
	}
}
