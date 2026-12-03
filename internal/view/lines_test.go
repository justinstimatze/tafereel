package view

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// The export as JSON lines holds exactly what the single object holds: a
// header with the totals and counts, then one line per objective, decision
// and task, and reading it back gives the same bytes.
func TestTheExportAsLinesHoldsWhatTheObjectHolds(t *testing.T) {
	st, objs, leases := exportFixture()
	ex := ExportOf(st, objs, leases, Filter{})
	ex.WaitingOnMain = []string{"t1"}
	var buf bytes.Buffer
	if err := ex.WriteLines(&buf); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if want := 1 + len(ex.Objectives) + len(ex.Decisions) + len(ex.Tasks); len(lines) != want {
		t.Fatalf("%d lines, want %d", len(lines), want)
	}
	if !strings.HasPrefix(lines[0], `{"schema":"`+ExportLinesSchema+`"`) || !strings.HasPrefix(lines[len(lines)-1], `{"task":`) {
		t.Fatalf("header %s, last line %s", lines[0], lines[len(lines)-1])
	}
	back, err := ReadLines(&buf)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(ex)
	b, _ := json.Marshal(back)
	if string(a) != string(b) {
		t.Fatalf("read back differs:\n%s\n%s", a, b)
	}
}

// A reader of a cut-off export learns it was cut off, from the header's
// counts, rather than reading a short workspace as the whole.
func TestAnExportCutShortIsRefused(t *testing.T) {
	st, objs, leases := exportFixture()
	var buf bytes.Buffer
	if err := ExportOf(st, objs, leases, Filter{}).WriteLines(&buf); err != nil {
		t.Fatal(err)
	}
	s := strings.TrimSpace(buf.String())
	cut := s[:strings.LastIndex(s, "\n")]
	if _, err := ReadLines(strings.NewReader(cut)); err == nil || !strings.Contains(err.Error(), "cut short") {
		t.Fatalf("a cut export read as whole: %v", err)
	}
	if _, err := ReadLines(strings.NewReader(`{"schema":"tafereel.export/1"}`)); err == nil {
		t.Fatal("the single-object export read as lines")
	}
}
