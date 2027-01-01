// Package gate holds the checks every write and every verify passes, however
// tafereel is reached. The CLI and the MCP server both call it, so a check
// added here holds for both, and neither can drift from the other.
package gate

import (
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// Gate is one agent's access to a workspace.
type Gate struct {
	Repo     kernel.Repo
	Auth     kernel.Auth
	Store    view.Store // the agent's read state: what it last saw of each task
	CodeRoot string     // the code checkout scope and evidence refs are checked against; "" skips those checks with a note
	// Read returns the current folded state; callers pass their cached reader.
	Read func() (*kernel.State, error)
	// Sync brings in what other clones pushed; nil means Repo.Sync. Callers
	// that serialize their syncs pass their own.
	Sync func() error
	// Now stamps the gate's own writes; nil means the wall clock.
	Now func() int64
	// PRMerged says whether the pull request a pr: citation names is merged;
	// nil asks the forge's CLI from CodeRoot. An error means the check is
	// unavailable.
	PRMerged func(ref string) (bool, error)
	// Adding puts a patch's text after the section's text at its base,
	// rather than in place of it.
	Adding bool
	// Shrink lets a patch cut a long section to a small part of its length.
	Shrink bool
	// releasing lets a release undo its claim's status move on a held task:
	// a hold stops the work, never the hand-back.
	releasing bool
}

// at is when the gate's writes happen: 0 lets the kernel read the clock.
func (g Gate) at() int64 {
	if g.Now != nil {
		return g.Now()
	}
	return 0
}

// TaskID is the task a reference names: a short name such as ACME-4132 is
// looked up, anything else is taken as the task id itself.
func (g Gate) TaskID(ref string) string {
	if kernel.ValidKey(ref) {
		if id := g.Repo.KeyTask(ref); id != "" {
			return id
		}
	}
	return ref
}

// Written is what a write reports back.
type Written struct {
	ID     string
	Fence  int
	Notes  []string // checks that could not run, and why
	Missed string   // what changed on the task since the agent's last read
	Key    string   // a filing's short name, when it has one
	Erased string   // a redaction: whose text of what kind on which task, now gone
}

// Append checks e and appends it to s's lane. It refuses with every reason a
// check gives, and carries back what moved on the task since the agent last
// read it, recording that as read, so being current never depends on the
// agent asking again.
func (g Gate) Append(s kernel.Signer, e kernel.Event) (Written, error) {
	if err := kernel.HoldsKey(g.Auth, s); err != nil {
		return Written{}, err
	}
	e.V = 1
	if e.Kind == kernel.KindFile && e.Objective != "" {
		objs, err := g.Repo.Objectives(g.Auth)
		if err != nil {
			return Written{}, err
		}
		if id, err := kernel.ObjectiveRef(objs, e.Objective); err == nil {
			e.Objective = id // otherwise the filing check refuses it with the rest
		}
	}
	if err := e.Validate(); err != nil {
		return Written{}, err
	}
	if e.Kind == kernel.KindResolve && len(e.Rejects) == 0 {
		// Name what the resolve turns down, so it folds after those
		// proposals whatever the clocks say.
		st, err := g.Read()
		if err != nil {
			return Written{}, err
		}
		if t := st.Tasks[e.Task]; t != nil {
			for _, c := range t.Contested {
				if c.Section == e.Section && c.Proposed.ID != e.Winner {
					e.Rejects = append(e.Rejects, c.Proposed.ID)
				}
			}
		}
	}
	at := g.at()
	if at == 0 {
		at = time.Now().Unix()
	}
	if g.Auth != nil && kernel.Retired(g.Auth, s.Agent) {
		// The fold counts what it signed up to the second it was retired;
		// nothing new, even within that second.
		return Written{}, fmt.Errorf("%w: %s was retired and writes nothing more; a person grants it again to restore it", kernel.ErrRole, s.Agent)
	}
	if g.Auth != nil && !kernel.MayWrite(g.Auth, s.Agent, e.Kind, at) {
		// The fold would drop it; say so now rather than write it to vanish.
		return Written{}, fmt.Errorf("%w: %s writes no %s; that takes one of %s", kernel.ErrRole, s.Agent, e.Kind, strings.Join(kernel.RolesFor[e.Kind], ", "))
	}
	if g.Auth != nil && kernel.Scoped(g.Auth, s.Agent) {
		st, err := g.Read()
		if err != nil {
			return Written{}, err
		}
		if why := kernel.OutOfScope(g.Auth, s.Agent, st.Tasks[e.Task], e); why != "" {
			return Written{}, fmt.Errorf("%w: %s", kernel.ErrRole, why)
		}
	}
	if err := keyShaped(eventTexts(e)); err != nil {
		return Written{}, err
	}
	if err := g.fence(s, &e); err != nil {
		return Written{}, err
	}
	var w Written
	var before *kernel.Task // a fields write's task as read, for its reply
	var objective string
	var repos []string
	if repo, _ := kernel.CommitRepo(strings.TrimPrefix(e.Ref, "commit:")); repo != "" {
		objective, repos = g.reposOf(e.Task)
	}
	note, err := kernel.CheckEvidenceRef(e, g.CodeRoot, objective, repos)
	if err != nil {
		return Written{}, err
	}
	w.addNote(note)
	if e.Kind == kernel.KindPatch || e.Kind == kernel.KindFile {
		st, err := g.Read()
		if err != nil {
			return Written{}, err
		}
		if e.Kind == kernel.KindPatch && g.Adding {
			if e.Text, err = added(st, e); err != nil {
				return Written{}, err
			}
		}
		titled, mirror := titleSection(e), mirrorSection(st, s.Agent, e)
		var short []string
		if !g.Shrink {
			short = cut(st, e)
		}
		if why := append(append(append(titled, mirror...), overlong(st, e)...), short...); len(why) > 0 {
			kind := ErrTooLong
			if len(short) > 0 {
				kind = ErrCut
			}
			if len(mirror) > 0 {
				kind = ErrMirrorSection
			}
			if len(titled) > 0 {
				kind = ErrTitleSection
			}
			return Written{}, &kernel.Refusal{Kind: kind, Reasons: why}
		}
		if t := st.Tasks[e.Task]; e.Kind == kernel.KindPatch && t != nil && t.Sections[e.Section] != nil {
			if cur := t.Sections[e.Section].Current; cur.ID != e.Base && cur.Text != e.Text {
				w.addNote(fmt.Sprintf("lands contested: %s is at version %s by %s, not the base you gave; read it, then resolve or patch on that base", e.Section, cur.ID, cur.By))
			}
		}
	}
	if e.Kind == kernel.KindPatch && e.Section == "done-when" {
		st, err := g.Read()
		if err != nil {
			return Written{}, err
		}
		was := ""
		if t := st.Tasks[e.Task]; t != nil && t.Sections["done-when"] != nil {
			was = t.Sections["done-when"].Current.Text
		}
		uncited := uncitedTicks(e.Text, was)
		why, note := g.badCitations(st, e.Text)
		if len(uncited) > 0 {
			return Written{}, &kernel.Refusal{Kind: ErrUncited, Reasons: append(uncited, why...)}
		}
		if len(why) > 0 {
			return Written{}, &kernel.Refusal{Kind: ErrBadCitation, Reasons: why}
		}
		w.addNote(note)
	}
	if kernel.Debits(e.Kind) {
		st, err := g.Read()
		if err != nil {
			return Written{}, err
		}
		if e.Kind == kernel.KindFile {
			objs, err := g.Repo.Objectives(g.Auth)
			if err != nil {
				return Written{}, err
			}
			note, err := kernel.CheckFiling(st, objs, e, g.CodeRoot)
			// An agent's filing (not the import's batch, which brings what
			// Linear already has) is also refused when it looks like an
			// open task, unless it names that task as related.
			if alike := kernel.Alike(st, kernel.Title(e.Sections["spec"]), strings.Fields(strings.ReplaceAll(e.Sections["related"], ",", " "))); len(alike) > 0 {
				var r *kernel.Refusal
				if !errors.As(err, &r) {
					r = &kernel.Refusal{Kind: kernel.ErrBadFiling}
				}
				r.Reasons = append(r.Reasons, alike...)
				err = r
			}
			if err != nil {
				return Written{}, err
			}
			w.addNote(note)
		}
		if err := kernel.CheckBudget(st, e); err != nil {
			return Written{}, err
		}
	}
	if e.Kind == kernel.KindFields || e.Kind == kernel.KindAnswer || e.Kind == kernel.KindComment || e.Kind == kernel.KindStatus || e.Kind == kernel.KindReopen || e.Kind == kernel.KindUnclose || e.Kind == kernel.KindAsk && e.Check != 0 {
		st, err := g.Read()
		if err != nil {
			return Written{}, err
		}
		if err := g.checkOn(st.Tasks[e.Task], &e, s.Agent, time.Now().Unix()); err != nil {
			return Written{}, err
		}
		if e.Kind == kernel.KindFields {
			before = st.Tasks[e.Task]
		}
	}
	if e.Kind != kernel.KindFile {
		if w.Missed, err = g.Missed(e.Task); err != nil {
			return Written{}, err
		}
	}
	// A filing brings its name (an import) or has none, and a fields event
	// may name a task filed without one once another tracker numbers it:
	// tafereel numbers nothing itself while another tracker hands out the
	// same names.
	if e.Kind == kernel.KindFile {
		if err := g.Repo.ReserveTask(s, e.Task, g.at(), g.Auth); err != nil {
			return Written{}, err
		}
	}
	if e.Key != "" {
		if err := g.Repo.ReserveKeys(map[string]string{e.Key: e.Task}); err != nil {
			return Written{}, err
		}
	}
	w.Key = e.Key
	id, err := g.Repo.Append(s, 0, e, g.at())
	w.ID, w.Fence = id, e.Fence
	if err != nil {
		return w, err
	}
	if err := g.ownWrite(e, id); err != nil {
		return w, err
	}
	if e.Kind == kernel.KindFields {
		// The write is applied whole; say what it left, so the writer need
		// not read the task again to know it took.
		now := view.FieldsLine(kernel.FieldsAfter(before, e))
		if now == "" {
			now = "fields: none"
		}
		w.addNote(strings.Replace(now, "fields:", "fields now:", 1))
	}
	if e.Kind == kernel.KindEvidence && strings.HasPrefix(e.Ref, "commit:") {
		if moved, _, err := g.Landed(s, e.Task); err == nil && len(moved) > 0 {
			w.addNote("moved to Merged: every commit its evidence cites is on main")
		}
	}
	return w, nil
}

// ownWrite records the writer as having read what it just wrote, so its
// next diff, and a verify of its own work, do not report it as news.
func (g Gate) ownWrite(e kernel.Event, id string) error {
	c, err := g.Store.Cursor(e.Task)
	if err != nil || c == nil {
		return err
	}
	switch e.Kind {
	case kernel.KindPatch:
		if c.Sections[e.Section] != e.Base {
			return nil // it lands contested, or on a version this agent never saw
		}
		if c.Sections == nil {
			c.Sections = map[string]string{}
		}
		c.Sections[e.Section] = id
	case kernel.KindEvidence, kernel.KindHandoff, kernel.KindComment:
		c.Entries = append(c.Entries, id)
		sort.Strings(c.Entries)
	default:
		return nil
	}
	return g.Store.SaveCursor(e.Task, *c)
}

// Verify passes Done only on the state the verifier has read. A stale read
// is refused with what it missed, now recorded as read, so the retry can
// pass once it has weighed that. The import's source section, Linear's
// copy of the issue, does not make a read stale: what in it bears on Done
// lands in spec and done-when, which do. note says when a check could not run.
func (g Gate) Verify(s kernel.Signer, task string, now int64, acceptRewrite bool) (note string, err error) {
	// Background syncs stretch while a workspace is quiet, so this clone may
	// be up to the longest gap behind. A verify is rare and decides Done, so
	// it always asks the remote first, and refuses if it cannot.
	if !g.Repo.LocalOnly() {
		sync := g.Sync
		if sync == nil {
			sync = func() error { _, err := g.Repo.Sync(); return err }
		}
		// A ref the remote lost or moved back was kept here and named; the
		// sync still reached the remote and applied the rest, and a done
		// marker for a task whose refs it touched is leased on the remote's
		// values, so it fails as moved. Nothing else waits on the repair.
		if err := sync(); err != nil && !errors.Is(err, kernel.ErrRolledBack) {
			return "", fmt.Errorf("not verified: could not check the remote for newer work: %w", err)
		}
	}
	read, err := g.Store.Cursor(task)
	if err != nil {
		return "", err
	}
	missed, err := g.Missed(task, "source")
	if err != nil {
		return "", err
	}
	switch {
	case missed != "" && read == nil:
		// A verifier that never read the task is shown all of it, which is
		// not news since a read it never made.
		return "", fmt.Errorf("not verified: you have not read %s; read its brief before verifying. Here it is, now counted as read; weigh it, then verify again:\n%s", task, missed)
	case missed != "":
		return "", fmt.Errorf("not verified: the task moved since your last read; weigh this, then verify again:\n%s", missed)
	}
	st, err := g.Read()
	if err != nil {
		return "", err
	}
	var why []string
	objective, repos := g.reposOf(task)
	branch, off, gone := kernel.OffMain(st.Tasks[task], g.CodeRoot, repos)
	var unlisted []string
	off = slices.DeleteFunc(off, func(c string) bool {
		repo, _ := kernel.CommitRepo(c)
		if repo != "" && !slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, repo) }) {
			unlisted = append(unlisted, c)
			return true
		}
		return false
	})
	if len(unlisted) > 0 {
		why = append(why, fmt.Sprintf("evidence cites %s, in a repository objective %q does not list among its repos; cite it bare as commit:<sha> if your code checkout has it, or a person or their planner adds the repository with tafereel objective -repos, then verify again", strings.Join(unlisted, ", "), objective))
	}
	if len(gone) > 0 {
		note = "not checked, as no checkout has them and the done-when ticked since cites the history that is left: " + strings.Join(gone, ", ")
	}
	var offRepo []string
	off = slices.DeleteFunc(off, func(c string) bool {
		if repo, _ := kernel.CommitRepo(c); repo != "" {
			offRepo = append(offRepo, c)
			return true
		}
		return false
	})
	if len(offRepo) > 0 {
		why = append(why, fmt.Sprintf("evidence cites %s, not reached by its repository's default branch yet (or the repository is unreachable); merge it, then verify again", strings.Join(offRepo, ", ")))
	}
	switch {
	case len(off) > 0:
		why = append(why, fmt.Sprintf("evidence cites %s, not on main (the default branch) in any code checkout here (%s) yet; merge it (or fetch the checkout it was merged in), then verify again; a commit merged in a repository with no checkout here is cited as commit:<owner>/<repo>@<sha> once the task's objective lists that repository",
			strings.Join(off, ", "), strings.Join(kernel.Roots(g.CodeRoot), ", ")))
	case branch == "" && citesCommit(st.Tasks[task]):
		note = "on-main check unavailable: no code checkout with a main branch (give -code), so cited commits were not checked"
	}
	if t := st.Tasks[task]; t != nil && strings.EqualFold(t.Status, "Dark") && !proofSince(t, t.StatusAt) {
		why = append(why, "task is Dark, merged behind a flag that is off: record evidence since it went dark, with a run: showing the flag on or the commit: turning it on, then verify again")
	}
	if t := st.Tasks[task]; t != nil && t.LastReopen() != nil && !proofSince(t, t.LastReopen().At+1) {
		why = append(why, "task was reopened by "+t.LastReopen().By+" ("+t.LastReopen().Text+"): record evidence of the fix since then, then verify again")
	}
	if t := st.Tasks[task]; t != nil && t.Sections["done-when"] != nil {
		bad, citeNote := g.badCitations(st, t.Sections["done-when"].Current.Text)
		why = append(why, bad...)
		if citeNote != "" {
			note = strings.TrimPrefix(note+"; "+citeNote, "; ")
		}
	}
	unmerged, prNote := g.unmergedPRs(st.Tasks[task])
	if len(unmerged) > 0 {
		why = append(why, fmt.Sprintf("done-when cites pull request %s, not merged yet; merge it, then verify again", strings.Join(unmerged, ", ")))
	}
	if prNote != "" {
		note = strings.TrimPrefix(note+"; "+prNote, "; ")
	}
	return note, g.Repo.VerifyWith(s, task, st, now, g.Auth, why, acceptRewrite)
}

