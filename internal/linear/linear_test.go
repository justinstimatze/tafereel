package linear

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/gate"
	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"github.com/justinstimatze/tafereel/internal/view"
)

// fakeLinear serves a recorded workspace the way Linear's GraphQL API does:
// Relay pages of issues ordered by updatedAt, the team and updatedAt
// filters, comment pages, and the API key in Authorization. Every issue,
// name and comment in it was written for this test.
type fakeLinear struct {
	mu       sync.Mutex
	issues   []map[string]any
	comments map[string][]map[string]any // issue id -> every comment
	failAt   int                         // answer this call (1-based) with RATELIMITED; 0 never
	onCall   func(n int)                 // runs before each call is answered, to edit issues mid-scan
	onIssues func(n int)                 // the same, counting only issue queries
	issueQs  int
	calls    int
	writes   []string // every mutation, as "state <identifier> <name>", "comment <identifier>" or "delegate <identifier> <user id>"
	person   bool     // the key is a person's, not an app user's
}

// fakeMe is the Linear user id the fake's key belongs to.
const fakeMe = "u-me"

// fakeStates is ENG's workflow, in Linear's position order.
var fakeStates = []map[string]any{
	{"id": "st-todo", "name": "Todo", "type": "unstarted", "position": 1},
	{"id": "st-prog", "name": "In Progress", "type": "started", "position": 2},
	{"id": "st-review", "name": "In Review", "type": "started", "position": 2.5},
	{"id": "st-done", "name": "Done", "type": "completed", "position": 3},
	{"id": "st-cancel", "name": "Canceled", "type": "canceled", "position": 4},
	{"id": "st-dup", "name": "Duplicate", "type": "canceled", "position": 5},
}

// edited is when the fake's mutations say an issue changed.
const edited = "2026-12-01T00:00:00.000Z"

func (f *fakeLinear) byID(id string) map[string]any {
	for _, is := range f.issues {
		if is["id"] == id {
			return is
		}
	}
	return nil
}

