package gate

import (
	"errors"
	"fmt"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// ErrMirrorSection: a patch to a task's source section by anyone but the
// writer of its first version, the import that mirrors the tracker issue.
var ErrMirrorSection = errors.New("source is the import's mirror")

// mirrorSection gives the reason agent may not patch e's source section. The
// import compares what it last wrote there with the issue, so another
// writer's text leaves every later import of it contested and a push
// unable to tell whether the issue moved.
func mirrorSection(st *kernel.State, agent string, e kernel.Event) []string {
	if e.Kind != kernel.KindPatch || e.Section != "source" || st.Tasks[e.Task] == nil {
		return nil
	}
	s := st.Tasks[e.Task].Sections["source"]
	if s == nil {
		return nil
	}
	first := s.Current
	if len(s.History) > 0 {
		first = s.History[0]
	}
	if first.By == agent {
		return nil
	}
	return []string{fmt.Sprintf("source mirrors the tracker issue and only %s, which wrote it, changes it; put your text in another section, such as notes", first.By)}
}
