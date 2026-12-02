package mcpserver

import (
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A long-lived server returns freed memory to the OS after a read that
// refolded the workspace, and not after a read the cache answered.
func TestAServerReturnsMemoryAfterARefoldAndOnlyThen(t *testing.T) {
	freed := make(chan struct{}, 10)
	defer func(old func()) { freeOSMemory = old }(freeOSMemory)
	freeOSMemory = func() { freed <- struct{}{} }
	wait := func(want bool, when string) {
		t.Helper()
		select {
		case <-freed:
			if !want {
				t.Fatalf("%s: memory returned after a read the cache answered", when)
			}
		case <-time.After(300 * time.Millisecond):
			if want {
				t.Fatalf("%s: no return of memory after a refold", when)
			}
		}
	}
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})
	wait(true, "first read")
	call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})
	wait(false, "unchanged read")
	e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t2", Sections: map[string]string{"spec": "do t2", "done-when": "- [ ] t2 works"}}
	if _, err := f.repo.Append(f.planner, 0, e, 0); err != nil {
		t.Fatal(err)
	}
	call(t, cs, "tafereel_brief", map[string]any{"task": "t1"})
	wait(true, "read after another agent's write")
}

// Returning memory also sets a soft limit a little above the live heap, so
// RSS tracks what the server keeps; a limit the operator set is left alone.
func TestReturningMemorySetsALimitAboveTheLiveHeapUnlessTheOperatorSetOne(t *testing.T) {
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	keep := make([]byte, 64<<20) // something live to measure
	os.Unsetenv("GOMEMLIMIT")
	releaseMemory()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	got := debug.SetMemoryLimit(-1)
	if got == math.MaxInt64 || got < int64(m.HeapAlloc) || got > 2*int64(m.HeapAlloc)+64<<20 {
		t.Fatalf("limit %d MB for %d MB live", got>>20, m.HeapAlloc>>20)
	}
	debug.SetMemoryLimit(math.MaxInt64)
	t.Setenv("GOMEMLIMIT", "1GiB")
	releaseMemory()
	if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
		t.Fatalf("the operator's limit was replaced with %d MB", got>>20)
	}
	runtime.KeepAlive(keep)
}
