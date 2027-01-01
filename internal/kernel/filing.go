package kernel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// ErrBadFiling: a filing names things that do not exist. Its message lists
// every reason at once.
var ErrBadFiling = errors.New("filing refused")

// CheckFiling refuses a filing that would send workers after things that
// are not there, before it is written, with every reason at once:
//
//   - the task id is already filed;
//   - it names an objective no person has written;
//   - its "related" section names a task that is not filed (ids, one per
//     line or comma-separated);
//   - its "scope" section names a path that does not exist under codeRoot
//     (one repo-relative path or glob per line).
//
// codeRoot is the checkout the work happens in. When it is "", the path
// check is unavailable and passes, and the note says so; the other checks
// need only the workspace.
//
// A filing under no objective is allowed: requiring one would impose a way
// of working. When objectives exist, the note names them, so the filer can
// retarget if one fits.
func CheckFiling(st *State, objs map[string]Objective, e Event, codeRoot string) (note string, err error) {
	if e.Kind != KindFile {
		return "", nil
	}
	var why []string
	if st != nil && st.Tasks[e.Task] != nil {
		why = append(why, fmt.Sprintf("task %s is already filed", e.Task))
	}
	if e.Objective != "" {
		if _, err := ObjectiveRef(objs, e.Objective); err != nil {
			why = append(why, err.Error())
		}
	}
	var unfiled []string
	for _, id := range fields(e.Sections["related"]) {
		if st == nil || st.Tasks[id] == nil {
			unfiled = append(unfiled, id)
		}
	}
	if len(unfiled) > 2 {
		// Prose, most likely: one reason, with the form, beats one per word.
		why = append(why, fmt.Sprintf("related holds task ids only, one per line or comma-separated, and %d of its words are not filed tasks; say why in spec", len(unfiled)))
	} else {
		for _, id := range unfiled {
			why = append(why, fmt.Sprintf("related task %s is not filed", id))
		}
	}
	var notes []string
	if e.Objective == "" && len(objs) > 0 {
		var ids []string
		for id := range objs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if len(ids) > 5 {
			ids = append(ids[:5], fmt.Sprintf("and %d more", len(objs)-5))
		}
		notes = append(notes, "filed under no objective; open objectives: "+strings.Join(ids, ", "))
	}
	scope := lines(e.Sections["scope"])
	switch {
	case len(scope) == 0:
	case codeRoot == "":
		notes = append(notes, "scope paths not checked: no code checkout given")
	default:
		for _, p := range scope {
			if why1 := CheckPath(codeRoot, "scope", p); why1 != "" {
				why = append(why, why1)
			}
		}
	}
	note = strings.Join(notes, "; ")
	if len(why) > 0 {
		sort.Strings(why)
		return note, &Refusal{Kind: ErrBadFiling, Reasons: why}
	}
	return note, nil
}

// ErrNoDoneWhen: a task without a done-when cannot be queued for a worker.
var ErrNoDoneWhen = errors.New("no done-when")

// ErrUntriaged is a ready, claim or next on a task still in a triage-stage
// status: filed, not yet sorted.
var ErrUntriaged = errors.New("untriaged")

// CheckReady refuses to queue a task that is not filed, is closed or done,
// or has no done-when checklist. A rough idea can be filed without one, so a
// planner can capture it now and shape it later; it cannot reach a worker
// until a verifier would have something to pass.
func CheckReady(st *State, task string) error {
	t := st.Tasks[task]
	switch {
	case t == nil:
		return fmt.Errorf("task %s is not filed", task)
	case t.Done != nil || t.Closed != nil:
		return fmt.Errorf("task %s has ended", task)
	case t.Untriaged:
		return fmt.Errorf("%w: task %s is in %s, not yet sorted; move it to another status first", ErrUntriaged, task, t.Status)
	case t.Sections["done-when"] == nil || strings.TrimSpace(t.Sections["done-when"].Current.Text) == "":
		return fmt.Errorf("%w: task %s cannot be queued until a patch adds one", ErrNoDoneWhen, task)
	case doneWhenItems(t.Sections["done-when"].Current.Text) == 0:
		return fmt.Errorf("%w: task %s's done-when has no checklist line, so no verifier could pass it; write each check as '- [ ] <claim>'", ErrNoDoneWhen, task)
	}
	return nil
}

