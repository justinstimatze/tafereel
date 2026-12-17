package linear

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// TaskID is the tafereel task for a Linear issue. It comes from the issue's
// uuid, which survives renames and team moves; the ABC-123 identifier does
// not. Two people importing the same workspace derive the same ids.
func TaskID(issueID string) string { return "lin-" + strings.ToLower(issueID) }

// ObjectiveID is the tafereel objective for a Linear project.
func ObjectiveID(projectID string) string { return "lin-" + strings.ToLower(projectID) }

// Plan is what an import would write, worked out from the folded state
// before anything is written.
type Plan struct {
	Objectives []ObjectiveWrite
	Events     []kernel.Event // files, patches and evidence, in order
	Retargets  []Retarget     // imported tasks filed before their project's objective existed
	Closes     []Close
	Omitted    map[string]int // Linear fields not modelled: how many issues had each
}

type ObjectiveWrite struct {
	ID        string
	Objective kernel.Objective
	Set       []string // the date fields it takes from Linear, signed in its trailer
}

type Retarget struct {
	Task, Objective string
}

type Close struct {
	Task, Outcome, Why string
}

// MakePlan works out the writes that bring st up to the issues, as importer.
// It is a pure function of its inputs, so the same workspace and the same
// issues give the same plan, and an unchanged workspace gives an empty one.
//
//   - A project with no objective yet gets one (title and intent). An
//     existing objective is left alone: a person may have changed it. Only a
//     person or their personal agent writes objectives, so when withObjectives
//     is false none is planned, tasks under a missing one are filed under no
//     objective, and a later plan with objectives retargets them.
//   - An issue with no task is filed: spec (title, then the description),
//     the linear-strict sections the description carries, done-when,
//     labels (the names, sorted), release-note "none" for the
//     release-note-none label, and source (the uuid, identifier, url,
//     updatedAt, a content hash, and the parent, delegate, priority and
//     cycle as text).
//   - On a filed task, a section is patched only when its text differs from
//     what this importer last wrote there (source's updated line alone is
//     no difference), and the patch is based on that
//     version. If someone has edited the section in tafereel since, the patch
//     is a contest and neither text is overwritten.
//   - Each comment becomes evidence once, marked unverified. A completed
//     state becomes evidence once, never Done.
//   - An objective takes its project's target date and milestone dates
//     where it has none or still has what the import last set on that
//     field (Fill.Imported); a date edited in tafereel since is kept.
//   - Fields the task lacks are filled from the issue (priority, assignee
//     and delegate through fill.People, cycle, parent, due, estimate,
//     milestone, labels, related and blocks), and a task with no status takes the
//     issue's state when the workflow has an open or active status by that
//     name it can reach. What tafereel already has is never overwritten.
//     A task filed in tafereel, whose issue a push created, takes the
//     issue's short name if it has none.
//   - A canceled issue closes its task. Linear gives duplicates their own
//     state type, duplicate; such an issue, or a canceled one whose state is
//     named Duplicate, closes as a duplicate. A task whose close was taken
//     back in tafereel at or after the issue entered that state is left
//     open: Linear's state is the stale one, and push carries the restored
//     status back. Canceling it in Linear again afterwards closes it again.
func MakePlan(st *kernel.State, objs map[string]kernel.Objective, issues []Issue, importer string, withObjectives bool, fill Fill) Plan {
	p := Plan{Omitted: map[string]int{}}
	seen := map[string]bool{}
	for _, is := range issues {
		if is.Project == nil || seen[is.Project.ID] {
			continue
		}
		seen[is.Project.ID] = true
		id := ObjectiveID(is.Project.ID)
		if !withObjectives {
			continue
		}
		target, ms := projectDates(is.Project)
		cur, ok := objs[id]
		switch {
		case !ok:
			p.Objectives = append(p.Objectives, ObjectiveWrite{ID: id, Objective: kernel.Objective{
				V: 1, Title: strings.TrimSpace(is.Project.Name), Intent: strings.TrimSpace(is.Project.Description),
				Refs: map[string]string{"linear": is.Project.ID}, Target: target, Milestones: ms}, Set: []string{"target", "milestones"}})
		case cur.Refs["linear"] == is.Project.ID && len(cur.Unknown) == 0:
			// Linear's dates are taken where the objective has none, or
			// still has what the import last wrote; a date edited in
			// tafereel since is kept.
			im := fill.Imported[id]
			next, set := cur, []string(nil)
			if (cur.Target == "" || im.Set["target"] && cur.Target == im.Last.Target) && target != cur.Target {
				next.Target, set = target, append(set, "target")
			}
			if (len(cur.Milestones) == 0 || im.Set["milestones"] && slices.Equal(cur.Milestones, im.Last.Milestones)) && !slices.Equal(ms, cur.Milestones) {
				next.Milestones, set = ms, append(set, "milestones")
			}
			if len(set) > 0 {
				p.Objectives = append(p.Objectives, ObjectiveWrite{ID: id, Objective: next, Set: set})
			}
		}
	}
	sort.Slice(p.Objectives, func(i, j int) bool { return p.Objectives[i].ID < p.Objectives[j].ID })
	willExist := map[string]bool{}
	for id := range objs {
		willExist[id] = true
	}
	for _, ow := range p.Objectives {
		willExist[ow.ID] = true
	}

	if fill.Statuses == nil {
		fill.Statuses = kernel.DefaultStatuses
	}
	task := Resolver(st)
	for _, is := range issues {
		id := task(is.ID)
		secs := Sections(is)
		t := st.Tasks[id]
		obj, fromProject := "", ""
		if is.Project != nil && willExist[ObjectiveID(is.Project.ID)] {
			obj, fromProject = ObjectiveID(is.Project.ID), ObjectiveID(is.Project.ID)
		}
		routed := false
		if is.Creator != nil {
			if to := fill.Routes[is.Creator.ID]; to != "" && willExist[to] {
				obj, routed = to, true
			}
		}
		if t == nil {
			p.Events = append(p.Events, kernel.Event{V: 1, Kind: kernel.KindFile, Task: id, Objective: obj, Sections: secs, Key: issueKey(is)})
		} else {
			moveFrom := t.Objective == "" || routed && fromProject != "" && t.Objective == fromProject
			if obj != "" && obj != t.Objective && moveFrom && t.FiledBy == importer {
				p.Retargets = append(p.Retargets, Retarget{Task: id, Objective: obj})
			}
			for _, name := range sortedKeys(secs) {
				last, ok := inLinear(t, name, importer, fill.Pushed)
				if ok && same(name, last.Text, secs[name]) || turnedDown(t, importer, secs[name]) {
					continue
				}
				base := last.ID // "" for a section this importer never wrote
				p.Events = append(p.Events, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: id, Section: name, Base: base, Text: secs[name]})
			}
		}
		for _, ev := range evidence(is) {
			if !hasEvidence(t, importer, ev.marker) {
				p.Events = append(p.Events, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: id, Text: ev.text})
			}
		}
		set, add, missed := fill.issueFields(is)
		for _, m := range missed {
			p.Omitted[m]++
		}
		e := fieldsEvent(t, id, set, add)
		if k := issueKey(is); t != nil && t.Key == "" && k != "" && st.Keys[k] == "" {
			// A task filed in tafereel whose issue a push created takes the
			// issue's name, so an agent asking for it by that name finds it.
			if e == nil {
				e = &kernel.Event{V: 1, Kind: kernel.KindFields, Task: id}
			}
			e.Key = k
		}
		if e != nil {
			p.Events = append(p.Events, *e)
		}
		if es, m := fill.statusEvents(t, id, is); len(es) > 0 {
			p.Events = append(p.Events, es...)
		} else if m != "" {
			p.Omitted[m]++
		}
		closed := is.State.Type == "canceled" || is.State.Type == "duplicate"
		if closed && (t == nil || t.Closed == nil && t.Done == nil && !unclosedSince(t, is)) {
			outcome := "wontdo"
			if is.State.Type == "duplicate" || strings.EqualFold(strings.TrimSpace(is.State.Name), "duplicate") {
				outcome = "duplicate"
			}
			p.Closes = append(p.Closes, Close{Task: id, Outcome: outcome,
				Why: fmt.Sprintf("%s in Linear (%s).", is.State.Name, is.Identifier)})
		}
	}
	return p
}