func (f *fakeLinear) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.onCall != nil {
		f.onCall(f.calls)
	}
	if req.Header.Get("Authorization") != "lin_api_test" {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"errors":[{"message":"Authentication required"}]}`)
		return
	}
	if f.calls == f.failAt {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`)
		return
	}
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("X-RateLimit-Requests-Remaining", "2499")
	v := body.Variables
	switch {
	case strings.Contains(body.Query, "query TafereelIssues"):
		f.issueQs++
		if f.onIssues != nil {
			f.onIssues(f.issueQs)
		}
		filter, _ := v["filter"].(map[string]any)
		var team, since string
		if t, ok := filter["team"].(map[string]any); ok {
			team = t["key"].(map[string]any)["eq"].(string)
		}
		if u, ok := filter["updatedAt"].(map[string]any); ok {
			since = u["gte"].(string)
		}
		var ids []any
		if i, ok := filter["id"].(map[string]any); ok {
			ids = i["in"].([]any)
		}
		var match []map[string]any
		for _, is := range f.issues {
			if team != "" && is["team"].(map[string]any)["key"] != team || since != "" && parse(is["updatedAt"].(string)).Before(parse(since)) {
				continue
			}
			if ids != nil && !slices.Contains(ids, any(is["id"])) {
				continue
			}
			match = append(match, is)
		}
		sort.SliceStable(match, func(i, j int) bool { // newest first, as Linear pages
			return parse(match[i]["updatedAt"].(string)).After(parse(match[j]["updatedAt"].(string)))
		})
		start := 0
		if a, ok := v["after"].(string); ok {
			fmt.Sscanf(a, "issue-%d", &start)
		}
		n := int(v["first"].(float64))
		end := min(start+n, len(match))
		nodes := []map[string]any{}
		for _, is := range match[start:end] {
			node := map[string]any{}
			for k, x := range is {
				node[k] = x
			}
			cs := f.comments[is["id"].(string)]
			first := min(2, len(cs)) // small comment pages, so paging is exercised
			node["comments"] = map[string]any{"pageInfo": map[string]any{"hasNextPage": len(cs) > first, "endCursor": fmt.Sprintf("c-%d", first)}, "nodes": cs[:first]}
			nodes = append(nodes, node)
		}
		writeData(w, map[string]any{"issues": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": end < len(match), "endCursor": fmt.Sprintf("issue-%d", end)}, "nodes": nodes}})
	case strings.Contains(body.Query, "query TafereelComments"):
		cs := f.comments[v["id"].(string)]
		var start int
		fmt.Sscanf(v["after"].(string), "c-%d", &start)
		end := min(start+2, len(cs))
		writeData(w, map[string]any{"issue": map[string]any{"comments": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": end < len(cs), "endCursor": fmt.Sprintf("c-%d", end)}, "nodes": cs[start:end]}}})
	case strings.Contains(body.Query, "query TafereelViewer"):
		writeData(w, map[string]any{"viewer": map[string]any{"id": fakeMe, "app": !f.person, "organization": map[string]any{"name": "Acme", "urlKey": "acme"}}})
	case strings.Contains(body.Query, "query TafereelStates"):
		writeData(w, map[string]any{"workflowStates": map[string]any{"nodes": fakeStates}})
	case strings.Contains(body.Query, "mutation TafereelState"):
		is := f.byID(v["id"].(string))
		for _, st := range fakeStates {
			if st["id"] == v["state"] {
				is["state"] = map[string]any{"type": st["type"], "name": st["name"]}
				f.writes = append(f.writes, "state "+is["identifier"].(string)+" "+st["name"].(string))
			}
		}
		is["updatedAt"] = edited
		is["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": edited}}}
		writeData(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
	case strings.Contains(body.Query, "mutation TafereelDelegate"):
		is := f.byID(v["id"].(string))
		to := v["to"].(string)
		is["delegate"] = map[string]any{"id": to, "name": "w1"}
		is["updatedAt"] = edited
		f.writes = append(f.writes, "delegate "+is["identifier"].(string)+" "+to)
		writeData(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
	case strings.Contains(body.Query, "mutation TafereelAssign"):
		is := f.byID(v["id"].(string))
		to := v["to"].(string)
		is["assignee"] = map[string]any{"id": to, "name": to}
		is["updatedAt"] = edited
		f.writes = append(f.writes, "assign "+is["identifier"].(string)+" "+to)
		writeData(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
	case strings.Contains(body.Query, "query TafereelTeam"):
		writeData(w, map[string]any{"teams": map[string]any{"nodes": []any{map[string]any{"id": "team-eng"}}}})
	case strings.Contains(body.Query, "mutation TafereelCreate"):
		id := v["id"].(string)
		if len([]rune(v["title"].(string))) > 512 { // as Linear answers
			fmt.Fprint(w, `{"data":null,"errors":[{"message":"Argument Validation Error","extensions":{"code":"INVALID_INPUT","userPresentableMessage":"title must be shorter than or equal to 512 characters."}}]}`)
			return
		}
		for _, is := range f.issues {
			if is["id"] == id {
				// Linear refuses a second issue under one id.
				fmt.Fprint(w, `{"data":null,"errors":[{"message":"conflict on insert of Issue","extensions":{"code":"INPUT_ERROR"}}]}`)
				return
			}
		}
		ident := fmt.Sprintf("ENG-%d", 100+len(f.issues))
		f.issues = append(f.issues, issue(id, ident, v["title"].(string), v["d"].(string), edited, "backlog", "Backlog", false))
		f.issues[len(f.issues)-1]["assigneeId"] = v["assignee"] // nil when the create named none
		f.issues[len(f.issues)-1]["createdAt"] = edited         // and its state starts then, as Linear's does
		f.issues[len(f.issues)-1]["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": edited}}}
		f.writes = append(f.writes, "create "+ident)
		writeData(w, map[string]any{"issueCreate": map[string]any{"success": true}})
	case strings.Contains(body.Query, "mutation TafereelRelease"):
		is := f.byID(v["id"].(string))
		for _, st := range fakeStates {
			if st["id"] == v["state"] {
				is["state"] = map[string]any{"type": st["type"], "name": st["name"]}
				f.writes = append(f.writes, "release "+is["identifier"].(string)+" "+st["name"].(string))
			}
		}
		is["delegate"] = nil
		is["updatedAt"] = edited
		is["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": edited}}}
		writeData(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
	case strings.Contains(body.Query, "mutation TafereelDescription"):
		is := f.byID(v["id"].(string))
		is["description"] = linearStores(v["d"].(string))
		is["updatedAt"] = edited
		f.writes = append(f.writes, "description "+is["identifier"].(string))
		writeData(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
	case strings.Contains(body.Query, "mutation TafereelLink"):
		if strings.Contains(v["url"].(string), "refused") {
			fmt.Fprint(w, `{"data":null,"errors":[{"message":"url refused"}]}`)
			return
		}
		is := f.byID(v["issue"].(string))
		kind := "url"
		if strings.Contains(body.Query, "attachmentLinkGitHubPR") {
			kind = "pr"
		}
		at, _ := is["attachments"].(map[string]any)
		if at == nil {
			at = map[string]any{"nodes": []any{}}
			is["attachments"] = at
		}
		at["nodes"] = append(at["nodes"].([]any), map[string]any{"url": v["url"]})
		f.writes = append(f.writes, "link "+is["identifier"].(string)+" "+kind+" "+v["url"].(string))
		writeData(w, map[string]any{"attachmentLinkURL": map[string]any{"success": true}, "attachmentLinkGitHubPR": map[string]any{"success": true}})
	case strings.Contains(body.Query, "mutation TafereelComment"):
		id := v["id"].(string)
		is := f.byID(id)
		f.comments[id] = append(f.comments[id], map[string]any{"id": fmt.Sprintf("cm-push-%d", len(f.writes)), "body": v["body"], "createdAt": edited, "url": "https://linear.app/acme/issue/x", "user": map[string]any{"name": "Bot"}})
		is["updatedAt"] = edited
		f.writes = append(f.writes, "comment "+is["identifier"].(string))
		writeData(w, map[string]any{"commentCreate": map[string]any{"success": true}})
	default:
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"errors":[{"message":"this fake knows only tafereel's queries"}]}`)
	}
}

// linearStores is what Linear's editor makes of a description it is sent:
// a ticked box as [X], a bare name with a domain-like suffix a link to
// itself, markdown punctuation escaped, and a word bolded.
func linearStores(d string) string {
	d = strings.ReplaceAll(d, "- [x]", "- [X]")
	d = strings.ReplaceAll(d, "deploy.sh", "[deploy.sh](<http://deploy.sh>)")
	d = strings.ReplaceAll(d, "RATE*_BASE", "RATE\\*\\_BASE")
	return strings.ReplaceAll(d, "in tests", "in **tests**")
}

func writeData(w http.ResponseWriter, data any) {
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}

const (
	projectID = "0b5c2a8e-1d4f-4e6a-9c3b-7f2e8d1a6b40"
	strictID  = "1a2b3c4d-0000-4000-8000-000000000001"
	plainID   = "1a2b3c4d-0000-4000-8000-000000000002"
	doneID    = "1a2b3c4d-0000-4000-8000-000000000003"
	dupID     = "1a2b3c4d-0000-4000-8000-000000000004"
)

func issue(id, ident, title, desc, updated, stateType, stateName string, project bool) map[string]any {
	is := map[string]any{
		"id": id, "identifier": ident, "title": title, "description": desc,
		"url": "https://linear.app/acme/issue/" + ident, "updatedAt": updated,
		"state": map[string]any{"type": stateType, "name": stateName}, "team": map[string]any{"key": "ENG"},
		"priority": 2, "assignee": map[string]any{"id": "user-1"}, "labels": map[string]any{"nodes": []any{}},
	}
	if project {
		is["project"] = map[string]any{"id": projectID, "name": "Faster checkout", "description": "Cut checkout p95 under a second."}
	}
	if stateType == "completed" {
		is["completedAt"] = updated
	}
	return is
}

func recorded() *fakeLinear {
	return &fakeLinear{
		issues: []map[string]any{
			issue(strictID, "ENG-1", "Cache the shipping-rate lookup",
				"Impact: checkout pages load faster for every shopper.\n\n## Observed\n\n2026-11-02 · trace · 7 rate calls per checkout\n\n## Done when\n\n- [ ] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set\n\n## Notes\n\nThe vendor caches nothing.",
				"2026-11-10T09:00:00.000Z", "started", "In Progress", true),
			issue(plainID, "ENG-2", "Defer the recommendations widget",
				"Load it below the fold.\n\n- [ ] first paint no longer waits on it\n\n```\n- [ ] inside a fence, not a check\n```",
				"2026-11-11T09:00:00.000Z", "unstarted", "Todo", true),
			issue(doneID, "ENG-3", "Drop the second address check",
				"## Done when\n\n- [x] the review step makes no address call · run:ci-4471",
				"2026-11-12T09:00:00.000Z", "completed", "Done", false),
			issue(dupID, "ENG-4", "Memoize shipping rates", "Same idea as ENG-1.",
				"2026-11-13T09:00:00.000Z", "canceled", "Duplicate", true),
		},
		comments: map[string][]map[string]any{
			doneID: {
				{"id": "cm-1", "body": "Shipped in the 11-12 deploy.", "createdAt": "2026-11-12T08:00:00.000Z", "url": "https://linear.app/acme/issue/ENG-3#c1", "user": map[string]any{"name": "Robin"}},
				{"id": "cm-2", "body": "Confirmed on staging.", "createdAt": "2026-11-12T08:30:00.000Z", "url": "https://linear.app/acme/issue/ENG-3#c2", "user": map[string]any{"name": "Sam"}},
				{"id": "cm-3", "body": "No address calls in the trace.", "createdAt": "2026-11-12T08:45:00.000Z", "url": "https://linear.app/acme/issue/ENG-3#c3", "user": nil},
			},
		},
	}
}

type fixture struct {
	r              kernel.Repo
	pol            *kernel.Policy
	imp, plan, ver kernel.Signer
	desk           kernel.Signer // pat's personal agent, which signs objectives
	judge          kernel.Signer
	work           kernel.Signer // a worker, which claims
	pat            kernel.Signer // the person whose key roots the policy
	srv            *fakeLinear
	url            string
}

func newSigner(t *testing.T, id string) kernel.Signer {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return kernel.Signer{Agent: id, Key: k}
}

func pub(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir() + "/ws.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	f := &fixture{r: kernel.OpenRepo(dir), srv: recorded()}
	pat := newSigner(t, "pat")
	f.imp, f.plan, f.ver, f.desk = newSigner(t, "linear@pat"), newSigner(t, "plan@pat"), newSigner(t, "v1@pat"), newSigner(t, "desk@pat")
	f.judge, f.work = newSigner(t, "judge@pat"), newSigner(t, "w1@pat")
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"pat": pub(pat)}, Agents: map[string]kernel.Delegation{
		"linear@pat": {Key: pub(f.imp), Roles: []string{kernel.RolePlanner, kernel.RoleAuditor}},
		"desk@pat":   {Key: pub(f.desk), Personal: true},
		"judge@pat":  {Key: pub(f.judge), Roles: []string{kernel.RoleJudge}},
		"plan@pat":   {Key: pub(f.plan), Roles: []string{kernel.RolePlanner}},
		"v1@pat":     {Key: pub(f.ver), Roles: []string{kernel.RoleVerifier}},
		"w1@pat":     {Key: pub(f.work), Roles: []string{kernel.RoleWorker}},
	}}
	roots := []ed25519.PublicKey{pat.Key.Public().(ed25519.PublicKey)}
	if _, err := f.r.WritePolicy(pat, doc, roots, 1); err != nil {
		t.Fatal(err)
	}
	pol, err := f.r.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	f.pol, f.pat = pol, pat
	ts := httptest.NewServer(f.srv)
	t.Cleanup(ts.Close)
	f.url = ts.URL
	return f
}

func (f *fixture) gate(t *testing.T, as string) gate.Gate {
	t.Helper()
	dir, err := f.r.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	st, err := view.OpenStore(dir, as)
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(f.r, f.pol)
	// Imports write on the fake's clock, at edited, so a test that records
	// evidence after an import runs on one clock whatever today's date is.
	at := parse(edited).Unix()
	return gate.Gate{Repo: f.r, Auth: f.pol, Store: st, Now: func() int64 { return at }, Read: func() (*kernel.State, error) { s, _, err := rd.Read(); return s, err }}
}

func (f *fixture) run(t *testing.T, o Options) (Report, error) {
	t.Helper()
	o.Objectives = &f.desk
	return f.runAs(t, o)
}

func (f *fixture) runAs(t *testing.T, o Options) (Report, error) {
	t.Helper()
	return Import(context.Background(), &Client{URL: f.url, Key: "lin_api_test"}, f.gate(t, f.imp.Agent), f.imp, o, 100)
}

func (f *fixture) state(t *testing.T) *kernel.State {
	t.Helper()
	st, _, err := kernel.NewReader(f.r, f.pol).Read()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (f *fixture) tip(t *testing.T) string {
	t.Helper()
	_, tip, err := f.r.Tips("refs/tafereel/")
	if err != nil {
		t.Fatal(err)
	}
	return tip
}

// An import maps a Linear team into tafereel, and a second import of the
// unchanged workspace writes nothing at all: not from the cursor, and not
// with -full either, when every issue is read again.
func TestASecondImportOfAnUnchangedWorkspaceWritesZeroEvents(t *testing.T) {
	f := setup(t)
	rep, err := f.run(t, Options{Team: "ENG"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Fetched != 4 || len(rep.Filed) != 4 || len(rep.Objectives) != 1 || rep.Evidence != 4 || len(rep.Closed) != 1 {
		t.Fatalf("first import %+v", rep)
	}
	if rep.Omitted["assignee (no member with that alias)"] != 4 || rep.Omitted["priority"] != 0 || rep.Fields != 4 {
		t.Fatalf("omitted %v", rep.Omitted)
	}
	st := f.state(t)
	strict := st.Tasks[TaskID(strictID)]
	if strict == nil || strict.Objective != ObjectiveID(projectID) {
		t.Fatalf("strict task %+v", strict)
	}
	want := map[string]string{
		"spec":      "Cache the shipping-rate lookup\n\nImpact: checkout pages load faster for every shopper.\n\n## Notes\n\nThe vendor caches nothing.",
		"observed":  "2026-11-02 · trace · 7 rate calls per checkout",
		"done-when": "- [ ] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set",
	}
	for name, text := range want {
		if s := strict.Sections[name]; s == nil || s.Current.Text != text {
			t.Errorf("section %s = %+v, want %q", name, s, text)
		}
	}
	if src := strict.Sections["source"]; src == nil || !strings.Contains(src.Current.Text, "linear ENG-1 ") || !strings.Contains(src.Current.Text, "hash sha256:") {
		t.Errorf("source section %+v", src)
	}
	plain := st.Tasks[TaskID(plainID)]
	if dw := plain.Sections["done-when"]; dw == nil || dw.Current.Text != "- [ ] first paint no longer waits on it" {
		t.Errorf("plain task's checklist did not become done-when: %+v", dw)
	}
	if !strings.Contains(plain.Sections["spec"].Current.Text, "inside a fence, not a check") {
		t.Error("a checklist line inside a code fence left the spec")
	}
	if dup := st.Tasks[TaskID(dupID)]; dup.Closed == nil || dup.ClosedAs != "duplicate" {
		t.Errorf("canceled duplicate %+v", dup)
	}
	objs, err := f.r.Objectives(f.pol)
	if err != nil || objs[ObjectiveID(projectID)].Title != "Faster checkout" {
		t.Fatalf("objective %v %v", objs, err)
	}

	before := f.tip(t)
	for _, o := range []Options{{Team: "ENG"}, {Team: "ENG", Full: true}} {
		rep, err := f.run(t, o)
		if err != nil {
			t.Fatal(err)
		}
		if after := f.tip(t); after != before || len(rep.Filed)+rep.Patched+rep.Evidence+len(rep.Closed)+len(rep.Objectives) != 0 {
			t.Fatalf("re-import %+v wrote: %+v", o, rep)
		}
	}
	if c, _ := LoadCursor(f.r, "ENG"); c != "2026-11-13T09:00:00.000Z" {
		t.Fatalf("cursor %q", c)
	}
}

// A fetch that stops short fails the import, writes nothing, and leaves the
// cursor where it was, so the next import reads the same issues again.
func TestAnImportThatCannotFetchEveryPageFailsAndKeepsItsCursor(t *testing.T) {
	f := setup(t)
	defer func(n int) { IssuePage = n }(IssuePage)
	IssuePage = 1
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	cursor, _ := LoadCursor(f.r, "ENG")
	f.srv.mu.Lock()
	f.srv.issues[0]["updatedAt"] = "2026-11-20T09:00:00.000Z"
	f.srv.issues[0]["title"] = "Cache the shipping-rate lookup per cart"
	f.srv.issues = append(f.srv.issues, issue("1a2b3c4d-0000-4000-8000-000000000005", "ENG-5", "Batch the tax call", "", "2026-11-21T09:00:00.000Z", "unstarted", "Todo", false))
	f.srv.failAt, f.srv.calls = 2, 0 // the second page
	f.srv.mu.Unlock()
	before := f.tip(t)
	_, err := f.run(t, Options{Team: "ENG"})
	if !errors.Is(err, ErrRateLimited) || !strings.Contains(err.Error(), "retry after 30") {
		t.Fatalf("a rate-limited page: %v", err)
	}
	if f.tip(t) != before {
		t.Fatal("a failed import wrote something")
	}
	if c, _ := LoadCursor(f.r, "ENG"); c != cursor {
		t.Fatalf("cursor moved to %q from %q", c, cursor)
	}
	f.srv.mu.Lock()
	f.srv.failAt = 0
	f.srv.mu.Unlock()
	rep, err := f.run(t, Options{Team: "ENG"})
	if err != nil || rep.Patched != 2 || len(rep.Filed) != 1 { // spec and source of ENG-1; ENG-5
		t.Fatalf("the retry: %+v %v", rep, err)
	}
	if c, _ := LoadCursor(f.r, "ENG"); c != "2026-11-21T09:00:00.000Z" {
		t.Fatalf("cursor after the retry %q", c)
	}
}

// Linear's completed state is evidence, and the task is not Done until a
// verifier that never held it passes it. The importer cannot verify.
func TestLinearCompletedIsEvidenceAndOnlyAVerifierMakesItDone(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	task := st.Tasks[TaskID(doneID)]
	if task.Done != nil {
		t.Fatal("a Linear completed state made the task Done")
	}
	var said bool
	var comments int
	for _, e := range task.Evidence {
		said = said || strings.HasPrefix(e.Text, "Linear says ENG-3 is completed")
		if strings.HasPrefix(e.Text, "From Linear, unverified:") {
			comments++
		}
	}
	if !said || comments != 3 {
		t.Fatalf("evidence %+v", task.Evidence)
	}
	if err := f.r.Verify(f.imp, TaskID(doneID), st, 200, f.pol); err == nil {
		t.Fatal("the importer verified a task it imported")
	}
	if err := f.r.Verify(f.ver, TaskID(doneID), st, 200, f.pol); err != nil {
		t.Fatalf("an independent verifier: %v", err)
	}
	if f.state(t).Tasks[TaskID(doneID)].Done == nil {
		t.Fatal("the verifier's pass did not make it Done")
	}
}

// A Linear edit to a section someone has since changed in tafereel ends as a
// contest: tafereel's text stays current, Linear's waits beside it, and the
// next import does not offer it again.
func TestALinearEditWhileTafereelMovedTheSectionEndsAsAContest(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	id := TaskID(plainID)
	spec := f.state(t).Tasks[id].Sections["spec"].Current
	ours := "Defer the recommendations widget\n\nLoad it after first paint, behind an IntersectionObserver."
	// A minute before the import: two patches on one base in the same second
	// are settled by an arbitrary order (CLAUDE.md, open decisions).
	if _, err := f.r.Append(f.plan, 0, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: id, Section: "spec", Base: spec.ID, Text: ours}, parse(edited).Unix()-60); err != nil {
		t.Fatal(err)
	}
	f.srv.mu.Lock()
	f.srv.issues[1]["description"] = "Load it lazily, below the fold.\n\n- [ ] first paint no longer waits on it"
	f.srv.issues[1]["updatedAt"] = "2026-11-20T10:00:00.000Z"
	f.srv.mu.Unlock()
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	task := f.state(t).Tasks[id]
	if got := task.Sections["spec"].Current.Text; got != ours {
		t.Fatalf("tafereel's edit was overwritten: %q", got)
	}
	if len(task.Contested) != 1 || task.Contested[0].Section != "spec" || !strings.Contains(task.Contested[0].Proposed.Text, "Load it lazily") || task.Contested[0].Base != spec.ID {
		t.Fatalf("contests %+v", task.Contested)
	}
	before := f.tip(t)
	if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || rep.Patched != 0 {
		t.Fatalf("the next import offered the contested text again: %+v %v", rep, err)
	}
	if f.tip(t) != before {
		t.Fatal("the next import wrote something")
	}
	// A judge keeps tafereel's text. Linear's, turned down, is not offered again.
	cur := f.state(t).Tasks[id].Sections["spec"].Current.ID
	// Through the gate and in the same second as the contest: the gate names
	// the proposal the resolve turns down, so it folds after it.
	if _, err := f.gate(t, f.judge.Agent).Append(f.judge, kernel.Event{Kind: kernel.KindResolve, Task: id, Section: "spec", Winner: cur}); err != nil {
		t.Fatal(err)
	}
	if task := f.state(t).Tasks[id]; len(task.Contested) != 0 || len(task.Rejected) != 1 {
		t.Fatalf("after the resolve: %+v %+v", task.Contested, task.Rejected)
	}
	before = f.tip(t)
	if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || rep.Patched != 0 || f.tip(t) != before {
		t.Fatalf("a text a judge turned down was offered again: %+v %v", rep, err)
	}
}

// Only a person or their personal agent writes objectives. Imported without
// one, tasks are filed under no objective and the projects are named as
// waiting; imported again with one, the objectives are written and those
// tasks moved under them, and a third import writes nothing.
func TestProjectsWaitForAPersonsSignerBeforeTheyBecomeObjectives(t *testing.T) {
	f := setup(t)
	rep, err := f.runAs(t, Options{Team: "ENG"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Objectives) != 0 || len(rep.Waiting) != 1 || rep.Waiting[0] != ObjectiveID(projectID) {
		t.Fatalf("without a signer: %+v", rep)
	}
	if obj := f.state(t).Tasks[TaskID(strictID)].Objective; obj != "" {
		t.Fatalf("filed under %q, an objective that does not exist", obj)
	}
	rep, err = f.run(t, Options{Team: "ENG", Full: true})
	if err != nil || len(rep.Objectives) != 1 || len(rep.Retargeted) != 3 || len(rep.Filed) != 0 {
		t.Fatalf("with a signer: %+v %v", rep, err)
	}
	if obj := f.state(t).Tasks[TaskID(strictID)].Objective; obj != ObjectiveID(projectID) {
		t.Fatalf("not retargeted: %q", obj)
	}
	before := f.tip(t)
	if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || !(len(rep.Retargeted) == 0 && len(rep.Objectives) == 0) || f.tip(t) != before {
		t.Fatalf("a third import wrote: %+v %v", rep, err)
	}
}

// A dry run reports what an import would write and writes nothing, cursor
// included.
func TestADryRunWritesNothing(t *testing.T) {
	f := setup(t)
	before := f.tip(t)
	rep, err := f.run(t, Options{Team: "ENG", DryRun: true})
	if err != nil || len(rep.Filed) != 4 || !rep.DryRun {
		t.Fatalf("dry run %+v %v", rep, err)
	}
	if f.tip(t) != before {
		t.Fatal("a dry run wrote")
	}
	if c, _ := LoadCursor(f.r, "ENG"); c != "" {
		t.Fatalf("a dry run moved the cursor to %q", c)
	}
}

// A wrong key is refused by Linear, and the import says so.
func TestAWrongKeyFailsTheImport(t *testing.T) {
	f := setup(t)
	_, err := Import(context.Background(), &Client{URL: f.url, Key: "lin_api_wrong"}, f.gate(t, f.imp.Agent), f.imp, Options{}, 100)
	if err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("wrong key: %v", err)
	}
}

// A server that keeps answering the same cursor fails the fetch on the
// second call, instead of spending the hour's quota.
func TestAPageCursorThatDoesNotAdvanceFailsTheFetch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"issues": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "same"}, "nodes": []any{}}})
	}))
	defer ts.Close()
	c := &Client{URL: ts.URL, Key: "k"}
	_, err := c.Issues(context.Background(), "", "")
	if !errors.Is(err, ErrPageLoop) || c.Requests != 2 { // every call spends hourly quota
		t.Fatalf("a repeating cursor: %v after %d requests", err, c.Requests)
	}
}

// Linear gives duplicates a state type of their own, duplicate, besides
// canceled; both close the task, and only a duplicate closes as one.
func TestADuplicateStateTypeClosesTheTaskAsADuplicate(t *testing.T) {
	issues := []Issue{
		{ID: "d0000000-0000-4000-8000-000000000001", Identifier: "ENG-7", Title: "Same as ENG-1", State: State{Type: "duplicate", Name: "Same as another"}},
		{ID: "d0000000-0000-4000-8000-000000000002", Identifier: "ENG-8", Title: "Not doing it", State: State{Type: "canceled", Name: "Canceled"}},
		{ID: "d0000000-0000-4000-8000-000000000003", Identifier: "ENG-9", Title: "Still open", State: State{Type: "started", Name: "In Progress"}},
	}
	p := MakePlan(&kernel.State{}, nil, issues, "linear@pat", false, Fill{})
	got := map[string]string{}
	for _, c := range p.Closes {
		got[c.Task] = c.Outcome
	}
	want := map[string]string{TaskID(issues[0].ID): "duplicate", TaskID(issues[1].ID): "wontdo"}
	if len(got) != len(want) || got[TaskID(issues[0].ID)] != "duplicate" || got[TaskID(issues[1].ID)] != "wontdo" {
		t.Fatalf("closes %v, want %v", got, want)
	}
}

// With Finished set to reference, every issue is imported, and one already
// finished in Linear is filed and closed (a completed one as done-elsewhere)
// instead of waiting open on a verifier. An issue imported while open and
// completed later is still followed: it gets the evidence and stays open.
func TestFinishedIssuesImportAsClosedReference(t *testing.T) {
	f := setup(t)
	rep, err := f.run(t, Options{Team: "ENG", Finished: FinishedReference})
	if err != nil || len(rep.Filed) != 4 || rep.Skipped != 0 {
		t.Fatalf("import %+v %v", rep, err)
	}
	st := f.state(t)
	if d := st.Tasks[TaskID(doneID)]; d == nil || d.Closed == nil || d.ClosedAs != "done-elsewhere" || d.Done != nil {
		t.Fatalf("completed issue %+v", d)
	}
	if d := st.Tasks[TaskID(dupID)]; d == nil || d.ClosedAs != "duplicate" {
		t.Fatalf("duplicate %+v", d)
	}
	if s := st.Tasks[TaskID(strictID)]; s.Closed != nil {
		t.Fatal("an open issue was closed")
	}
	f.srv.issues[0]["state"] = map[string]any{"type": "completed", "name": "Done"}
	f.srv.issues[0]["completedAt"] = "2026-11-20T09:00:00.000Z"
	f.srv.issues[0]["updatedAt"] = "2026-11-20T09:00:00.000Z"
	if rep, err = f.run(t, Options{Team: "ENG", Finished: FinishedReference}); err != nil || rep.Evidence != 1 || len(rep.Closed) != 0 {
		t.Fatalf("follow-up %+v %v", rep, err)
	}
	if s := f.state(t).Tasks[TaskID(strictID)]; s.Closed != nil {
		t.Fatal("a task imported while open was closed when Linear completed it")
	}
}

// With Finished set to skip, only open issues are imported.
func TestSkippingFinishedIssuesImportsOnlyOpenOnes(t *testing.T) {
	f := setup(t)
	rep, err := f.run(t, Options{Team: "ENG", Finished: FinishedSkip})
	if err != nil || len(rep.Filed) != 2 || rep.Skipped != 2 {
		t.Fatalf("import %+v %v", rep, err)
	}
	st := f.state(t)
	if st.Tasks[TaskID(doneID)] != nil || st.Tasks[TaskID(dupID)] != nil || st.Tasks[TaskID(strictID)] == nil {
		t.Fatal("wrong issues imported")
	}
	if _, err := f.run(t, Options{Team: "ENG", Finished: "sometimes"}); err == nil {
		t.Fatal("an unknown -finished value was accepted")
	}
}

// Linear pages newest first, so an issue edited while a scan runs jumps to a
// page already read. The re-read of what changed since the scan started
// brings it in, and the cursor stays at that re-read's start, before the
// edit, so a later import would read it again if a scan had still missed it.
func TestAnIssueEditedMidScanIsStillImported(t *testing.T) {
	old := IssuePage
	IssuePage = 1
	t.Cleanup(func() { IssuePage = old })
	f := setup(t)
	edited := ""
	f.srv.onCall = func(n int) {
		if n == 2 { // after the first page, edit the issue the scan would read last
			edited = time.Now().UTC().Format(time.RFC3339Nano)
			f.srv.issues[0]["updatedAt"] = edited
		}
	}
	rep, err := f.run(t, Options{Team: "ENG"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, id := range rep.Filed {
		if seen[id] {
			t.Fatalf("%s filed twice", id)
		}
		seen[id] = true
	}
	if rep.Fetched != 4 || !seen[TaskID(strictID)] {
		t.Fatalf("fetched %d, filed %v: the issue edited mid-scan was missed", rep.Fetched, rep.Filed)
	}
	if !parse(rep.Cursor).Before(parse(edited)) {
		t.Fatalf("cursor %s is not before the mid-scan edit at %s", rep.Cursor, edited)
	}
}

// On a workspace nobody is editing, the re-read after a scan finds nothing
// and stops: one extra request, not catchUpPasses of them.
func TestAQuietWorkspaceCostsOneReRead(t *testing.T) {
	f := setup(t)
	rep, err := f.run(t, Options{Team: "ENG", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	// One page of issues, one more page of comments on the issue with three
	// (the fake serves two a page), and one re-read.
	if rep.Requests != 3 {
		t.Fatalf("%d requests, want 3", rep.Requests)
	}
}

// Edits that keep landing while the re-reads run are followed until a
// re-read brings nothing new: here an issue already read is edited again
// during the first re-read, which misses that edit, and a second re-read
// brings in its newest text.
func TestReReadsContinueWhileEditsKeepLanding(t *testing.T) {
	old := IssuePage
	IssuePage = 1
	t.Cleanup(func() { IssuePage = old })
	f := setup(t)
	now := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	f.srv.onIssues = func(n int) {
		switch n {
		case 2: // the first scan: the issue it would read last moves ahead
			f.srv.issues[0]["updatedAt"] = now()
		case 5: // the first re-read: another issue joins it
			f.srv.issues[1]["updatedAt"] = now()
		case 6: // its second page: an issue already read is edited again
			f.srv.issues[2]["title"] = "Drop the second address check everywhere"
			f.srv.issues[2]["updatedAt"] = now()
		}
	}
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	if spec := f.state(t).Tasks[TaskID(doneID)].Sections["spec"].Current.Text; !strings.HasPrefix(spec, "Drop the second address check everywhere") {
		t.Fatalf("the edit made during the first re-read was lost: %q", spec)
	}
}

// Labels become one sorted labels section; release-note-none becomes a
// release-note section saying none; parent, delegate, priority and cycle
// are kept as text in source.
func TestLabelsAndLinearFieldsCarryOverAsText(t *testing.T) {
	is := Issue{ID: "e0000000-0000-4000-8000-000000000001", Identifier: "ENG-20", Title: "T", Priority: 2,
		Parent: &Ref{ID: "p", Identifier: "ENG-12"}, Delegate: &Ref{ID: "d", Name: "mars@pat"}, Cycle: &Ref{ID: "c", Number: 9}}
	is.Labels.Nodes = []Ref{{Name: "verify:walk"}, {Name: "bug"}, {Name: "release-note-none"}, {Name: "bug"}}
	secs := Sections(is)
	if secs["labels"] != "bug, release-note-none, verify:walk" {
		t.Fatalf("labels %q", secs["labels"])
	}
	if secs["release-note"] != "none" {
		t.Fatalf("release-note %q", secs["release-note"])
	}
	for _, want := range []string{"\nparent ENG-12", "\ndelegate mars@pat", "\npriority 2 (high)", "\ncycle 9"} {
		if !strings.Contains(secs["source"], want) {
			t.Errorf("source lacks %q:\n%s", want, secs["source"])
		}
	}
	is.Labels.Nodes = append(is.Labels.Nodes, Ref{Name: "release-note"})
	if _, ok := Sections(is)["release-note"]; ok {
		t.Error("an issue labelled release-note got release-note none")
	}
	is.Labels.Nodes = nil
	if _, ok := Sections(is)["labels"]; ok {
		t.Error("an unlabelled issue got a labels section")
	}
}

// An issue with a hands-off label is people-only: the import files nothing
// for it and counts it.
func TestAHandsOffIssueIsLeftAlone(t *testing.T) {
	f := setup(t)
	f.srv.issues[1]["labels"] = map[string]any{"nodes": []any{map[string]any{"id": "l1", "name": "no-agents"}}}
	rep, err := f.run(t, Options{Team: "ENG", HandsOff: []string{"no-agents"}})
	if err != nil || rep.HandsOff != 1 || len(rep.Filed) != 3 {
		t.Fatalf("import %+v %v", rep, err)
	}
	if f.state(t).Tasks[TaskID(plainID)] != nil {
		t.Fatal("a hands-off issue was filed")
	}
}

// An issue labelled hands-off after its import is still followed, so its
// task carries the label and no agent may claim it.
func TestAnIssueLabelledHandsOffAfterItsImportCannotBeClaimed(t *testing.T) {
	f := setup(t)
	o := Options{Team: "ENG", HandsOff: []string{"no-agents"}}
	if _, err := f.run(t, o); err != nil {
		t.Fatal(err)
	}
	f.srv.issues[1]["labels"] = map[string]any{"nodes": []any{map[string]any{"id": "l1", "name": "no-agents"}}}
	f.srv.issues[1]["updatedAt"] = "2026-12-02T00:00:00.000Z"
	rep, err := f.run(t, o)
	if err != nil || rep.HandsOff != 0 {
		t.Fatalf("re-import %+v %v", rep, err)
	}
	task := f.state(t).Tasks[TaskID(plainID)]
	if err := kernel.MayTake(task, "w1@casey"); err == nil || !strings.Contains(err.Error(), "people only") {
		t.Fatalf("a task labelled hands-off in Linear may still be claimed; labels %v", task.Lists["labels"])
	}
}

// A queued task no one holds that Linear moves out of every Queue state is
// withdrawn on the next import: it stays open, but no agent is handed it.
func TestATaskLinearMovesOutOfLiveWorkIsWithdrawn(t *testing.T) {
	f := setup(t)
	o := Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}}
	if rep, err := f.run(t, o); err != nil || len(rep.Queued) != 2 {
		t.Fatalf("queued %v %v", rep.Queued, err)
	}
	for _, is := range f.srv.issues {
		if is["id"] == strictID {
			is["state"] = map[string]any{"name": "Backlog", "type": "backlog"}
			is["updatedAt"] = "2026-12-01T00:00:00.000Z"
		}
	}
	rep, err := f.run(t, o)
	if err != nil || !slices.Equal(rep.Withdrawn, []string{TaskID(strictID)}) {
		t.Fatalf("withdrew %v %v", rep.Withdrawn, err)
	}
	if q, _ := f.r.Queued(); len(q) != 1 || q[TaskID(strictID)] {
		t.Fatalf("queued after: %v", q)
	}
	if st := f.state(t); st.Tasks[TaskID(strictID)].IsFinished() {
		t.Fatal("withdrawing ended the task")
	}
}

// A ready a planner gave in tafereel stands when an import reads its issue
// outside the Queue states, as an import reads every issue anything touched,
// not only one that moved. Once Linear closes the issue, it is withdrawn.
func TestAReadyGivenInTafereelOutlivesAnImportThatOnlyReadsItsIssue(t *testing.T) {
	f := setup(t)
	o := Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}}
	if _, err := f.run(t, o); err != nil {
		t.Fatal(err)
	}
	set := func(name, typ, at string) {
		for _, is := range f.srv.issues {
			if is["id"] == strictID {
				is["state"] = map[string]any{"name": name, "type": typ}
				is["updatedAt"] = at
			}
		}
	}
	set("Backlog", "backlog", "2026-12-01T00:00:00.000Z")
	if rep, err := f.run(t, o); err != nil || len(rep.Withdrawn) != 1 {
		t.Fatalf("the import's own ready was not withdrawn: %v %v", rep.Withdrawn, err)
	}
	if err := f.r.MakeReady(f.pol, f.plan, TaskID(strictID), "", 2, 1795000000); err != nil {
		t.Fatal(err)
	}
	set("Backlog", "backlog", "2026-12-02T00:00:00.000Z")
	if rep, err := f.run(t, o); err != nil || len(rep.Withdrawn) != 0 {
		t.Fatalf("a planner's ready was withdrawn by an import that only read its issue: %v %v", rep.Withdrawn, err)
	}
	if q, _ := f.r.Queued(); !q[TaskID(strictID)] {
		t.Fatalf("queued after: %v", q)
	}
	set("Canceled", "canceled", "2026-12-03T00:00:00.000Z")
	if _, err := f.run(t, o); err != nil {
		t.Fatal(err)
	}
	if q, _ := f.r.Queued(); q[TaskID(strictID)] {
		t.Fatal("a ready whose issue Linear closed stayed queued")
	}
}

// A task an agent holds is left alone by the queue step, never failing it:
// a later import that reads it again queues nothing and errs nothing.
func TestAClaimedTaskDoesNotStopTheImportQueueing(t *testing.T) {
	f := setup(t)
	o := Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}}
	if rep, err := f.run(t, o); err != nil || len(rep.Queued) != 2 {
		t.Fatalf("queued %v %v", rep.Queued, err)
	}
	if _, err := f.r.Claim(f.work, TaskID(strictID), 3600, 1796100000, f.pol); err != nil {
		t.Fatal(err)
	}
	for _, is := range f.srv.issues {
		is["updatedAt"] = "2026-12-01T00:00:00.000Z"
	}
	if rep, err := f.run(t, o); err != nil || len(rep.Queued) != 0 || len(rep.Withdrawn) != 0 {
		t.Fatalf("an import after a claim: %+v %v", rep, err)
	}
}

// Issues Linear has in a Queue state become ready tasks at their Linear
// priority (high, 2, becomes 3), so next hands them out; one with no
// done-when, finished ones and those in other states are not queued, and a
// second import queues nothing again.
func TestLiveLinearIssuesAreQueuedAtTheirPriority(t *testing.T) {
	f := setup(t)
	f.srv.issues[1]["description"] = "Load it below the fold." // Todo, but nothing a verifier could pass
	o := Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}}
	rep, err := f.run(t, o)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(rep.Queued)
	want := []string{TaskID(strictID)}
	if !slices.Equal(rep.Queued, want) {
		t.Fatalf("queued %v, want %v", rep.Queued, want)
	}
	ready, err := f.r.List(kernel.ReadyPrefix, f.pol)
	if err != nil || len(ready) != 1 {
		t.Fatalf("ready %+v %v", ready, err)
	}
	for _, l := range ready {
		if l.Priority != 3 {
			t.Errorf("%s at priority %d, want 3 (Linear high)", l.Task, l.Priority)
		}
	}
	if rep, err = f.run(t, Options{Team: "ENG", Full: true, Queue: o.Queue}); err != nil || len(rep.Queued) != 0 {
		t.Fatalf("second import queued %v %v", rep.Queued, err)
	}
}

// An imported issue keeps its Linear identifier as the task's short name, so
// agents go on calling it by the name they know, and a second import leaves
// the names as they are.
func TestImportedIssuesKeepTheirLinearIdentifier(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG", Finished: FinishedReference}); err != nil {
		t.Fatal(err)
	}
	for _, is := range f.srv.issues {
		ident, _ := is["identifier"].(string)
		id := TaskID(is["id"].(string))
		if got := f.r.KeyTask(ident); got != id {
			t.Errorf("%s finds %q, want %s", ident, got, id)
		}
	}
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatalf("second import: %v", err)
	}
}

// Linear moving an issue's updatedAt with nothing else changed writes
// nothing: source's updated line alone is not a change. An edit still
// patches, and carries the new updated line with it.
func TestAnUpdatedAtBumpAloneWritesNothing(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	is := f.srv.issues[0]
	is["updatedAt"] = "2026-12-01T00:00:00.000Z"
	if rep, err := f.run(t, Options{Team: "ENG"}); err != nil || rep.Patched != 0 {
		t.Fatalf("a bare bump patched %d: %v", rep.Patched, err)
	}
	is["updatedAt"], is["description"] = "2026-12-02T00:00:00.000Z", is["description"].(string)+"\n\nOne more line."
	rep, err := f.run(t, Options{Team: "ENG"})
	if err != nil || rep.Patched == 0 {
		t.Fatalf("an edit patched %d: %v", rep.Patched, err)
	}
	if src := f.state(t).Tasks[TaskID(is["id"].(string))].Sections["source"].Current.Text; !strings.Contains(src, "updated 2026-12-02") {
		t.Fatalf("source after an edit:\n%s", src)
	}
}

// With a QueueLabel, an issue in a Queue state is queued only if it
// carries the label. Losing it withdraws nothing: the queue is tafereel's,
// so a ready a planner gave there is never undone by an import.
func TestOnlyIssuesCarryingTheQueueLabelAreQueuedAndLosingItWithdrawsNothing(t *testing.T) {
	f := setup(t)
	f.srv.byID(strictID)["labels"] = map[string]any{"nodes": []any{map[string]any{"id": "l-ok", "name": "Agents-OK"}}}
	o := Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}, QueueLabel: "agents-ok"}
	if rep, err := f.run(t, o); err != nil || !slices.Equal(rep.Queued, []string{TaskID(strictID)}) {
		t.Fatalf("queued %v %v", rep.Queued, err)
	}
	f.srv.byID(strictID)["labels"] = map[string]any{"nodes": []any{}}
	f.srv.byID(strictID)["updatedAt"] = "2026-12-01T00:00:00.000Z"
	if rep, err := f.run(t, o); err != nil || len(rep.Withdrawn) != 0 || len(rep.Queued) != 0 {
		t.Fatalf("after the label went: %+v %v", rep, err)
	}
	if q, err := f.r.Queued(); err != nil || !q[TaskID(strictID)] {
		t.Fatalf("the ready went with the label: %v %v", q, err)
	}
	// Out of the Queue states, it is withdrawn, label or not.
	f.srv.byID(strictID)["state"] = map[string]any{"name": "Done", "type": "completed"}
	f.srv.byID(strictID)["updatedAt"] = "2026-12-02T00:00:00.000Z"
	if rep, err := f.run(t, o); err != nil || !slices.Equal(rep.Withdrawn, []string{TaskID(strictID)}) {
		t.Fatalf("after it left the Queue states: %+v %v", rep, err)
	}
}

// Work an agent was doing in Linear before it moved is queued for it: an
// issue started in Linear and delegated to one of the workspace's agents
// becomes ready though no Queue state names it, only that agent may take
// it, it is not withdrawn while it stays so, and a started issue with no
// agent delegate is left out, and one that stops being started leaves the
// queue.
func TestAnAgentsInFlightLinearWorkIsQueuedForItAlone(t *testing.T) {
	f := setup(t)
	f.repolicy(t, func(d *kernel.PolicyDoc) {
		w := d.Agents["w1@pat"]
		w.Aliases = []string{kernel.AliasOf("Worker Bot")}
		d.Agents["w1@pat"] = w
	})
	for _, is := range f.srv.issues {
		is["state"] = map[string]any{"name": "In Progress", "type": "started"}
	}
	f.srv.byID(strictID)["delegate"] = map[string]any{"id": "u-w1", "name": "Worker Bot"}
	// Started, delegated to someone who is no agent here.
	f.srv.issues[1]["delegate"] = map[string]any{"id": "u-x", "name": "Somebody Else"}
	o := Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo"}}
	rep, err := f.run(t, o)
	if err != nil || !slices.Equal(rep.Queued, []string{TaskID(strictID)}) {
		t.Fatalf("queued %v %v", rep.Queued, err)
	}
	task := f.state(t).Tasks[TaskID(strictID)]
	if err := kernel.MayTake(task, "w1@pat"); err != nil {
		t.Fatalf("the delegate may not take its own work: %v", err)
	}
	if err := kernel.MayTake(task, "v1@pat"); err == nil {
		t.Fatal("another agent may take work delegated to w1")
	}
	for _, is := range f.srv.issues {
		is["updatedAt"] = "2026-12-01T00:00:00.000Z"
	}
	if rep, err := f.run(t, o); err != nil || len(rep.Queued) != 0 || len(rep.Withdrawn) != 0 {
		t.Fatalf("the next import: %+v %v", rep, err)
	}
	// Moved back to Backlog, still delegated: a reservation, not work in
	// flight, so it leaves the queue.
	f.srv.byID(strictID)["state"] = map[string]any{"name": "Backlog", "type": "backlog"}
	f.srv.byID(strictID)["updatedAt"] = "2026-12-02T00:00:00.000Z"
	if rep, err := f.run(t, o); err != nil || !slices.Equal(rep.Withdrawn, []string{TaskID(strictID)}) {
		t.Fatalf("after it left started: %+v %v", rep, err)
	}
}

// Linear's bare "Argument Validation Error" names no cause; the reason it
// gives a person is in the error's extensions, and the error carries it.
func TestALinearErrorCarriesTheReasonFromItsExtensions(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"errors":[{"message":"Argument Validation Error","extensions":{"code":"INVALID_INPUT","userPresentableMessage":"Title is too long."}}]}`))
	}))
	defer ts.Close()
	err := (&Client{URL: ts.URL, Key: "k"}).do(context.Background(), "query { x }", nil, &struct{}{})
	if err == nil || !strings.Contains(err.Error(), "Argument Validation Error") || !strings.Contains(err.Error(), "Title is too long.") {
		t.Fatalf("got %v", err)
	}
}