// proofSince says t has evidence carrying a ref recorded at or after at:
// what a Dark task needs once its flag is on, and a reopened task once the
// miss is fixed.
func proofSince(t *kernel.Task, at int64) bool {
	for _, e := range t.Evidence {
		if e.Ref != "" && e.At >= at {
			return true
		}
	}
	return false
}

// unmergedPRs lists the pull requests t's ticked done-when items cite that
// are not merged. One that cannot be checked passes, and note says so.
func (g Gate) unmergedPRs(t *kernel.Task) (unmerged []string, note string) {
	if t == nil || t.Sections["done-when"] == nil {
		return nil, ""
	}
	merged := g.PRMerged
	if merged == nil {
		merged = g.forgePRMerged
	}
	var unchecked []string
	for _, line := range strings.Split(t.Sections["done-when"].Current.Text, "\n") {
		kind, ref, ok := kernel.Citation(line)
		if !ok || kind != "pr" || slices.Contains(unmerged, ref) || slices.Contains(unchecked, ref) {
			continue
		}
		switch m, err := merged(ref); {
		case err != nil:
			unchecked = append(unchecked, ref)
		case !m:
			unmerged = append(unmerged, ref)
		}
	}
	if len(unchecked) > 0 {
		note = "merge check unavailable for pull request " + strings.Join(unchecked, ", ")
	}
	return unmerged, note
}