// Roots is each code checkout codeRoot names. A fleet whose work spans
// repositories gives several, separated by the path-list separator (":" on
// Unix), as PATH is; a commit is checked in whichever of them has it.
func Roots(codeRoot string) []string {
	var out []string
	for _, r := range filepath.SplitList(codeRoot) {
		if r != "" {
			out = append(out, r)
		}
	}
	return out
}

// CheckPath says what is wrong with p, a path or glob that what (scope, or
// a done-when citation) names in the code checkouts codeRoot names; "" when
// it resolves in any of them.
func CheckPath(codeRoot, what, p string) string {
	clean := filepath.Clean(p)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Sprintf("%s path %s is outside the checkout", what, p)
	}
	why := ""
	for _, root := range Roots(codeRoot) {
		if why = checkPathIn(root, what, p, clean); why == "" {
			return ""
		}
	}
	return why
}

func checkPathIn(root, what, p, clean string) string {
	full := filepath.Join(root, clean)
	if strings.ContainsAny(clean, "*?[") {
		m, err := filepath.Glob(full)
		if err != nil {
			return fmt.Sprintf("%s pattern %s is malformed", what, p)
		}
		if len(m) == 0 {
			return fmt.Sprintf("%s pattern %s matches nothing", what, p)
		}
		return ""
	}
	if _, err := os.Stat(full); err != nil {
		return fmt.Sprintf("%s path %s does not exist", what, p)
	}
	return ""
}

// PathAt says a code checkout codeRoot names has p in commit oid, so a
// citation pinned to a commit resolves even after the file moved or was
// deleted. Only the checkout that has the commit can say yes.
func PathAt(codeRoot, oid, p string) bool {
	for _, root := range Roots(codeRoot) {
		if _, err := (Repo{Dir: root}).git("", "cat-file", "-e", oid+":"+filepath.ToSlash(filepath.Clean(p))); err == nil {
			return true
		}
	}
	return false
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- "))
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func fields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\t' })
}

// ErrBadRef: evidence cites a commit the code checkout does not have, or
// one in a repository its objective does not list or that lacks it.
var ErrBadRef = errors.New("evidence ref refused")

// CheckEvidenceRef checks what a ref can be checked against before it is
// written: a cited commit must exist in the code checkout, so a made-up oid
// cannot make evidence look more checkable than honest evidence without one.
// A commit no checkout has is looked for again after one fetch of each
// checkout's origin. A commit cited as <owner>/<repo>@<sha> is checked in
// that repository's mirror instead, and only when objective, the task's,
// lists the repository in repos. A run, or a bare commit with no checkout
// given, cannot be checked here; it passes, and the note says so. Either
// way a verifier opens the ref itself.
func CheckEvidenceRef(e Event, codeRoot, objective string, repos []string) (note string, err error) {
	if e.Kind != KindEvidence || e.Ref == "" {
		return "", nil
	}
	oid, isCommit := strings.CutPrefix(e.Ref, "commit:")
	if repo, sha := CommitRepo(oid); isCommit && repo != "" {
		return "", checkRepoCommit(repo, sha, objective, repos)
	}
	switch {
	case !isCommit:
		return "run refs are not checked by tafereel; a verifier opens the run", nil
	case codeRoot == "":
		return "commit not checked: no code checkout given", nil
	}
	has := func(root string) bool {
		_, err := (Repo{Dir: root}).git("", "cat-file", "-e", oid+"^{commit}")
		return err == nil
	}
	roots := Roots(codeRoot)
	if slices.ContainsFunc(roots, has) {
		return "", nil
	}
	// The commit is often pushed and only not fetched yet: fetch each
	// checkout's origin once and look again, so the agent need not.
	for _, root := range roots {
		if fetchOrigin(root) && has(root) {
			return "", nil
		}
	}
	return "", fmt.Errorf("%w: commit %s is not in the checkout at %s, even after fetching its origin; if it is in another repository, pass -code with that checkout (several joined by ':')", ErrBadRef, oid, codeRoot)
}