// unclosedSince says t's close was taken back in tafereel at or after is
// entered its current state, so that state is older than tafereel's word.
func unclosedSince(t *kernel.Task, is Issue) bool {
	u := t.LastUnclose()
	return u != nil && u.At >= stateSince(is)
}

// Empty reports a plan that writes nothing.
func (p Plan) Empty() bool {
	return len(p.Objectives)+len(p.Events)+len(p.Retargets)+len(p.Closes) == 0
}

// same says an imported section's text has not changed. Source's updated
// line alone does not count: Linear moves updatedAt with no edit it records
// (most of a busy team's issues, several times an hour), and rewriting the
// section for it would add an event each time and say nothing.
func same(name, was, now string) bool {
	if name == "source" {
		was, now = dropUpdated(was), dropUpdated(now)
	}
	return unmark(ticks.Replace(normalize(was))) == unmark(ticks.Replace(normalize(now)))
}

// unmark undoes what Linear's editor does to markdown it stores and
// changes nothing it means: a bare name with a domain-like suffix made a
// link to itself ([deploy.sh](<http://deploy.sh>)), a full URL made a
// link to itself ([https://x.org/a](<https://x.org/a>)), a backslash before
// punctuation (\*), and bold, which Linear stores as **tests** whether it
// was sent as that or as __tests__. Text that differs only by these
// is the same text, so an agent's version is not overwritten with Linear's.
func unmark(s string) string {
	s = autolink.ReplaceAllStringFunc(s, func(m string) string {
		g := autolink.FindStringSubmatch(m)
		bare := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(g[1], "https://"), "http://"), "/")
		if g[1] == g[2] || bare == g[2] {
			return g[1]
		}
		return m
	})
	return strings.NewReplacer("**", "", "__", "").Replace(escaped.ReplaceAllString(s, "$1"))
}

