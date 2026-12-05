// Package drift compares tafereel's objectives with the records they mirror
// in a planning tool above tafereel (a Notion database of workstreams and
// one of decisions) and in Linear (an initiative's projects), joined only on
// stored ids: an objective's refs, and the Linear URL a workstream row
// carries. It reads and reports; it writes nowhere. A source that cannot be
// read is reported as such, and the rest still runs.
package drift

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Objective is what the report needs of one tafereel objective.
type Objective struct {
	ID    string
	Title string
	Refs  map[string]string
	Open  int // its tasks not yet done or closed
}

// Workstream is one row of the planning tool's workstream database.
type Workstream struct {
	PageID    string
	URL       string
	Title     string
	LinearURL string // the row's link to its Linear project
	Owner     string
	Start     string // YYYY-MM-DD, or ""
	End       string
	Status    string
	Archived  bool
	// Key is the row's tafereel objective key, when the database has
	// such a column (HasKey).
	Key string
}

// Decision is one row of the planning tool's decision database.
type Decision struct {
	PageID string
	URL    string
	Title  string
	Status string // Decided marks it settled
}

// Project is one Linear project under the initiative.
type Project struct {
	ID, SlugID, URL, Name, Lead, Start, Target, Status, StatusType string
	Archived, HasIssues                                            bool
}

// Inputs is everything one report compares. A nil Notion or Linear side
// was not readable; its Why says why.
type Inputs struct {
	Objectives  []Objective
	Workstreams []Workstream // nil with NotionWhy set: Notion not readable
	Decisions   []Decision
	HasKey      bool // the workstream database has an objective key column
	NotionWhy   string
	// NotionSkipped marks NotionWhy as a skip, such as a stale snapshot:
	// the Notion checks do not run and no finding says so.
	NotionSkipped bool
	NotionAsOf    time.Time // when the rows were read, for rows from a snapshot
	Projects      []Project // nil with LinearWhy set: Linear not readable
	LinearWhy     string
	// Elsewhere is what became of the projects that objectives outside the
	// initiative name, read wherever they are.
	Elsewhere []Project
	// Cited reports whether any tafereel task or comment mentions s.
	Cited func(s string) bool
}

// Finding is one disagreement, under a kind a reader can count.
type Finding struct {
	Kind    string
	Subject string
	Detail  string
}

// Kinds, in the order the digest lists them.
const (
	Unreadable       = "source not readable"
	NoNotionRef      = "objective with no notion ref"
	RefMissing       = "ref names no record"
	RefArchived      = "ref names an archived record"
	RefDuplicate     = "one ref on two objectives"
	NotImported      = "Linear project with no objective"
	KeyDuplicate     = "two Notion rows carry one key"
	KeyUnavailable   = "Notion rows carry no objective key"
	LinearURLEmpty   = "workstream with no Linear URL"
	LinearURLBad     = "workstream Linear URL does not parse"
	LinearURLReused  = "one Linear URL on two workstreams"
	LinearURLUnknown = "workstream Linear URL names no project"
	FieldDiffers     = "Notion and Linear disagree"
	Uncited          = "decided, cited nowhere in tafereel"
	OutOfScope       = "objectives outside the initiative (not checked)"
)

var order = []string{Unreadable, NoNotionRef, RefMissing, RefArchived, RefDuplicate, NotImported,
	KeyDuplicate, KeyUnavailable, LinearURLEmpty, LinearURLBad, LinearURLReused, LinearURLUnknown, FieldDiffers, Uncited, OutOfScope}

// statusMatches is which Linear project status types a workstream status
// agrees with.
var statusMatches = map[string][]string{
	"not started": {"backlog", "planned"},
	"in progress": {"started"},
	"at risk":     {"started", "paused"},
	"live":        {"completed"},
}