// OffMain is each commit t cites, in an evidence ref or as a done-when
// line's typed commit: citation, that the default branch
// of the code checkout at codeRoot does not contain, and that branch:
// origin's HEAD, else origin/main, else main. With no checkout or none of
// those branches the check is unavailable: branch is "" and nothing is off.
// gone is each commit only older evidence cites that no checkout has, once
// the done-when restates its proof (superseded): it is not off.
// A commit cited as <owner>/<repo>@<sha> is off unless repos, its
// objective's, lists the repository and that repository's default branch,
// fetched into its mirror, reaches it; when only such commits were checked,
// branch is origin's HEAD.
func OffMain(t *Task, codeRoot string, repos []string) (branch string, off, gone []string) {
	if t == nil {
		return "", nil, nil
	}
	var bare, inRepo []string
	for _, c := range citedCommits(t) {
		if repo, _ := CommitRepo(c); repo != "" {
			inRepo = append(inRepo, c)
		} else {
			bare = append(bare, c)
		}
	}
	branch, offSet, missing := offBranch(codeRoot, bare)
	if len(inRepo) > 0 {
		checked, o, m := offInRepos(inRepo, repos)
		if branch == "" && checked {
			branch = "refs/remotes/origin/HEAD"
		}
		if offSet == nil {
			offSet = map[string]bool{}
		}
		for c := range o {
			offSet[c] = true
		}
		for c := range m {
			missing[c] = true
		}
	}
	for _, oid := range citedCommits(t) {
		switch {
		case !offSet[oid]:
		case missing[oid] && superseded(t, oid):
			if !slices.Contains(gone, oid) {
				gone = append(gone, oid)
			}
		case !slices.Contains(off, oid):
			off = append(off, oid)
		}
	}
	return branch, off, gone
}

// superseded says oid is cited only by evidence written before t's current
// done-when, and that done-when cites a commit of its own. A commit in no
// checkout was in one when its evidence was written (CheckEvidenceRef), so
// it went with a history rewrite, such as a squash merge or a squashed
// repository; a done-when ticked since restates the proof in the history
// that is left, and the old commit stops counting. A commit still in a
// checkout but off main is not superseded: that is unmerged work.
func superseded(t *Task, oid string) bool {
	dw := t.Sections["done-when"]
	if dw == nil {
		return false
	}
	own := false
	for _, line := range strings.Split(dw.Current.Text, "\n") {
		if kind, c, ok := Citation(line); ok && kind == "commit" {
			if c == oid {
				return false
			}
			own = true
		}
	}
	if !own {
		return false
	}
	for _, e := range t.Evidence {
		if e.Ref == "commit:"+oid && e.At >= dw.Current.At {
			return false
		}
	}
	return true
}

// citedCommits is each commit t cites, in evidence order then done-when
// order, repeats kept.
func citedCommits(t *Task) []string {
	var cited []string
	for _, e := range t.Evidence {
		if oid, ok := strings.CutPrefix(e.Ref, "commit:"); ok {
			cited = append(cited, oid)
		}
	}
	if dw := t.Sections["done-when"]; dw != nil {
		for _, line := range strings.Split(dw.Current.Text, "\n") {
			if kind, oid, ok := Citation(line); ok && kind == "commit" {
				cited = append(cited, oid)
			}
		}
	}
	return cited
}

// offBranch says which of oids no checkout reaches on its default branch,
// and the first checkout's branch. A checkout can hold a commit it never
// merged (a fetch of another repository's history), so a commit one
// checkout has off its branch is looked for in the next. A commit no
// checkout has is off, and missing too. With no checkout, or none with a
// branch, branch is "" and nothing is off: the check is unavailable.
func offBranch(codeRoot string, oids []string) (branch string, off, missing map[string]bool) {
	left := oids
	seen := map[string]bool{}
	for _, root := range Roots(codeRoot) {
		b, found, offHere := offBranchIn(root, left)
		if b == "" {
			continue
		}
		if branch == "" {
			branch = b
		}
		var rest []string
		for _, oid := range left {
			if found[oid] {
				seen[oid] = true
			}
			if !found[oid] || offHere[oid] {
				rest = append(rest, oid)
			}
		}
		left = rest
	}
	if branch == "" {
		return "", nil, map[string]bool{}
	}
	off, missing = map[string]bool{}, map[string]bool{}
	for _, oid := range left {
		off[oid] = true
		if !seen[oid] {
			missing[oid] = true // in no checkout: not on any main
		}
	}
	return branch, off, missing
}