var (
	autolink = regexp.MustCompile(`\[([^\]]+)\]\(<?https?://([^)>\s]+?)/?>?\)`)
	escaped  = regexp.MustCompile("\\\\([\\\\*_\\[\\]()#+\\-.!`~>|])")
)

// ticks reads a ticked box as one: Linear's editor stores [X] for the [x]
// an agent's push wrote, and that is no edit.
var ticks = strings.NewReplacer("- [X]", "- [x]")

func dropUpdated(src string) string {
	var keep []string
	for _, l := range strings.Split(src, "\n") {
		if !strings.HasPrefix(l, "updated ") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// lastBy is the newest version of section name that importer wrote, by
// the order the fold recorded, never by time: clocks tie within a second.
// An importer proposal still contested is newer than any of its versions in
// the section, since each is built on the importer's version before it; of
// several, the newest is the one no other names as its base. Otherwise it is
// the importer's last version along the section's supersede chain.
func lastBy(t *kernel.Task, name, importer string) (kernel.Version, bool) {
	var props []kernel.Contest
	for _, c := range t.Contested {
		if c.Section == name && c.Proposed.By == importer {
			props = append(props, c)
		}
	}
	if len(props) > 0 {
		based := map[string]bool{}
		for _, c := range props {
			based[c.Base] = true
		}
		for i := len(props) - 1; i >= 0; i-- {
			if !based[props[i].Proposed.ID] {
				return props[i].Proposed, true
			}
		}
		return props[len(props)-1].Proposed, true
	}
	s := t.Sections[name]
	if s == nil {
		return kernel.Version{}, false
	}
	chain := append(append([]kernel.Version{}, s.History...), s.Current)
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].By == importer {
			return chain[i], true
		}
	}
	return kernel.Version{}, false
}

