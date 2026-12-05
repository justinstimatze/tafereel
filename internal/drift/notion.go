package drift

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// NotionVersion is the API version the client speaks. From 2025-09-03 a
// database holds one or more data sources and rows are read by querying a
// data source (POST /v1/data_sources/<id>/query), not the database.
const NotionVersion = "2025-09-03"

// Notion reads data sources through Notion's REST API with an internal
// integration's token. It only reads.
type Notion struct {
	URL   string // https://api.notion.com when empty
	Token string
	HTTP  *http.Client
}

// Page is one row: its id, URL, whether it is archived or in the trash, and
// its properties by name, each flattened to text (a title, a URL, a person's
// name, a status or select, a date range as start and end).
type Page struct {
	ID       string          `json:"id"`
	URL      string          `json:"url"`
	Archived bool            `json:"archived"`
	Props    map[string]Prop `json:"props"`
}

// Prop is one property flattened: Text for every kind, Start and End for a
// date.
type Prop struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
}

// SnapshotMaxAge is how old a snapshot may be before its rows no longer
// count as Notion's.
const SnapshotMaxAge = 36 * time.Hour

// Snapshot is the rows of each data source as someone read them at TakenAt,
// in Page's shape: what an agent signed in to Notion's hosted MCP writes
// where no token can be had. Sources is keyed by data source id.
type Snapshot struct {
	TakenAt time.Time         `json:"taken_at"`
	Sources map[string][]Page `json:"sources"`
}

// StaleError is a snapshot older than the age its rows may count at. A
// snapshot refreshed only now and then is often stale, so drift reports it
// as a skip rather than as a finding.
type StaleError struct {
	Path     string
	Age, Max time.Duration
}

func (e *StaleError) Error() string {
	return fmt.Sprintf("snapshot %s was taken %s ago, more than %s", e.Path, e.Age.Round(time.Minute), e.Max)
}

// LoadSnapshot reads a snapshot file. It refuses one it cannot parse, one
// with a field it does not know, one with no taken_at, and one older than
// maxAge at now, each with the reason.
func LoadSnapshot(path string, now time.Time, maxAge time.Duration) (*Snapshot, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var s Snapshot
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", path, err)
	}
	if s.TakenAt.IsZero() {
		return nil, fmt.Errorf("snapshot %s has no taken_at", path)
	}
	if age := now.Sub(s.TakenAt); age > maxAge {
		return nil, &StaleError{Path: path, Age: age, Max: maxAge}
	}
	return &s, nil
}

// Query is the snapshot's rows for the data source id, matched without
// its "collection://" prefix, dashes or case. A source the snapshot does
// not hold is an error; one it holds with no rows is not.
func (s *Snapshot) Query(_ context.Context, id string) ([]Page, error) {
	want := normID(strings.TrimPrefix(id, "collection://"))
	for k, pages := range s.Sources {
		if normID(strings.TrimPrefix(k, "collection://")) == want {
			return pages, nil
		}
	}
	return nil, fmt.Errorf("snapshot has no rows for data source %s", id)
}

