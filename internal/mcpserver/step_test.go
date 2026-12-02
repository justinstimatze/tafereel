package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/view"
)

// A holder's step, given on renew, shows in the pulse with its age and in
// the export with its time. A write that extends the lease on its own (the
// heartbeat) keeps the step and the time it was written, so a planner can
// tell a step that is minutes old from one written just now.
func TestAHoldersStepShowsInThePulseAndExportWithItsAge(t *testing.T) {
	f := newFixture(t, "t1")
	at := int64(1000)
	f.now = func() int64 { return at }
	cs, _ := connect(t, f)
	must := func(name string, args map[string]any) string {
		t.Helper()
		r := call(t, cs, name, args)
		if r.IsError {
			t.Fatalf("%s: %s", name, body(r))
		}
		return body(r)
	}
	must("tafereel_claim", map[string]any{"task": "t1", "ttl": 100})
	must("tafereel_pulse", nil)
	at = 1010
	must("tafereel_renew", map[string]any{"ttl": 100, "doing": "running the suite"})
	at = 1080 // 30 s of 100 left: the evidence write extends the lease
	must("tafereel_evidence", map[string]any{"text": "suite green"})
	at = 1090
	p := must("tafereel_pulse", nil)
	if !strings.Contains(p, "(w1 doing, 1m ago: running the suite)") {
		t.Fatalf("pulse lacks the step with its age:\n%s", p)
	}
	var ex view.Export
	if err := json.Unmarshal([]byte(must("tafereel_export", map[string]any{})), &ex); err != nil {
		t.Fatal(err)
	}
	if got := ex.Tasks[0]; got.Expires != 1180 || got.Doing != "running the suite" || got.DoingAt != 1010 {
		t.Fatalf("after the heartbeat: expires %d, doing %q at %d", got.Expires, got.Doing, got.DoingAt)
	}
	if b := must("tafereel_brief", map[string]any{"task": "t1"}); !strings.Contains(b, "doing since 1970-01-01T00:16:50Z: running the suite") {
		t.Fatalf("brief lacks the step:\n%s", b)
	}
}

// A step that would not stay one line on the claim marker, or runs past
// MaxStep, is refused and the lease is left as it was.
func TestAStepThatIsNotOneShortLineIsRefusedBeforeTheLeaseMoves(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1", "ttl": 100}); r.IsError {
		t.Fatal(body(r))
	}
	before, _ := f.repo.LeaseOf("t1", f.keys)
	for _, bad := range []string{"step\nTafereel-Holder: w9", strings.Repeat("x", 121), " padded"} {
		r := call(t, cs, "tafereel_renew", map[string]any{"ttl": 100, "doing": bad})
		if !r.IsError || !strings.Contains(body(r), "one line of at most 120 characters") {
			t.Errorf("step %q: %s", bad, body(r))
		}
	}
	if after, _ := f.repo.LeaseOf("t1", f.keys); after.OID != before.OID {
		t.Fatalf("a refused step moved the lease: %s -> %s", before.OID, after.OID)
	}
}

// A renew that names no ttl extends the lease by its own length: a holder
// that claimed for four hours keeps four hours, never the server's default.
func TestARenewWithNoTTLKeepsTheLeasesLength(t *testing.T) {
	f := newFixture(t, "t1")
	at := int64(1000)
	f.now = func() int64 { return at }
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1", "ttl": 3000}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	at = 2000
	r := call(t, cs, "tafereel_renew", map[string]any{})
	if r.IsError {
		t.Fatalf("renew: %s", body(r))
	}
	if !strings.Contains(body(r), `"expires":5000`) {
		t.Fatalf("renew with no ttl: %s", body(r))
	}
}

// A lease asked for longer than an hour gets an hour, on claim, renew and
// next alike, so an agent that dies holding a task blocks it no longer.
func TestALeaseLastsAtMostAnHour(t *testing.T) {
	f := newFixture(t, "t1")
	at := int64(1000)
	f.now = func() int64 { return at }
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1", "ttl": 14400}); r.IsError || !strings.Contains(body(r), `"expires":4600`) || !strings.Contains(body(r), "cut to the 3600s cap") {
		t.Fatalf("claim for four hours: %s", body(r))
	}
	at = 2000
	if r := call(t, cs, "tafereel_renew", map[string]any{"ttl": 99999}); r.IsError || !strings.Contains(body(r), `"expires":5600`) || !strings.Contains(body(r), "cut to the 3600s cap") {
		t.Fatalf("renew for a day: %s", body(r))
	}
	g := newFixture(t, "t1")
	g.now = func() int64 { return 1000 }
	cs2, _ := connect(t, g)
	if r := call(t, cs2, "tafereel_next", map[string]any{"ttl": 14400}); r.IsError || !strings.Contains(body(r), `"expires":4600`) || !strings.Contains(body(r), "cut to the 3600s cap") {
		t.Fatalf("next for four hours: %s", body(r))
	}
}