// offBranchIn resolves one checkout's default branch (origin's HEAD, else
// origin/main, else main) and says which of oids it has and which of those
// the branch lacks, in two git calls however many oids there are: one to
// name each, one to list what they reach that the branch does not. With no
// branch, branch is "".
func offBranchIn(root string, oids []string) (branch string, found, off map[string]bool) {
	code := Repo{Dir: root}
	for _, b := range []string{"refs/remotes/origin/HEAD", "refs/remotes/origin/main", "refs/heads/main"} {
		if _, err := code.git("", "rev-parse", "--verify", "-q", b+"^{commit}"); err == nil {
			branch = b
			break
		}
	}
	found, off = map[string]bool{}, map[string]bool{}
	if branch == "" || len(oids) == 0 {
		return branch, found, off
	}
	// cat-file answers one line per input line, in order: the full oid and
	// its type, or the input and "missing".
	names, _ := code.git(strings.Join(oids, "\n")+"\n", "cat-file", "--batch-check=%(objectname) %(objecttype)")
	lines := strings.Split(strings.TrimRight(names, "\n"), "\n")
	full := map[string]string{}
	var known []string
	for i, oid := range oids {
		if i < len(lines) {
			if f, typ, _ := strings.Cut(lines[i], " "); typ == "commit" {
				found[oid] = true
				full[oid] = f
				known = append(known, f)
			}
		}
	}
	if len(known) == 0 {
		return branch, found, off
	}
	ahead, err := code.git("", append(append([]string{"rev-list"}, known...), "--not", branch)...)
	if err != nil {
		for oid := range found {
			off[oid] = true
		}
		return branch, found, off
	}
	notOnMain := map[string]bool{}
	for _, c := range strings.Fields(ahead) {
		notOnMain[c] = true
	}
	for oid, f := range full {
		if notOnMain[f] && !contentOn(code, branch, f) {
			off[oid] = true
		}
	}
	return branch, found, off
}

// contentOn says whether branch already holds everything commit and its
// history change: merging commit into branch leaves branch's tree as it
// is. A squash merge lands a pull request's commits as one new commit, so
// the branch commits an agent cited are not on main, yet their work is.
// A change main later reverted, or edited over, reads as not on main, and
// so does a commit that changes nothing, whose work cannot be told apart.
// The merge writes its tree into the checkout's objects, unreferenced.
func contentOn(code Repo, branch, commit string) bool {
	own, err := code.git("", "rev-parse", commit+"^{tree}", commit+"^^{tree}")
	if trees := strings.Fields(own); err != nil || len(trees) != 2 || trees[0] == trees[1] {
		return false
	}
	// A merge that conflicts exits non-zero: main edited the same lines since,
	// which the patch-id check below still sees through.
	merged, err := code.git("", "merge-tree", "--write-tree", "--no-messages", branch, commit)
	if err == nil {
		tree, err := code.git("", "rev-parse", branch+"^{tree}")
		if first, _, _ := strings.Cut(merged, "\n"); err == nil && strings.TrimSpace(first) == strings.TrimSpace(tree) {
			return true
		}
	}
	return squashedOn(code, branch, commit)
}

var (
	squashMu   sync.Mutex
	squashMemo = map[string]bool{}
)

// squashedOn says branch, since it and commit forked, has a commit carrying
// exactly what commit changed since the fork, by patch id (the squash of a
// pull request whose last commit it is), and no commit undoing it. It finds the squash
// contentOn misses once main has edited the same lines since. It reads only
// the history of the files commit changed, and keeps each answer for the
// branch tip it was given, so a quiet main asks git once.
func squashedOn(code Repo, branch, commit string) bool {
	tip, err := code.git("", "rev-parse", branch)
	if err != nil {
		return false
	}
	key := code.Dir + "\x00" + strings.TrimSpace(tip) + "\x00" + commit
	squashMu.Lock()
	v, ok := squashMemo[key]
	squashMu.Unlock()
	if ok {
		return v
	}
	v = squashed(code, branch, commit)
	squashMu.Lock()
	if len(squashMemo) >= 4096 {
		clear(squashMemo)
	}
	squashMemo[key] = v
	squashMu.Unlock()
	return v
}

