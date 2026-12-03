package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/justinstimatze/tafereel/internal/gate"
	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/linear"
	"github.com/justinstimatze/tafereel/internal/view"
)

// ResultSchema names the shape -json prints (docs/result.schema.json).
const ResultSchema = "tafereel.result/1"

// result is what one write verb did, for an agent that drives the CLI and
// should not parse its prose. Success and refusal share the shape: ok says
// which, and errors carries every reason a gate gave, one per entry.
type result struct {
	Schema  string             `json:"schema"`
	Verb    string             `json:"verb"`
	OK      bool               `json:"ok"`
	Errors  []string           `json:"errors"`
	Task    string             `json:"task,omitempty"`
	Key     string             `json:"key,omitempty"` // a filing's short name, such as ACME-4132
	ID      string             `json:"id,omitempty"`
	Fence   int                `json:"fence,omitempty"`
	Epoch   int                `json:"epoch,omitempty"`
	Expires int64              `json:"expires,omitempty"`
	Notes   []string           `json:"notes"`
	Missed  string             `json:"missed,omitempty"`
	Filed   []string           `json:"filed,omitempty"`
	Readied []string           `json:"readied,omitempty"`
	Closed  []string           `json:"closed,omitempty"`
	Moved   []string           `json:"moved,omitempty"`  // landed: tasks moved to Merged
	Sample  []string           `json:"sample,omitempty"` // audit: Done tasks drawn for a re-check
	Import  *linear.Report     `json:"import,omitempty"`
	Push    *linear.PushReport `json:"push,omitempty"`
	Stats   *view.Stats        `json:"stats,omitempty"`
}

var (
	jsonOut bool   // -json: results and refusals as one JSON object on stdout
	verb    string // the verb running, for the result
)

// emit prints text, or the result as JSON under -json.
func emit(text string, r result) {
	if !jsonOut {
		fmt.Print(text)
		return
	}
	r.Schema, r.Verb, r.OK = ResultSchema, verb, true
	if r.Errors == nil {
		r.Errors = []string{}
	}
	if r.Notes == nil {
		r.Notes = []string{}
	}
	b, _ := json.Marshal(r)
	fmt.Println(string(b))
}

// fail ends the run with err: on stderr, or under -json as a refusal on
// stdout. A gate's refusal (kernel.Refusal) gives each reason its own entry,
// prefixed with the kind; any other error is one entry.
func fail(err error, code int) {
	n := gate.Next(err, func(v string) string { return "tafereel " + v })
	if !jsonOut {
		fmt.Fprintln(os.Stderr, "tafereel:", err)
		if n != "" {
			fmt.Fprintln(os.Stderr, "next:", n)
		}
		os.Exit(code)
	}
	errs := []string{err.Error()}
	var ref *kernel.Refusal
	if errors.As(err, &ref) {
		errs = nil
		for _, why := range ref.Reasons {
			errs = append(errs, ref.Kind.Error()+": "+why)
		}
	}
	if n != "" {
		errs = append(errs, "next: "+n)
	}
	b, _ := json.Marshal(result{Schema: ResultSchema, Verb: verb, Errors: errs, Notes: []string{}})
	fmt.Println(string(b))
	os.Exit(code)
}