// Compare lists every disagreement in in, in a fixed order.
func Compare(in Inputs) []Finding {
	var out []Finding
	add := func(kind, subject, format string, a ...any) {
		out = append(out, Finding{Kind: kind, Subject: subject, Detail: fmt.Sprintf(format, a...)})
	}
	if in.Workstreams == nil && in.NotionWhy != "" && !in.NotionSkipped {
		add(Unreadable, "Notion", "%s", in.NotionWhy)
	}
	if in.Projects == nil && in.LinearWhy != "" {
		add(Unreadable, "Linear", "%s", in.LinearWhy)
	}
	notion := in.Workstreams != nil || in.NotionWhy == ""
	linear := in.Projects != nil || in.LinearWhy == ""

	rows := map[string]Workstream{}
	for _, w := range in.Workstreams {
		rows[normID(w.PageID)] = w
	}
	projects := map[string]Project{}
	bySlug := map[string]Project{}
	for _, p := range in.Projects {
		projects[p.ID] = p
		bySlug[p.SlugID] = p
	}

	byRef := map[string][]string{}
	covered := map[string]bool{}
	outside := 0
	elsewhere := map[string]Project{}
	for _, p := range in.Elsewhere {
		elsewhere[p.ID] = p
	}
	for _, o := range in.Objectives {
		l := linearOf(o)
		// With the initiative read, an objective is checked only when it
		// mirrors one of its projects or one of the workstream rows: the
		// workspace's other objectives are another planning layer's, and
		// are counted, not reported one by one.
		if in.Projects != nil {
			_, mine := projects[l]
			_, row := rows[normID(o.Refs["notion"])]
			if !mine && !(row && o.Refs["notion"] != "") {
				// Work still open under a project Linear has finished
				// with is reported wherever the project went; the rest
				// is counted.
				if p, ok := elsewhere[l]; ok && gone(p) && o.Open > 0 {
					add(RefArchived, o.ID, "linear=%s is %s and outside the initiative, with %d tasks open (%q)", l, goneWord(p), o.Open, p.Name)
				} else {
					outside++
				}
				continue
			}
		}
		n := o.Refs["notion"]
		if n == "" {
			add(NoNotionRef, o.ID, "%q", o.Title)
		} else {
			byRef["notion="+normID(n)] = append(byRef["notion="+normID(n)], o.ID)
			if notion {
				switch w, ok := rows[normID(n)]; {
				case !ok:
					add(RefMissing, o.ID, "notion=%s is no workstream row", n)
				case w.Archived:
					add(RefArchived, o.ID, "notion=%s is archived (%q)", n, w.Title)
				}
			}
		}
		if r := o.Refs["linear"]; r != "" {
			byRef["linear="+r] = append(byRef["linear="+r], o.ID)
		}
		if l == "" {
			continue
		}
		covered[l] = true
		if linear {
			switch p, ok := projects[l]; {
			case !ok:
				add(RefMissing, o.ID, "linear=%s is no project under the initiative", l)
			case gone(p):
				add(RefArchived, o.ID, "linear=%s is %s (%q)", l, goneWord(p), p.Name)
			}
		}
	}
	for _, ref := range sortedKeys(byRef) {
		if ids := byRef[ref]; len(ids) > 1 {
			add(RefDuplicate, ref, "on %s", strings.Join(ids, ", "))
		}
	}
	if outside > 0 {
		add(OutOfScope, fmt.Sprintf("%d objectives", outside), "their Linear project is not under the initiative and no workstream row names them; not checked")
	}
	for _, p := range in.Projects {
		if !covered[p.ID] && !gone(p) {
			why := "never imported"
			if !p.HasIssues {
				why = "it has no issues, and the import makes objectives from issues"
			}
			add(NotImported, p.Name, "%s: %s", p.URL, why)
		}
	}

	if notion && in.Workstreams != nil {
		if in.HasKey {
			keys := map[string][]string{}
			for _, w := range in.Workstreams {
				if w.Key != "" && !w.Archived {
					keys[w.Key] = append(keys[w.Key], w.Title)
				}
			}
			for _, k := range sortedKeys(keys) {
				if len(keys[k]) > 1 {
					add(KeyDuplicate, k, "on %s", strings.Join(keys[k], ", "))
				}
			}
		} else {
			add(KeyUnavailable, "Workstreams", "the database has no objective key column; rows are joined through their Linear URL only")
		}
		urls := map[string][]string{}
		for _, w := range in.Workstreams {
			if w.Archived {
				continue
			}
			if strings.TrimSpace(w.LinearURL) == "" {
				add(LinearURLEmpty, w.Title, "%s", w.URL)
				continue
			}
			slug, ok := ProjectSlug(w.LinearURL)
			if !ok {
				add(LinearURLBad, w.Title, "%q", w.LinearURL)
				continue
			}
			urls[slug] = append(urls[slug], w.Title)
			if !linear || in.Projects == nil {
				continue
			}
			p, ok := bySlug[slug]
			if !ok {
				add(LinearURLUnknown, w.Title, "%s is under no project of the initiative", w.LinearURL)
				continue
			}
			for _, d := range fieldDiffs(w, p) {
				add(FieldDiffers, w.Title, "%s", d)
			}
		}
		for _, s := range sortedKeys(urls) {
			if len(urls[s]) > 1 {
				add(LinearURLReused, s, "on %s", strings.Join(urls[s], ", "))
			}
		}
		for _, d := range in.Decisions {
			if !strings.EqualFold(d.Status, "decided") || in.Cited == nil {
				continue
			}
			if !in.Cited(normID(d.PageID)) && !in.Cited(d.PageID) && (d.URL == "" || !in.Cited(d.URL)) {
				add(Uncited, d.Title, "%s", d.URL)
			}
		}
	}
	rank := map[string]int{}
	for i, k := range order {
		rank[k] = i
	}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Kind] < rank[out[j].Kind] })
	return out
}