// forgePRMerged asks GitHub's CLI, run in the code checkout, whether a pull
// request (a number, owner/repo#number or URL) is merged.
func (g Gate) forgePRMerged(ref string) (bool, error) {
	if g.CodeRoot == "" {
		return false, errors.New("no code checkout")
	}
	args, err := prViewArgs(ref)
	if err != nil {
		return false, err
	}
	cmd := exec.Command("gh", args...)
	cmd.Dir = kernel.Roots(g.CodeRoot)[0]
	cmd.Env = kernel.Environ()
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

// prRef is what a pr: citation may name: a number, owner/repo#number, or a
// GitHub pull request URL. Anything else never reaches gh, so a citation
// cannot pass gh a flag of its own.
var prRef = regexp.MustCompile(`^(?:[0-9]+|[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[0-9]+|https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+)$`)

// prViewArgs is gh's arguments for asking whether ref is merged, or an
// error when ref is not a pull request reference.
func prViewArgs(ref string) ([]string, error) {
	if !prRef.MatchString(ref) || strings.HasPrefix(ref, "-") {
		return nil, fmt.Errorf("%q is not a pull request number, owner/repo#number or URL", ref)
	}
	tail := []string{"--json", "mergedAt", "--jq", ".mergedAt != null"}
	if repo, n, ok := strings.Cut(ref, "#"); ok {
		return append([]string{"pr", "view", "-R", repo}, append(tail, "--", n)...), nil
	}
	return append([]string{"pr", "view"}, append(tail, "--", ref)...), nil
}

// reposOf is task's objective and the repositories it lists, which its
// evidence may cite a commit in by name; none when either cannot be read.
func (g Gate) reposOf(task string) (string, []string) {
	st, err := g.Read()
	if err != nil || st.Tasks[task] == nil {
		return "", nil
	}
	id := st.Tasks[task].Objective
	objs, err := g.Repo.Objectives(g.Auth)
	if err != nil {
		return id, nil
	}
	return id, objs[id].Repos
}

// citesCommit says t has evidence citing a commit.
func citesCommit(t *kernel.Task) bool {
	if t == nil {
		return false
	}
	for _, e := range t.Evidence {
		if strings.HasPrefix(e.Ref, "commit:") {
			return true
		}
	}
	return false
}

// Ready checks a task can be queued, then queues it.
func (g Gate) Ready(s kernel.Signer, task, objective string, priority int, now int64) error {
	return g.ReadyAll(s, []kernel.Lease{{Task: task, Objective: objective, Priority: priority}}, now)
}

// ReadyAll checks every task in ls can be queued, then queues them all in
// one transaction (kernel.MakeReadyAll).
func (g Gate) ReadyAll(s kernel.Signer, ls []kernel.Lease, now int64) error {
	st, err := g.Read()
	if err != nil {
		return err
	}
	for _, l := range ls {
		if err := kernel.CheckReady(st, l.Task); err != nil {
			return err
		}
	}
	if err := g.readyCaps(s.Agent, ls, now); err != nil {
		return err
	}
	return g.Repo.MakeReadyAll(g.Auth, s, ls, now)
}

// Reprioritize checks the signer's priority cap, then changes a ready
// task's priority (kernel.Reprioritize).
func (g Gate) Reprioritize(s kernel.Signer, task string, priority int, now int64) error {
	if m, capped, _ := kernel.ReadyLimits(g.Auth, s.Agent); capped && priority > m {
		return fmt.Errorf("%w: %s may set priority %d at most; a person raises %s higher", ErrCapped, s.Agent, m, task)
	}
	return g.Repo.Reprioritize(s, task, priority, g.Auth, now)
}

// ErrCapped is a ready or reprioritize past the signer's caps in the
// policy (kernel.Delegation MaxPriority, ReadiesPerDay). The task can still
// be filed, unqueued, for someone else to ready.
var ErrCapped = errors.New("past this agent's ready cap")

// readyCaps refuses, with every reason at once, readies above the signer's
// priority cap or past its readies for the UTC day.
func (g Gate) readyCaps(agent string, ls []kernel.Lease, now int64) error {
	m, capped, perDay := kernel.ReadyLimits(g.Auth, agent)
	var why []error
	if capped {
		for _, l := range ls {
			if l.Priority > m {
				why = append(why, fmt.Errorf("%w: %s may ready at priority %d at most, not %d (%s); a person raises it higher", ErrCapped, agent, m, l.Priority, l.Task))
			}
		}
	}
	if perDay > 0 {
		day := now - now%86400
		n, err := g.Repo.ReadiedSince(agent, day)
		if err != nil {
			return err
		}
		if n+len(ls) > perDay {
			why = append(why, fmt.Errorf("%w: %s has readied %d of its %d tasks today (UTC); file the rest unqueued", ErrCapped, agent, n, perDay))
		}
	}
	return errors.Join(why...)
}

// Missed is the diff of a task since the agent's last read (its brief if it
// never read one), recorded as read. An unfiled task has nothing to miss;
// the write itself reports it. A section in skip moving alone is not missed.
func (g Gate) Missed(task string, skip ...string) (string, error) {
	st, err := g.Read()
	if err != nil {
		return "", err
	}
	t := st.Tasks[task]
	if t == nil {
		return "", nil
	}
	l, err := g.Repo.LeaseOf(task, g.Auth)
	if err != nil {
		return "", err
	}
	since, err := g.Store.Cursor(task)
	if err != nil {
		return "", err
	}
	if since != nil && len(skip) > 0 {
		c := *since
		c.Sections = maps.Clone(since.Sections)
		for _, name := range skip {
			if sec := t.Sections[name]; sec != nil {
				c.Sections[name] = sec.Current.ID
			}
		}
		since = &c
	}
	r := view.Diff(t, l, since, view.DiffMax)
	if r.Text == "" {
		return "", nil
	}
	return r.Text, g.Store.SaveCursor(task, view.CursorOf(t, l))
}

func (w *Written) addNote(n string) {
	if n != "" {
		w.Notes = append(w.Notes, n)
	}
}

// checkOn runs the checks a fields, answer, comment, status, reopen or unclose event meets against
// the task as it stands, for Append and AppendBatch alike.
func (g Gate) checkOn(t *kernel.Task, e *kernel.Event, agent string, now int64) error {
	if e.Kind == kernel.KindStatus {
		if err := g.checkStatus(t, e, agent, now); err != nil {
			return err
		}
		kernel.AfterUnclose(t, e)
		return nil
	}
	if t == nil {
		return fmt.Errorf("no task %s", e.Task)
	}
	if e.Kind == kernel.KindAnswer {
		if err := kernel.CheckAnswer(t, e.Answers); err != nil {
			return err
		}
		e.Answers = kernel.AskID(t, e.Answers)
		return nil
	}
	if e.Kind == kernel.KindAsk {
		// A defective check goes to whoever wrote the task unless the asker
		// names someone: the planner decides what Done means.
		if e.To == "" && t.FiledBy != agent {
			e.To = t.FiledBy
		}
		_, err := kernel.CheckDefect(t, e.Check)
		return err
	}
	if e.Kind == kernel.KindComment {
		now := g.at()
		if now == 0 {
			now = time.Now().Unix()
		}
		return kernel.CheckComment(t, g.Auth, *e, func() (*kernel.Directory, error) { return g.Repo.ReadDirectory(g.Auth) }, now)
	}
	if e.Kind == kernel.KindReopen {
		return kernel.CheckReopen(t, e, agent)
	}
	if e.Kind == kernel.KindUnclose {
		return kernel.CheckUnclose(kernel.StatusesOf(g.Auth), t, e)
	}
	return errors.Join(kernel.CheckFields(t, *e, agent), kernel.CheckWho(g.Auth, *e, func() (*kernel.Directory, error) { return g.Repo.ReadDirectory(g.Auth) }))
}

// Redact deletes the free text of the event named id. Only a person's own
// agent may, as only a person may decide what is erased. It syncs first, so
// the text store it rewrites is the remote's, and refuses with every reason
// at once.
func (g Gate) Redact(s kernel.Signer, id string, now int64) (Written, error) {
	if err := kernel.HoldsKey(g.Auth, s); err != nil {
		return Written{}, err
	}
	if !g.Repo.LocalOnly() {
		sync := g.Sync
		if sync == nil {
			sync = func() error { _, err := g.Repo.Sync(); return err }
		}
		if err := sync(); err != nil {
			return Written{}, fmt.Errorf("not redacted: could not reach the remote, which holds the text too: %w", err)
		}
	}
	var why []error
	if !g.Auth.Can(s.Agent, kernel.RolePersonal, now) {
		why = append(why, fmt.Errorf("not redacted: only a person's own agent may redact, and %s is not one", s.Agent))
	}
	target, err := g.Repo.EventByID(id, g.Auth)
	if err != nil {
		why = append(why, fmt.Errorf("not redacted: %w", err))
	} else if len(target.Texts) == 0 {
		why = append(why, fmt.Errorf("not redacted: %s keeps its text inside the signed event (written before texts could be redacted, or it has none)", id))
	}
	if len(why) > 0 {
		return Written{}, errors.Join(why...)
	}
	oid, err := g.Repo.Redact(s, 0, target, now)
	if err != nil {
		return Written{}, err
	}
	return Written{ID: oid, Erased: fmt.Sprintf("the text of %s's %s on %s; every reader now gets %s", target.Agent, target.Kind, target.Task, kernel.RedactedText)}, nil
}

// Claim takes a ready task by id, refusing one delegated or assigned to
// someone else (kernel.MayTake). A worker may claim a task it filed with a
// done-when that was never queued: it is queued for the claim, no planner
// needed.
func (g Gate) Claim(s kernel.Signer, task string, ttl, now int64, scopes ...string) (kernel.Lease, error) {
	ttl = capped(ttl)
	st, err := g.Read()
	if err != nil {
		return kernel.Lease{}, err
	}
	t := st.Tasks[task]
	if t != nil && t.Closed != nil {
		// Closed while held, a release can leave it queued: still not work.
		return kernel.Lease{}, notReady(task + " is closed as " + t.ClosedAs)
	}
	if err := kernel.MayTake(t, s.Agent); err != nil {
		return kernel.Lease{}, fmt.Errorf("not claimed: %w", err)
	}
	// The wall next passes over is a wall by name too: a claim that only
	// meets it again hands the task back for the same reason.
	if why := kernel.WaitingOn(t); why != "" {
		return kernel.Lease{}, fmt.Errorf("not claimed: %s", why)
	}
	if t != nil && g.Auth != nil {
		if why := kernel.OutOfScope(g.Auth, s.Agent, t, kernel.Event{}); why != "" {
			return kernel.Lease{}, fmt.Errorf("not claimed: %s", why)
		}
	}
	l, err := g.ownLease(task, func() (kernel.Lease, error) { return g.Repo.Claim(s, task, ttl, now, g.Auth, scopes...) })
	if errors.Is(err, kernel.ErrNotReady) && t != nil && t.FiledBy == s.Agent && kernel.CheckReady(st, task) == nil {
		if g.Repo.ReadyOwn(g.Auth, s, task, t.Objective, now) == nil {
			l, err = g.ownLease(task, func() (kernel.Lease, error) { return g.Repo.Claim(s, task, ttl, now, g.Auth, scopes...) })
		}
	}
	// A lease that ran out is reaped by the claimant on the way in: any agent
	// may reap one, and its expiry is already proven, so naming the task is
	// enough to take it over.
	// Reap refuses a live lease and a task nobody claimed.
	if errors.Is(err, kernel.ErrNotReady) && g.Repo.Reap(s, task, now, g.Auth) == nil {
		l, err = g.ownLease(task, func() (kernel.Lease, error) { return g.Repo.Claim(s, task, ttl, now, g.Auth, scopes...) })
	}
	if errors.Is(err, kernel.ErrNotReady) {
		err = g.whyNotReady(task, now)
	}
	return l, err
}

// held refuses work on a task a person holds (kernel.KindHold), naming who
// held it, when and why.
func (g Gate) held(task string) error {
	if g.releasing {
		return nil
	}
	st, err := g.Read()
	if err != nil {
		return err
	}
	return kernel.Held(st.Tasks[task])
}

// notReady is a not-ready refusal that names its cause.
type notReady string

func (n notReady) Error() string        { return "not ready: " + string(n) }
func (n notReady) Is(target error) bool { return target == kernel.ErrNotReady }

// whyNotReady reads the task again after a lost claim and names the one
// cause that applies, so the agent knows whether to wait, ask a planner or
// move on.
func (g Gate) whyNotReady(task string, now int64) error {
	// A claim lost to another clone leaves this one a sync behind, still
	// showing the task ready: fetch first, so the refusal names the holder.
	if !g.Repo.LocalOnly() {
		_, _ = g.Repo.Sync()
	}
	st, err := g.Read()
	if err != nil {
		return err
	}
	t := st.Tasks[task]
	l, err := g.Repo.LeaseOf(task, g.Auth)
	if err != nil {
		return err
	}
	switch {
	case t == nil:
		return notReady("no task " + task + " is filed")
	case t.Done != nil:
		return notReady(task + " is done")
	case t.Closed != nil:
		return notReady(task + " is closed as " + t.ClosedAs)
	case l != nil && l.State == "claimed" && l.Expires > now:
		return notReady(fmt.Sprintf("%s is claimed by %s until %s", task, l.Holder, time.Unix(l.Expires, 0).UTC().Format(time.RFC3339)))
	case l != nil && l.State == "claimed":
		return notReady(fmt.Sprintf("%s is claimed by %s, whose lease expired at %s; a reap returns it to the queue", task, l.Holder, time.Unix(l.Expires, 0).UTC().Format(time.RFC3339)))
	case t.Sections["done-when"] == nil || strings.TrimSpace(t.Sections["done-when"].Current.Text) == "":
		return notReady(task + " has no done-when; a planner patches one in, then readies it")
	default:
		return notReady(task + " is not on the ready queue; a planner readies it")
	}
}

// Renew extends the lease the agent holds; a step, when given, replaces the
// lease's current one and its time, and without one both are kept. A ttl of
// 0 renews by the lease's own length, as the heartbeat does, so a renew that
// names no length never shortens a long lease to a default.
func (g Gate) Renew(s kernel.Signer, task string, ttl, now int64, doing ...string) (kernel.Lease, error) {
	return g.RenewWith(s, task, ttl, now, strings.Join(doing, " "), nil)
}

// RenewWith is Renew that also declares scopes the work will touch; they
// join the lease's own and are never dropped, and another fleet's live lease
// naming one raises a tangle at the next pulse.
func (g Gate) RenewWith(s kernel.Signer, task string, ttl, now int64, step string, scopes []string) (kernel.Lease, error) {
	if err := g.held(task); err != nil {
		return kernel.Lease{}, fmt.Errorf("not renewed: %w", err)
	}
	if ttl <= 0 {
		l, err := g.Repo.LeaseOf(task, g.Auth)
		if err != nil {
			return kernel.Lease{}, err
		}
		if l != nil {
			ttl = l.Expires - l.At
		}
	}
	ttl = capped(ttl)
	return g.ownLease(task, func() (kernel.Lease, error) { return g.Repo.RenewWith(s, task, ttl, now, g.Auth, step, scopes) })
}

// MaxLease is the longest lease, in seconds, a claim, next or renew gets: a
// longer ask is cut to it, so an agent that dies holding a task blocks it
// for at most an hour. A longer wait renews again.
const MaxLease = 3600

func capped(ttl int64) int64 { return min(ttl, MaxLease) }

// VerifyNote is what next says when it offers a task as a verify
// (kernel.StateToVerify): no lease was taken, so the agent verifies it. The
// task may never have been verified, or have a verdict that stopped counting;
// the brief's done line says which, so the note claims neither.
func VerifyNote(l kernel.Lease, verb func(string) string) string {
	if l.State != kernel.StateToVerify {
		return ""
	}
	return fmt.Sprintf("no lease taken: %s waits to be checked and you never held it; read it with %s and check it with %s", l.Task, verb("brief"), verb("verify"))
}

// ScopeNote is what a claim that declared no scopes is told in a workspace
// more than one person shares: renew names the scopes once the brief is
// read, so another fleet's lease on them raises a tangle. how is the form
// of that renew the caller reads ("tafereel renew -scope <a,b>").
func (g Gate) ScopeNote(l kernel.Lease, how string) string {
	p, ok := g.Auth.(*kernel.Policy)
	if !ok || len(p.Doc.People) < 2 || len(l.Scopes) > 0 {
		return ""
	}
	return "declare what you will touch with " + how + " once you have read the brief"
}

// CheckNote is what a claim of a task waiting to be checked (kernel.Checking)
// is told when another agent built it as its delegate: the claimer holds it
// as that work's verifier, not as a second builder, so a planet that keeps
// off another's delegated work does not read the lease as a misroute.
func (g Gate) CheckNote(l kernel.Lease, verb func(string) string) string {
	st, err := g.Read()
	if err != nil {
		return ""
	}
	t := st.Tasks[l.Task]
	if t == nil || !kernel.Checking(t) {
		return ""
	}
	d := t.Fields["delegate"]
	if d == "" || d == l.Holder {
		return ""
	}
	return fmt.Sprintf("%s waits to be checked and %s built it as its delegate: you hold it as its verifier, so check its done-when and %s it, or release it", l.Task, d, verb("verify"))
}

// CutNote names a cut lease for the asker, so a shorter lease is never a
// surprise; empty when ttl is within the cap.
func CutNote(ttl int64) string {
	if ttl <= MaxLease {
		return ""
	}
	return fmt.Sprintf("asked for %ds, cut to the %ds cap; renew again before it expires for a longer wait", ttl, MaxLease)
}

func (g Gate) renew(s kernel.Signer, task string, ttl, now int64, doing ...string) (kernel.Lease, error) {
	ttl = capped(ttl)
	return g.ownLease(task, func() (kernel.Lease, error) { return g.Repo.Renew(s, task, ttl, now, g.Auth, doing...) })
}

// ownLease runs move, the agent's own lease transition, and records the new
// lease as read when the agent had read the one it replaced, so its next
// write does not report its own claim or renew as missed. A lease that moved
// before it read it stays news.
func (g Gate) ownLease(task string, move func() (kernel.Lease, error)) (kernel.Lease, error) {
	before, err := g.Repo.LeaseOf(task, g.Auth)
	if err != nil {
		return kernel.Lease{}, err
	}
	l, err := move()
	if err != nil || before == nil {
		return l, err
	}
	c, err := g.Store.Cursor(task)
	if err != nil || c == nil || c.Lease != before.OID {
		return l, err
	}
	after, err := g.Repo.LeaseOf(task, g.Auth)
	if err != nil || after == nil {
		return l, err
	}
	c.Lease = after.OID
	return l, g.Store.SaveCursor(task, *c)
}

// Next takes the best ready task the agent may take that p wants
// (kernel.Repo.ClaimNext), passing over checks a promotion to main has
// not yet released (kernel.WaitingOnMain).
func (g Gate) Next(s kernel.Signer, p kernel.Pick, ttl, now int64) (kernel.Lease, error) {
	ttl = capped(ttl)
	st, err := g.Read()
	if err != nil {
		return kernel.Lease{}, err
	}
	p.Unpromoted = map[string]bool{}
	for _, id := range kernel.WaitingOnMain(st, g.CodeRoot) {
		p.Unpromoted[id] = true
	}
	return g.Repo.ClaimNext(s, st, p, ttl, now, g.Auth)
}

// releaseRetry is how long a release the host refused waits before its one
// retry.
var releaseRetry = 5 * time.Second

// Release hands a held task back. With no note it takes a handoff the
// releasing agent already wrote on the task; with neither it refuses,
// naming both ways to give one.
func (g Gate) Release(s kernel.Signer, task, handoff string, now int64) error {
	return g.ReleaseWhy(s, task, handoff, "", now)
}

// ReleaseWhy is Release with a stall reason, one of kernel.StallReasons,
// carried on the handoff note it writes; "" for none.
func (g Gate) ReleaseWhy(s kernel.Signer, task, handoff, reason string, now int64) error {
	if reason != "" {
		if _, ok := kernel.StallReasons[reason]; !ok {
			return fmt.Errorf("reason %q is not one of %s", reason, kernel.StallReasonList())
		}
		if strings.TrimSpace(handoff) == "" {
			return fmt.Errorf("a reason goes on a handoff note: give one with it")
		}
	}
	// The claim's status move is undone first, under the lease: once the
	// lease is handed back a worker may write no status on the task.
	if err := keyShaped(map[string]string{"handoff": handoff}); err != nil {
		return err
	}
	if err := g.handoffReady(s, task, handoff); err != nil {
		return err
	}
	before, err := g.Repo.LeaseOf(task, g.Auth)
	if err != nil {
		return err
	}
	if before != nil && before.State == "claimed" && before.Expires <= now {
		// Its own lease ran out and nobody reaped it: renew it for the
		// moment the release takes, conditioned on that lease, so a reap
		// that landed first still wins.
		if _, err := g.renew(s, task, 60, now); err != nil {
			return err
		}
		if before, err = g.Repo.LeaseOf(task, g.Auth); err != nil {
			return err
		}
	}
	g.releasing = true
	if err := g.Unclaimed(s, task); err != nil {
		return err
	}
	if err := g.release(s, task, handoff, reason, now); err != nil {
		// The host refused the push past its own backoff: try once more a
		// little later. release finds the handoff it already wrote and
		// hands the task back under it, so the note is never written twice.
		// A lost race is never retried.
		if !errors.Is(err, kernel.ErrPushFailed) {
			return err
		}
		time.Sleep(releaseRetry)
		if err := g.release(s, task, handoff, reason, now); err != nil {
			return err
		}
	}
	// A task closed while this agent held it goes back to no queue.
	if st, err := g.Read(); err == nil {
		if t := st.Tasks[task]; t != nil && t.Closed != nil {
			if err := g.Repo.Unready(s, task, now); err != nil {
				return err
			}
		}
	}
	return g.ownRelease(s.Agent, task, handoff, before)
}

// ownRelease records the agent's own handoff, and the lease it handed back
// when it had read that lease, as read, so its next write on the task does
// not report its own release as missed.
func (g Gate) ownRelease(agent, task, handoff string, before *kernel.Lease) error {
	c, err := g.Store.Cursor(task)
	if err != nil || c == nil {
		return err
	}
	if before != nil && c.Lease == before.OID {
		after, err := g.Repo.LeaseOf(task, g.Auth)
		if err != nil {
			return err
		}
		c.Lease = ""
		if after != nil {
			c.Lease = after.OID
		}
	}
	st, err := g.Read()
	if err != nil {
		return err
	}
	if t := st.Tasks[task]; t != nil && strings.TrimSpace(handoff) != "" {
		for _, h := range t.Handoffs {
			if h.By == agent && strings.TrimSpace(h.Text) == strings.TrimSpace(handoff) && !slices.Contains(c.Entries, h.ID) {
				c.Entries = append(c.Entries, h.ID)
			}
		}
		sort.Strings(c.Entries)
	}
	return g.Store.SaveCursor(task, *c)
}

// handoffReady refuses a release that has no handoff to go with it, before
// anything is written.
func (g Gate) handoffReady(s kernel.Signer, task, handoff string) error {
	if strings.TrimSpace(handoff) != "" {
		return nil
	}
	st, err := g.Read()
	if err != nil {
		return err
	}
	if t := st.Tasks[task]; t != nil && slices.ContainsFunc(t.Handoffs, func(h kernel.Entry) bool { return h.By == s.Agent }) {
		return nil
	}
	return fmt.Errorf("%w: pass it with -text, or write one with tafereel handoff first", kernel.ErrNoHandoff)
}

func (g Gate) release(s kernel.Signer, task, handoff, reason string, now int64) error {
	st, err := g.Read()
	if err != nil {
		return err
	}
	t := st.Tasks[task]
	if strings.TrimSpace(handoff) != "" {
		// A release that wrote its handoff and then lost the race is retried
		// with the same text: hand the task back without writing it twice.
		if t != nil && slices.ContainsFunc(t.Handoffs, func(h kernel.Entry) bool {
			return h.By == s.Agent && strings.TrimSpace(h.Text) == strings.TrimSpace(handoff) && h.Reason == reason
		}) {
			return g.Repo.ReleaseNoted(s, task, now, g.Auth)
		}
		return g.Repo.ReleaseWhy(s, task, handoff, reason, now, g.Auth)
	}
	return g.Repo.ReleaseNoted(s, task, now, g.Auth) // handoffReady found its handoff
}
