package view

import (
	"encoding/json"
	"fmt"
	"io"
)

// ExportLinesSchema names the export as JSON lines: what the command line
// prints. The first line is the header; then one line per objective, per
// decision and per task, each holding one item of tafereel.export/1 under
// its kind, so a reader can stream a large workspace or pick lines with jq.
// The MCP tool returns the single object, since a tool result is one value.
const ExportLinesSchema = "tafereel.export.lines/1"

// ExportHeader is the first line of the export as JSON lines.
type ExportHeader struct {
	Schema     string         `json:"schema"`
	Detail     string         `json:"detail"`
	Tip        string         `json:"tip"`
	Omitted    int            `json:"omitted"`
	Totals     map[string]int `json:"totals"`
	Objectives int            `json:"objectives"` // lines that follow, of each kind
	Decisions  int            `json:"decisions"`
	Tasks      int            `json:"tasks"`
	// WaitingOnMain is the export's own (Export.WaitingOnMain).
	WaitingOnMain []string `json:"waiting_on_main,omitempty"`
}

// ExportLine is every line after the header: exactly one field is set.
type ExportLine struct {
	Objective *ExportObj  `json:"objective,omitempty"`
	Decision  *ExportAsk  `json:"decision,omitempty"`
	Task      *ExportTask `json:"task,omitempty"`
}

// WriteLines writes ex as JSON lines: the header, objectives, decisions,
// then tasks.
func (ex Export) WriteLines(w io.Writer) error {
	enc := json.NewEncoder(w)
	if err := enc.Encode(ExportHeader{Schema: ExportLinesSchema, Detail: ex.Detail, Tip: ex.Tip, Omitted: ex.Omitted,
		Totals: ex.Totals, Objectives: len(ex.Objectives), Decisions: len(ex.Decisions), Tasks: len(ex.Tasks), WaitingOnMain: ex.WaitingOnMain}); err != nil {
		return err
	}
	for i := range ex.Objectives {
		if err := enc.Encode(ExportLine{Objective: &ex.Objectives[i]}); err != nil {
			return err
		}
	}
	for i := range ex.Decisions {
		if err := enc.Encode(ExportLine{Decision: &ex.Decisions[i]}); err != nil {
			return err
		}
	}
	for i := range ex.Tasks {
		if err := enc.Encode(ExportLine{Task: &ex.Tasks[i]}); err != nil {
			return err
		}
	}
	return nil
}

// ReadLines reads the export as JSON lines back into one Export, checking
// the header and that each kind has as many lines as the header says.
func ReadLines(r io.Reader) (Export, error) {
	dec := json.NewDecoder(r)
	var h ExportHeader
	if err := dec.Decode(&h); err != nil {
		return Export{}, fmt.Errorf("export lines: header: %w", err)
	}
	if h.Schema != ExportLinesSchema {
		return Export{}, fmt.Errorf("export lines: schema %q, want %s", h.Schema, ExportLinesSchema)
	}
	ex := Export{Schema: ExportSchema, Detail: h.Detail, Tip: h.Tip, Omitted: h.Omitted, Totals: h.Totals, WaitingOnMain: h.WaitingOnMain,
		Tasks: []ExportTask{}, Objectives: []ExportObj{}, Decisions: []ExportAsk{}}
	for {
		var l ExportLine
		if err := dec.Decode(&l); err == io.EOF {
			break
		} else if err != nil {
			return Export{}, fmt.Errorf("export lines: %w", err)
		}
		switch {
		case l.Objective != nil:
			ex.Objectives = append(ex.Objectives, *l.Objective)
		case l.Decision != nil:
			ex.Decisions = append(ex.Decisions, *l.Decision)
		case l.Task != nil:
			ex.Tasks = append(ex.Tasks, *l.Task)
		}
	}
	if len(ex.Objectives) != h.Objectives || len(ex.Decisions) != h.Decisions || len(ex.Tasks) != h.Tasks {
		return Export{}, fmt.Errorf("export lines: cut short: %d objectives, %d decisions, %d tasks of %d, %d, %d",
			len(ex.Objectives), len(ex.Decisions), len(ex.Tasks), h.Objectives, h.Decisions, h.Tasks)
	}
	return ex, nil
}
