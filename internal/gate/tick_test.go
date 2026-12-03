package gate

import (
	"errors"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A done-when patch that newly ticks a line without a typed citation is
// refused at the patch, naming the line, and a citation written loosely
// ("PR #12") is answered with its typed form (pr:12). A line already ticked
// so in the current version passes, and a typed citation passes.
func TestAPatchTickingALineWithoutATypedCitationIsRefusedThere(t *testing.T) {
	g, s := batchFixture(t)
	f := file("audit", "")
	f.Sections["done-when"] = "- [x] carried over from the old tracker\n- [ ] it works\n- [ ] it ships"
	first, err := g.Append(s, f)
	if err != nil {
		t.Fatal(err)
	}
	patch := func(text string) error {
		_, err := g.Append(s, kernel.Event{Kind: kernel.KindPatch, Task: "audit", Section: "done-when", Base: first.ID, Text: text})
		return err
	}
	err = patch("- [x] carried over from the old tracker\n- [x] it works\n- [x] it ships · PR #12")
	if !errors.Is(err, ErrUncited) {
		t.Fatalf("uncited ticks: %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, `"- [x] it works" is ticked without a typed citation`) || !strings.Contains(msg, "' · pr:12'") || strings.Contains(msg, "carried over") {
		t.Fatalf("want both new lines named, the typed form of PR #12, and the carried line left alone: %s", msg)
	}
	if err := patch("- [x] carried over from the old tracker\n- [x] it works · run:345\n- [ ] it ships"); err != nil {
		t.Fatalf("a typed citation, beside a line already ticked: %v", err)
	}
}