// An objective the import makes from a Linear project names that project
// in refs.linear, so a tool joining tafereel to Linear joins on the id, not
// the title; an objective that already exists is left alone.
func TestAnImportedObjectiveNamesItsLinearProjectInRefs(t *testing.T) {
	made := &Project{ID: "p0000000-0000-4000-8000-000000000001", Name: "Launch"}
	kept := &Project{ID: "p0000000-0000-4000-8000-000000000002", Name: "Kept"}
	issues := []Issue{
		{ID: "e0000000-0000-4000-8000-000000000001", Identifier: "ENG-1", Title: "a", State: State{Type: "started", Name: "In Progress"}, Project: made},
		{ID: "e0000000-0000-4000-8000-000000000002", Identifier: "ENG-2", Title: "b", State: State{Type: "started", Name: "In Progress"}, Project: kept},
	}
	objs := map[string]kernel.Objective{ObjectiveID(kept.ID): {V: 1, Title: "Kept, renamed by a person"}}
	p := MakePlan(&kernel.State{}, objs, issues, "linear@pat", true, Fill{})
	if len(p.Objectives) != 1 || p.Objectives[0].ID != ObjectiveID(made.ID) || p.Objectives[0].Objective.Refs["linear"] != made.ID {
		t.Fatalf("objectives written: %+v", p.Objectives)
	}
}