// Query reads every row of the data source id. An id may carry Notion's
// "collection://" prefix.
func (n *Notion) Query(ctx context.Context, id string) ([]Page, error) {
	id = strings.TrimPrefix(id, "collection://")
	base, hc := n.URL, n.HTTP
	if base == "" {
		base = "https://api.notion.com"
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	var out []Page
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 1000 {
			return nil, fmt.Errorf("notion: more than 1000 pages of rows in %s", id)
		}
		body := map[string]any{"page_size": 100}
		if cursor != "" {
			body["start_cursor"] = cursor
		}
		b, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, "POST", base+"/v1/data_sources/"+id+"/query", bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+n.Token)
		req.Header.Set("Notion-Version", NotionVersion)
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			var e struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			json.Unmarshal(raw, &e)
			return nil, fmt.Errorf("notion: %s on data source %s: %s %s", resp.Status, id, e.Code, e.Message)
		}
		var r struct {
			Results []struct {
				ID         string                     `json:"id"`
				URL        string                     `json:"url"`
				Archived   bool                       `json:"archived"`
				InTrash    bool                       `json:"in_trash"`
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"results"`
			HasMore    bool   `json:"has_more"`
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("notion: data source %s: %w", id, err)
		}
		for _, res := range r.Results {
			p := Page{ID: res.ID, URL: res.URL, Archived: res.Archived || res.InTrash, Props: map[string]Prop{}}
			for name, v := range res.Properties {
				p.Props[name] = flatten(v)
			}
			out = append(out, p)
		}
		if !r.HasMore || r.NextCursor == "" || r.NextCursor == cursor {
			return out, nil
		}
		cursor = r.NextCursor
	}
}

func flatten(raw json.RawMessage) Prop {
	var v struct {
		Type     string `json:"type"`
		Title    []text `json:"title"`
		RichText []text `json:"rich_text"`
		URL      string `json:"url"`
		People   []struct {
			Name string `json:"name"`
		} `json:"people"`
		Status *struct {
			Name string `json:"name"`
		} `json:"status"`
		Select *struct {
			Name string `json:"name"`
		} `json:"select"`
		Date *struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"date"`
	}
	json.Unmarshal(raw, &v)
	p := Prop{Type: v.Type}
	switch v.Type {
	case "title":
		p.Text = join(v.Title)
	case "rich_text":
		p.Text = join(v.RichText)
	case "url":
		p.Text = v.URL
	case "people":
		var names []string
		for _, x := range v.People {
			names = append(names, x.Name)
		}
		p.Text = strings.Join(names, ", ")
	case "status":
		if v.Status != nil {
			p.Text = v.Status.Name
		}
	case "select":
		if v.Select != nil {
			p.Text = v.Select.Name
		}
	case "date":
		if v.Date != nil {
			p.Start, p.End, p.Text = v.Date.Start, v.Date.End, v.Date.Start
		}
	}
	return p
}

type text struct {
	PlainText string `json:"plain_text"`
}

func join(ts []text) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteString(t.PlainText)
	}
	return b.String()
}

// Columns names the properties a report reads from each database.
type Columns struct {
	Title, LinearURL, Owner, Dates, Status, Key string // workstreams; Key "" when there is none
	DecisionTitle, DecisionStatus               string
}

// DefaultColumns is the layout the report was written against; each name
// can be changed by a flag.
var DefaultColumns = Columns{Title: "Workstream", LinearURL: "Linear project", Owner: "Owner (E2E)", Dates: "Dates",
	Status: "Status", Key: "Objective key", DecisionTitle: "Decision", DecisionStatus: "Status"}

// Workstreams reads the workstream rows from pages under cols. hasKey says
// whether any row carries the key column.
func Workstreams(pages []Page, cols Columns) (rows []Workstream, hasKey bool) {
	for _, p := range pages {
		d := p.Props[cols.Dates]
		w := Workstream{PageID: p.ID, URL: p.URL, Archived: p.Archived, Title: p.Props[cols.Title].Text,
			LinearURL: p.Props[cols.LinearURL].Text, Owner: p.Props[cols.Owner].Text, Start: d.Start, End: d.End,
			Status: p.Props[cols.Status].Text}
		if k, ok := p.Props[cols.Key]; ok && cols.Key != "" {
			hasKey = true
			w.Key = k.Text
		}
		rows = append(rows, w)
	}
	if rows == nil {
		rows = []Workstream{}
	}
	return rows, hasKey
}

// Decisions reads the decision rows from pages under cols.
func Decisions(pages []Page, cols Columns) []Decision {
	var out []Decision
	for _, p := range pages {
		if p.Archived {
			continue
		}
		out = append(out, Decision{PageID: p.ID, URL: p.URL, Title: p.Props[cols.DecisionTitle].Text, Status: p.Props[cols.DecisionStatus].Text})
	}
	return out
}