// linearOf is the Linear project an objective mirrors: its linear ref, or
// the project an imported objective's id names.
func linearOf(o Objective) string {
	if r := o.Refs["linear"]; r != "" {
		return r
	}
	if p, ok := strings.CutPrefix(o.ID, "lin-"); ok {
		return p
	}
	return ""
}

// gone is a project that is archived, trashed or canceled: finished in
// Linear, so an objective naming it is reported and its absence is not.
func gone(p Project) bool { return p.Archived || p.StatusType == "canceled" }

func goneWord(p Project) string {
	if p.Archived {
		return "archived"
	}
	return "canceled"
}

func fieldDiffs(w Workstream, p Project) []string {
	// Names are not compared: a workstream's is its own label, and the
	// project's is phrased as an outcome.
	var d []string
	if day(w.Start) != day(p.Start) {
		d = append(d, fmt.Sprintf("start: Notion %q, Linear %q", day(w.Start), day(p.Start)))
	}
	if day(w.End) != day(p.Target) {
		d = append(d, fmt.Sprintf("end: Notion %q, Linear target %q", day(w.End), day(p.Target)))
	}
	if norm(w.Owner) != norm(p.Lead) {
		d = append(d, fmt.Sprintf("owner: Notion %q, Linear lead %q", w.Owner, p.Lead))
	}
	if want, ok := statusMatches[norm(w.Status)]; w.Status != "" && (!ok || !contains(want, p.StatusType)) {
		d = append(d, fmt.Sprintf("status: Notion %q, Linear %q (%s)", w.Status, p.Status, p.StatusType))
	}
	return d
}

// ProjectSlug is the slugId at the end of a Linear project URL,
// https://linear.app/<org>/project/<name>-<slugId>.
func ProjectSlug(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host != "linear.app" {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, p := range parts {
		if p == "project" && i+1 < len(parts) {
			seg := parts[i+1]
			slug := seg[strings.LastIndex(seg, "-")+1:]
			if slug != "" {
				return slug, true
			}
		}
	}
	return "", false
}

// Skipped is the line naming a check in skipped instead of failing it, or
// "" when none was.
func Skipped(in Inputs) string {
	if in.NotionSkipped {
		return in.NotionWhy
	}
	return ""
}

// Markdown is the digest a person reads: what was skipped, a count per
// kind, then each finding under its kind.
func Markdown(title string, fs []Finding, skipped string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	if skipped != "" {
		fmt.Fprintf(&b, "%s.\n\n", skipped)
	}
	if len(fs) == 0 {
		b.WriteString("No drift.\n")
		return b.String()
	}
	counts := map[string]int{}
	for _, f := range fs {
		counts[f.Kind]++
	}
	fmt.Fprintf(&b, "%d findings:\n\n", len(fs))
	for _, k := range order {
		if counts[k] > 0 {
			fmt.Fprintf(&b, "- %s: %d\n", k, counts[k])
		}
	}
	last := ""
	for _, f := range fs {
		if f.Kind != last {
			fmt.Fprintf(&b, "\n## %s\n\n", f.Kind)
			last = f.Kind
		}
		fmt.Fprintf(&b, "- %s: %s\n", f.Subject, f.Detail)
	}
	return b.String()
}

// Summary is one line naming the counts and anything skipped, for a
// message to a person.
func Summary(fs []Finding, skipped string) string {
	if skipped != "" {
		skipped = "; " + skipped
	}
	if len(fs) == 0 {
		return "no drift" + skipped
	}
	counts := map[string]int{}
	for _, f := range fs {
		counts[f.Kind]++
	}
	var parts []string
	for _, k := range order {
		if counts[k] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[k], k))
		}
	}
	return fmt.Sprintf("%d findings: %s", len(fs), strings.Join(parts, "; ")) + skipped
}

func normID(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func day(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