// A filer says who takes its issues: Routes files a Linear user's issues
// into an objective of the workspace's own, moving a task the import had
// put in its project's objective, and QueueRoutes queues them only by their
// route line, at the line's priority, whatever their Linear state. A line
// naming another route keeps an issue out even in a Queue state, the line
// counts on no other creator's issue, a finished issue is not queued, and
// a line that comes to name another route withdraws the ready.
func TestAFilersIssuesAreQueuedOnlyByARouteLineNamingThisFleet(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG", Finished: FinishedOpen}); err != nil {
		t.Fatal(err)
	}
	strict := TaskID(strictID)
	if obj := f.state(t).Tasks[strict].Objective; obj == "" {
		t.Fatal("the fixture's issue has no project objective to move from")
	}
	if _, err := f.r.WriteObjective(f.desk, "bot-work", kernel.Objective{V: 1, Title: "Work the bot files"}, f.pol, parse(edited).Unix()); err != nil {
		t.Fatal(err)
	}
	bot := map[string]any{"id": "u-bot", "name": "Bot"}
	is := f.srv.byID(strictID)
	desc := fmt.Sprint(is["description"])
	bump := func(m map[string]any, at string) { m["updatedAt"] = at }
	is["creator"], is["state"] = bot, map[string]any{"name": "Backlog", "type": "backlog"}
	is["description"] = desc + "\n\nRoute: our-fleet · priority 4"
	bump(is, "2026-12-01T00:00:00.000Z")
	// In Todo, a Queue state, with a done-when, but routed elsewhere.
	other := f.srv.issues[1]
	other["creator"], other["description"] = bot, desc+"\n\nRoute: someone-else · priority 4"
	bump(other, "2026-12-01T00:00:00.000Z")
	done := f.srv.issues[2] // completed, filed open, with a done-when
	done["creator"], done["description"] = bot, fmt.Sprint(done["description"])+"\n\nRoute: our-fleet · priority 4"
	bump(done, "2026-12-01T00:00:00.000Z")
	o := Options{Team: "ENG", Queue: []string{"todo"}, Routes: map[string]string{"u-bot": "bot-work"}, QueueRoutes: map[string]string{"u-bot": "our-fleet"}}
	rep, err := f.run(t, o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.Queued, []string{strict}) || !slices.Contains(rep.Retargeted, strict) {
		t.Fatalf("queued %v, retargeted %v", rep.Queued, rep.Retargeted)
	}
	if obj := f.state(t).Tasks[strict].Objective; obj != "bot-work" {
		t.Fatalf("the bot's issue is under %q", obj)
	}
	ready, err := f.r.List(kernel.ReadyPrefix, f.pol)
	if err != nil || len(ready) != 1 || ready[0].Priority != 4 {
		t.Fatalf("ready %+v %v", ready, err)
	}
	// Someone else's issue naming the route is read as text, not a route.
	other["creator"], other["state"] = map[string]any{"id": "u-person", "name": "Person"}, map[string]any{"name": "Backlog", "type": "backlog"}
	other["description"] = desc + "\n\nRoute: our-fleet · priority 4"
	bump(other, "2026-12-02T00:00:00.000Z")
	if rep, err := f.run(t, o); err != nil || len(rep.Queued) != 0 {
		t.Fatalf("another creator's route line queued %v %v", rep.Queued, err)
	}
	is["description"] = desc + "\n\nRoute: someone-else"
	bump(is, "2026-12-03T00:00:00.000Z")
	if rep, err := f.run(t, o); err != nil || !slices.Equal(rep.Withdrawn, []string{strict}) {
		t.Fatalf("rerouted away: %+v %v", rep, err)
	}
}

func TestARouteLineGivesItsNameAndItsPriorityIfAny(t *testing.T) {
	for _, c := range []struct {
		in   string
		name string
		prio int
	}{
		{"Done when: x\nRoute: our-fleet · priority 3\n", "our-fleet", 3},
		{"route:  pat ·priority 0", "pat", 0},
		{"Route: pat", "pat", -1},
		{"See Route: pat · priority 3", "", -1},
		{"Route: pat · priority 7", "", -1},
		{"", "", -1},
	} {
		if n, p := RouteLine(c.in); n != c.name || p != c.prio {
			t.Errorf("RouteLine(%q) = %q, %d; want %q, %d", c.in, n, p, c.name, c.prio)
		}
	}
}