// turnedDown reports that a judge already rejected exactly this text from
// importer. Rejected versions do not record their section, so this only ever
// compares text; offering it again would only reopen the same contest.
func turnedDown(t *kernel.Task, importer, text string) bool {
	for _, v := range t.Rejected {
		if v.By == importer && normalize(v.Text) == normalize(text) {
			return true
		}
	}
	return false
}

type evidenceText struct{ marker, text string }

// evidence is what an issue says that tafereel keeps as evidence: each
// comment, and a completed state. Each ends with a marker line naming its
// Linear source, which is how a re-import knows it is already there.
func evidence(is Issue) []evidenceText {
	var out []evidenceText
	for _, c := range is.Comments {
		if pushed(c.Body) { // tafereel's own, posted by a push
			continue
		}
		who := "someone"
		if c.User != nil && c.User.Name != "" {
			who = c.User.Name
		}
		m := "linear comment " + c.ID
		out = append(out, evidenceText{m, fmt.Sprintf("From Linear, unverified: %s commented on %s at %s.\n\n%s\n\n%s · %s",
			who, is.Identifier, c.CreatedAt, strings.TrimSpace(c.Body), m, c.URL)})
	}
	if is.State.Type == "completed" {
		m := "linear completed " + is.ID + " " + is.CompletedAt
		out = append(out, evidenceText{m, fmt.Sprintf("Linear says %s is completed (state %s, at %s). This is not Done: a verifier still has to pass it.\n\n%s",
			is.Identifier, is.State.Name, is.CompletedAt, m)})
	}
	return out
}

func hasEvidence(t *kernel.Task, importer, marker string) bool {
	if t == nil {
		return false
	}
	for _, e := range t.Evidence {
		if e.By != importer {
			continue
		}
		if e.Text == marker || strings.HasSuffix(e.Text, "\n"+marker) || strings.Contains(e.Text, "\n"+marker+" · ") {
			return true
		}
	}
	return false
}

// strictSections are linear-strict's named sections, by heading, and the
// tafereel section each becomes.
var strictSections = map[string]string{
	"done when":      "done-when",
	"observed":       "observed",
	"cause":          "cause",
	"fix":            "fix",
	"open questions": "open-questions",
}

var (
	headingRe = regexp.MustCompile(`^(#{1,6})[ \t]+(.*?)[ \t#]*$`)
	fenceRe   = regexp.MustCompile("^(```|~~~)")
	checkRe   = regexp.MustCompile(`^\s*[-*+] \[[ xX]\] `)
)