func squashed(code Repo, branch, commit string) bool {
	base, err := code.git("", "merge-base", branch, commit)
	if err != nil {
		return false
	}
	base = strings.TrimSpace(base)
	names, err := code.git("", "diff", "--name-only", base, commit)
	var paths []string
	for _, p := range strings.Split(names, "\n") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if err != nil || len(paths) == 0 {
		return false
	}
	patchID := func(diff string) string {
		if diff == "" {
			return ""
		}
		out, err := code.git(diff, "patch-id", "--stable")
		if err != nil {
			return ""
		}
		id, _, _ := strings.Cut(strings.TrimSpace(out), " ")
		return id
	}
	diff := func(from, to string) string {
		d, err := code.git("", append([]string{"diff", from, to, "--"}, paths...)...)
		if err != nil {
			return ""
		}
		return d
	}
	carries, undo := patchID(diff(base, commit)), patchID(diff(commit, base))
	if carries == "" {
		return false
	}
	log, err := code.git("", append([]string{"log", "-p", "--no-merges", "--max-count=2000", "--format=commit %H", base + ".." + branch, "--"}, paths...)...)
	if err != nil || log == "" {
		return false
	}
	ids, err := code.git(log, "patch-id", "--stable")
	if err != nil {
		return false
	}
	landed := false
	for _, line := range strings.Split(ids, "\n") {
		id, _, _ := strings.Cut(line, " ")
		switch {
		case id == "":
		case id == undo:
			return false // main took the work and then reverted it
		case id == carries:
			landed = true
		}
	}
	return landed
}

// WaitingOnMain is, sorted, each task waiting to be checked (Merged or
// Verify) that cites a commit the default branch of the checkout at
// codeRoot lacks: work no verifier can pass until a promotion to main,
// which releases them all at once. Empty with no checkout. It asks git
// twice for every task's commits together (offBranch).
func WaitingOnMain(st *State, codeRoot string) []string {
	cited := map[string][]string{}
	var all []string
	for id, t := range st.Tasks {
		if t.Done != nil || t.Closed != nil || !checking(t) {
			continue
		}
		if c := citedCommits(t); len(c) > 0 {
			cited[id] = c
			all = append(all, c...)
		}
	}
	branch, off, missing := offBranch(codeRoot, all)
	if branch == "" {
		return nil
	}
	var out []string
	for id, c := range cited {
		t := st.Tasks[id]
		if slices.ContainsFunc(c, func(oid string) bool { return off[oid] && !(missing[oid] && superseded(t, oid)) }) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// ReserveTask makes task's id this filer's before its filing is written.
// It creates the task's head with a filed marker, a ref transaction
// conditioned on the head's absence and pushed to the remote with it, so of
// two clones filing one id only one gets it. The other is refused naming
// the winner before its text is written anywhere, where the fold would
// otherwise keep it only as an orphan. A retry by the same filer passes.
func (r Repo) ReserveTask(s Signer, task string, now int64, keys Auth) error {
	if err := HoldsKey(keys, s); err != nil {
		return err
	}
	if !idRe.MatchString(task) {
		return fmt.Errorf("task id %q invalid", task)
	}
	if taken, err := r.filedFirst(s, task, keys); taken {
		return err
	}
	m, err := r.marker(s, "", Lease{Task: task, State: "filed", Holder: s.Agent}, now)
	if err != nil {
		return err
	}
	err = r.transact("create " + HeadPrefix + task + " " + m)
	if !errors.Is(err, ErrMoved) {
		return err
	}
	// Lost to a clone this one had not synced: read who won.
	_, _ = r.Sync()
	if taken, why := r.filedFirst(s, task, keys); taken && why != nil {
		return why
	}
	return err
}

// filedFirst reports whether task's id is already held, and the refusal if
// someone other than s holds it.
func (r Repo) filedFirst(s Signer, task string, keys Auth) (bool, error) {
	head := r.headOf(task)
	if head == "" {
		return false, nil
	}
	l, err := r.readLease(head, keys)
	if err == nil && l.State == "filed" && l.Holder == s.Agent {
		return true, nil
	}
	who := ""
	if err == nil && l.State == "filed" {
		who = " by " + l.Holder
	}
	return true, &Refusal{Kind: ErrBadFiling, Reasons: []string{
		fmt.Sprintf("task %s is already filed%s; file yours under another id", task, who)}}
}