// Sections splits an issue into tafereel sections. A linear-strict heading
// (Observed, Cause, Fix, Done when, Open questions; any level, any case,
// outside a code fence) becomes its own section, running to the next
// heading of the same or a higher level. With no Done when heading, the
// description's checklist lines become done-when. The rest, after the
// title, is the spec.
func Sections(is Issue) map[string]string {
	out := map[string]string{}
	parts := map[string][]string{}
	target, level, fenced := "spec", 0, false
	for _, line := range strings.Split(strings.ReplaceAll(is.Description, "\r\n", "\n"), "\n") {
		if fenceRe.MatchString(strings.TrimSpace(line)) {
			fenced = !fenced
		}
		if m := headingRe.FindStringSubmatch(line); m != nil && !fenced {
			if name, ok := strictSections[strings.ToLower(strings.TrimSpace(m[2]))]; ok {
				target, level = name, len(m[1])
				continue
			}
			if target != "spec" && len(m[1]) <= level {
				target = "spec"
			}
		}
		parts[target] = append(parts[target], line)
	}
	if _, ok := parts["done-when"]; !ok {
		var spec, checks []string
		fenced = false
		for _, l := range parts["spec"] {
			if fenceRe.MatchString(strings.TrimSpace(l)) {
				fenced = !fenced
			}
			if !fenced && checkRe.MatchString(l) {
				checks = append(checks, strings.TrimSpace(l))
			} else {
				spec = append(spec, l)
			}
		}
		if len(checks) > 0 {
			parts["spec"], parts["done-when"] = spec, checks
		}
	}
	for name, ls := range parts {
		if txt := normalize(strings.Join(ls, "\n")); txt != "" {
			out[name] = txt
		}
	}
	spec := strings.TrimSpace(is.Title)
	if shortened(spec, out["spec"]) { // the push cut the title; the line is whole below
		spec = out["spec"]
	} else if out["spec"] != "" {
		spec += "\n\n" + out["spec"]
	}
	out["spec"] = spec
	if names := labelNames(is); len(names) > 0 {
		out["labels"] = strings.Join(names, ", ")
		if slices.Contains(names, "release-note-none") && !slices.Contains(names, "release-note") {
			out["release-note"] = "none"
		}
	}
	h := sha256.Sum256([]byte(is.Title + "\n" + is.Description))
	src := fmt.Sprintf("linear %s %s\nid %s\nupdated %s\nhash sha256:%s", is.Identifier, is.URL, is.ID, is.UpdatedAt, hex.EncodeToString(h[:]))
	if is.Parent != nil && is.Parent.Identifier != "" {
		src += "\nparent " + is.Parent.Identifier
	}
	if is.Delegate != nil && is.Delegate.Name != "" {
		src += "\ndelegate " + is.Delegate.Name
	}
	if p := int(is.Priority); p >= 1 && p <= 4 {
		src += fmt.Sprintf("\npriority %d (%s)", p, [...]string{"", "urgent", "high", "medium", "low"}[p])
	}
	if is.Cycle != nil && is.Cycle.Number > 0 {
		src += fmt.Sprintf("\ncycle %d", is.Cycle.Number)
	}
	out["source"] = src
	return out
}

// labelNames is an issue's label names, sorted and without repeats, so the
// labels section is the same whatever order Linear lists them in.
func labelNames(is Issue) []string {
	var names []string
	for _, l := range is.Labels.Nodes {
		if n := strings.TrimSpace(l.Name); n != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}

// normalize is the text two versions are compared by: line endings and
// trailing spaces do not count, and runs of blank lines count as one.
func normalize(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	blank := false
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		if l == "" {
			if blank {
				continue
			}
			blank = true
		} else {
			blank = false
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// issueKey is the issue's Linear identifier as the task's short name, so
// ACME-4131 stays ACME-4131; "" when Linear gave none tafereel can hold.
func issueKey(is Issue) string {
	if kernel.ValidKey(is.Identifier) {
		return is.Identifier
	}
	return ""
}

// projectDates are a Linear project's target date and its milestones in
// date order (undated last), as an objective holds them; values tafereel
// would refuse are dropped.
func projectDates(pr *Project) (string, []kernel.Milestone) {
	o := kernel.Objective{V: 1, Title: "x", Target: pr.TargetDate}
	if o.Validate() != nil {
		o.Target = ""
	}
	seen := map[string]bool{}
	for _, n := range pr.Milestones.Nodes {
		m := kernel.Milestone{Name: strings.TrimSpace(n.Name), Date: n.TargetDate}
		if seen[strings.ToLower(m.Name)] || len(o.Milestones) == kernel.MaxMilestones {
			continue
		}
		try := kernel.Objective{V: 1, Title: "x", Milestones: []kernel.Milestone{m}}
		if try.Validate() != nil {
			continue
		}
		seen[strings.ToLower(m.Name)] = true
		o.Milestones = append(o.Milestones, m)
	}
	sort.SliceStable(o.Milestones, func(i, j int) bool {
		a, b := o.Milestones[i], o.Milestones[j]
		if (a.Date == "") != (b.Date == "") {
			return b.Date == ""
		}
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		return a.Name < b.Name
	})
	return o.Target, o.Milestones
}
