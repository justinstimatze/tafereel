package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fixture is a workspace with one ready task and a policy where invite
// recorded the GitHub accounts of ana (a person, as a member too) and of
// the login Bo-GH as bo.
type fixture struct {
	freshness
	label string
	sh    mcpserver.Shared
	repo  kernel.Repo
	keys  kernel.Keys
	mu    sync.Mutex
	doc   kernel.PolicyDoc
}

func (f *fixture) auth() (kernel.Auth, error) { return f.keys, nil }
func (f *fixture) repository() kernel.Repo    { return f.repo }
func (f *fixture) name() string               { return f.label }
func (f *fixture) shared() *mcpserver.Shared  { return &f.sh }
func (f *fixture) publish() error             { return nil } // its repo is the workspace itself
func (f *fixture) member(id who) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return memberOf(f.doc, id)
}

// ghid is the account id the fake GitHub gives a login that names none.
func ghid(login string) int64 {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(login)))
	return int64(h.Sum32()%1_000_000) + 2
}

// account is the alias invite records for login's GitHub account.
func account(login string) string { return kernel.AliasOf(kernel.GitHubAccount(ghid(login))) }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newWorkspace(t, "ws", kernel.PolicyDoc{
		People: map[string]string{"ana": "ssh-ed25519 x"},
		Members: map[string]kernel.Member{
			"ana": {Name: "Ana", Aliases: []string{account("ana")}},
			"bo":  {Name: "Bo", Aliases: []string{kernel.AliasOf("Bo-GH"), account("Bo-GH")}},
		},
	}, "bo", "which region is bo's cache in?")
}

// newWorkspace is a workspace named name with one ready task, whose spec
// names the workspace, and a question only to's pulse shows.
func newWorkspace(t *testing.T, name string, doc kernel.PolicyDoc, to, question string) *fixture {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	pub, k, _ := ed25519.GenerateKey(rand.Reader)
	planner := kernel.Signer{Agent: "planner", Key: k}
	f := &fixture{label: name, repo: kernel.Repo{Dir: dir}, keys: kernel.Keys{"planner": pub}, doc: doc}
	// Runs before dir is removed and after the servers close: a server's
	// first fold saves its snapshot into dir in the background, unawaited
	// by a session that only connects.
	t.Cleanup(f.sh.Settle)
	e := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "do t1 in " + name, "done-when": "- [ ] t1 works"}}
	if _, err := f.repo.Append(planner, 0, e, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.MakeReady(f.keys, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	// Only to's pulse shows this: it proves whom a session reads as.
	ask := kernel.Event{V: 1, Kind: kernel.KindAsk, Task: "t1", Text: question, To: to}
	if _, err := f.repo.Append(planner, 0, ask, 200); err != nil {
		t.Fatal(err)
	}
	return f
}

// fakeUpstream stands in for GitHub: it answers the token exchange and
// /user, and the code a test sends to the callback is the login it vouches
// for, with "#<n>" to give its numeric id (ghid of the login when absent).
func fakeUpstream(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		writeJSON(w, 200, map[string]string{"access_token": "up-" + r.Form.Get("code"), "token_type": "bearer"})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		login, id, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer up-"), "#")
		n, _ := strconv.ParseInt(id, 10, 64)
		if n == 0 {
			n = ghid(login)
		}
		writeJSON(w, 200, map[string]any{"login": login, "id": n})
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

type connector struct {
	url  string
	logs *bytes.Buffer
	c    *http.Client // follows no redirects
}

func start(t *testing.T, srcs ...source) *connector {
	return startIn(t, t.TempDir(), srcs...)
}

// startIn starts a connector keeping its state in dir.
func startIn(t *testing.T, dir string, srcs ...source) *connector {
	up := fakeUpstream(t)
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() }) // a session's event stream never ends by itself
	logs := &bytes.Buffer{}
	var err error
	h, err = newHandler(srv.URL, GitHub{ClientID: "cid", ClientSecret: "sec", AuthURL: up.URL + "/authorize", TokenURL: up.URL + "/token", UserURL: up.URL + "/user"},
		srcs, dir, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return &connector{url: srv.URL, logs: logs, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// register registers a chat client whose redirect URI is redirect.
func (c *connector) register(t *testing.T, redirect string) string {
	t.Helper()
	res, err := c.c.Post(c.url+"/register", "application/json", strings.NewReader(`{"redirect_uris":["`+redirect+`"],"client_name":"chat"}`))
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("register: %v %v", err, res.Status)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.NewDecoder(res.Body).Decode(&reg)
	return reg.ClientID
}

var challenge = func() string {
	sum := sha256.Sum256([]byte(strings.Repeat("v", 50)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}()

// toConsent runs a sign-in as the upstream login up to the consent page:
// authorize with PKCE for client, then the upstream callback. It returns
// the callback's response.
func (c *connector) toConsent(t *testing.T, client, login string) *http.Response {
	t.Helper()
	return c.toConsentWith(t, client, login, nil)
}

// toConsentWith is toConsent with extra parameters on the authorize request.
func (c *connector) toConsentWith(t *testing.T, client, login string, extra url.Values) *http.Response {
	t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {"https://chat.example/cb"}, "state": {"chat-state"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	for k, v := range extra {
		q[k] = v
	}
	res, err := c.c.Get(c.url + "/authorize?" + q.Encode())
	if err != nil || res.StatusCode != http.StatusFound {
		t.Fatalf("authorize: %v %v", err, res.Status)
	}
	toUp, _ := url.Parse(res.Header.Get("Location"))
	cb, err := c.c.Get(c.url + "/github/callback?" + url.Values{"code": {login}, "state": {toUp.Query().Get("state")}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	return cb
}

var consentToken = regexp.MustCompile(`name="consent" value="([^"]+)"`)

// answer posts the consent page's form with allow, sending cookie as the
// browser's consent cookie ("" for none). The test server is plain http,
// so the Secure cookie is sent by hand.
func (c *connector) answer(t *testing.T, page *http.Response, allow, cookie string) *http.Response {
	t.Helper()
	return c.answerWith(t, page, allow, cookie, nil)
}

// answerWith answers the consent page ticking the workspaces in ws, or,
// when ws is nil, with Allow all.
func (c *connector) answerWith(t *testing.T, page *http.Response, allow, cookie string, ws []string) *http.Response {
	t.Helper()
	body, _ := io.ReadAll(page.Body)
	m := consentToken.FindSubmatch(body)
	if m == nil {
		t.Fatalf("no consent form in %s: %s", page.Status, body)
	}
	if ws == nil && allow == "yes" {
		allow = "all"
	}
	req, _ := http.NewRequest("POST", c.url+"/consent", strings.NewReader(url.Values{"consent": {string(m[1])}, "allow": {allow}, "ws": ws}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: consentCookie, Value: cookie})
	}
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func cookieOf(res *http.Response) string {
	for _, ck := range res.Cookies() {
		if ck.Name == consentCookie {
			return ck.Value
		}
	}
	return ""
}

// signIn runs a chat's whole sign-in as the upstream login: register,
// authorize with PKCE, the upstream callback, and allowing it on the
// consent page. It returns the last response and, when that redirected to
// the chat, the token its code was exchanged for (with the verifier unless
// skipVerifier).
func (c *connector) signIn(t *testing.T, login string, skipVerifier bool) (*http.Response, string) {
	t.Helper()
	cb, tok := c.signInAs(t, login, skipVerifier)
	return cb, tok.AccessToken
}

// tokens is what /token answers.
type tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Error        string `json:"error"`
	client       string
}

// signInAs is signIn keeping the client and refresh token.
func (c *connector) signInAs(t *testing.T, login string, skipVerifier bool) (*http.Response, tokens) {
	t.Helper()
	return c.signInChoosing(t, login, skipVerifier, nil)
}

// signInChoosing is signInAs ticking only the workspaces in ws (with Allow all
// when nil).
func (c *connector) signInChoosing(t *testing.T, login string, skipVerifier bool, ws []string) (*http.Response, tokens) {
	t.Helper()
	return c.signInWith(t, login, skipVerifier, ws, nil)
}

// signInWith is signInChoosing with extra parameters on the authorize request.
func (c *connector) signInWith(t *testing.T, login string, skipVerifier bool, ws []string, extra url.Values) (*http.Response, tokens) {
	t.Helper()
	client := c.register(t, "https://chat.example/cb")
	cb := c.toConsentWith(t, client, login, extra)
	if cb.StatusCode != http.StatusOK {
		return cb, tokens{}
	}
	cb = c.answerWith(t, cb, "yes", cookieOf(cb), ws)
	if cb.StatusCode != http.StatusFound {
		return cb, tokens{}
	}
	back, _ := url.Parse(cb.Header.Get("Location"))
	if back.Host != "chat.example" || back.Query().Get("state") != "chat-state" {
		t.Fatalf("callback sent the browser to %s", back)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "redirect_uri": {"https://chat.example/cb"}, "client_id": {client}}
	if !skipVerifier {
		form.Set("code_verifier", strings.Repeat("v", 50))
	}
	res, err := c.c.PostForm(c.url+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	var tok tokens
	json.NewDecoder(res.Body).Decode(&tok)
	tok.client = client
	return cb, tok
}

// refresh trades a refresh token as client.
func (c *connector) refresh(t *testing.T, client, refresh string) tokens {
	t.Helper()
	res, err := c.c.PostForm(c.url+"/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {client}})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var tok tokens
	json.NewDecoder(res.Body).Decode(&tok)
	return tok
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = "mcp.example" // as behind the proxy: a public name at a loopback listener
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func (c *connector) session(t *testing.T, token string) (*mcp.ClientSession, error) {
	return c.sessionAt(t, token, chatPath)
}

func (c *connector) sessionAt(t *testing.T, token, path string) (*mcp.ClientSession, error) {
	tr := &mcp.StreamableClientTransport{Endpoint: c.url + path, HTTPClient: &http.Client{Transport: bearer(token)}, MaxRetries: -1}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "chat"}, nil).Connect(context.Background(), tr, nil)
	if err == nil {
		t.Cleanup(func() { cs.Close() })
	}
	return cs, err
}

// A chat registers, signs its person in upstream with PKCE, and with the
// token it gets reads the workspace as that person, from a menu whose only
// writes are the three a person makes from a chat: no claim, patch, verify,
// redact, hold or objective. bo is reached through their hashed alias.
func TestASignedInLoginReadsTheWorkspaceAsItsPolicyIDFromTheHostedMenu(t *testing.T) {
	f := newFixture(t)
	c := start(t, f)
	_, tok := c.signIn(t, "Bo-GH", false)
	if tok == "" {
		t.Fatal("no access token for a login the policy names by alias")
	}
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(list.Tools) == 0 {
		t.Fatalf("tools: %v", err)
	}
	offered := map[string]bool{}
	for _, tl := range list.Tools {
		offered[tl.Name] = true
		if !writes[tl.Name] && (tl.Annotations == nil || !tl.Annotations.ReadOnlyHint) {
			t.Fatalf("the connector offers %s, which writes", tl.Name)
		}
	}
	for w := range writes {
		if !offered[w] {
			t.Fatalf("the hosted menu lacks %s", w)
		}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "tafereel_brief", Arguments: map[string]any{"task": "t1"}})
	if err != nil || res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "do t1 in ws") {
		t.Fatalf("brief: %v %+v", err, res)
	}
	pulse, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "tafereel_pulse", Arguments: map[string]any{}})
	if err != nil || pulse.IsError || !strings.Contains(pulse.Content[0].(*mcp.TextContent).Text, "which region is bo's cache in?") {
		t.Fatalf("the session does not read as bo: the question addressed to bo is not in its pulse: %v %+v", err, pulse)
	}
}

// Who may sign in is the policy's call: a login it does not name is
// refused at the callback and never reaches the chat with a code.
func TestALoginThePolicyDoesNotNameIsRefusedAtTheCallback(t *testing.T) {
	c := start(t, newFixture(t))
	cb, tok := c.signIn(t, "eve", false)
	if cb.StatusCode != http.StatusForbidden || tok != "" {
		t.Fatalf("an outsider's callback answered %s", cb.Status)
	}
}

// A code is worth nothing without its PKCE verifier; /mcp without a token
// answers 401 naming where to sign in; and a token stops working once its
// person leaves the policy.
func TestATokenNeedsPKCEAndDiesWithItsPersonsPlaceInThePolicy(t *testing.T) {
	f := newFixture(t)
	c := start(t, f)
	if _, tok := c.signIn(t, "ana", true); tok != "" {
		t.Fatal("a code was exchanged without its PKCE verifier")
	}
	res, err := http.Post(c.url+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil || res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), "oauth-protected-resource") {
		t.Fatalf("/mcp without a token: %v %s %q", err, res.Status, res.Header.Get("WWW-Authenticate"))
	}
	_, tok := c.signIn(t, "ana", false)
	if _, err := c.session(t, tok); err != nil {
		t.Fatalf("ana's session: %v", err)
	}
	f.mu.Lock()
	delete(f.doc.People, "ana")
	delete(f.doc.Members, "ana")
	f.mu.Unlock()
	if _, err := c.session(t, tok); err == nil {
		t.Fatal("a token kept working after its person left the policy")
	}
}

// run calls a tool and returns its text and whether it was refused.
func run(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// twoWorkspaces has the login Bo-GH as bo in ws and as bob in other, ana
// only in ws, and in each a question only its own id for Bo-GH sees.
func twoWorkspaces(t *testing.T) (*fixture, *fixture) {
	a := newFixture(t)
	b := newWorkspace(t, "other", kernel.PolicyDoc{
		People:  map[string]string{"cy": "ssh-ed25519 x"},
		Members: map[string]kernel.Member{"bob": {Name: "Bob", Aliases: []string{account("Bo-GH")}}},
	}, "bob", "which bucket holds bob's logs?")
	return a, b
}

// One sign-in reads every workspace the login is in, each as the id that
// workspace's policy gives it: the pulse with no workspace shows both
// workspaces' questions to it, a named workspace routes there, and with two
// a tool other than the pulse asks which.
func TestALoginInTwoWorkspacesReadsEachAsItsOwnIDThroughOneSignIn(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	_, tok := c.signIn(t, "Bo-GH", false)
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	pulse := first(run(t, cs, "tafereel_pulse", map[string]any{}))
	if !strings.Contains(pulse, "which region is bo's cache in?") || !strings.Contains(pulse, "which bucket holds bob's logs?") {
		t.Fatalf("the pulse across workspaces misses one workspace's question to its own id:\n%s", pulse)
	}
	if got := first(run(t, cs, "tafereel_brief", map[string]any{"task": "t1", "workspace": "other"})); !strings.Contains(got, "do t1 in other") {
		t.Fatalf("a brief naming workspace other read %q", got)
	}
	if got, refused := run(t, cs, "tafereel_brief", map[string]any{"task": "t1"}); !refused || !strings.Contains(got, "ws, other") {
		t.Fatalf("a brief with no workspace, for someone in two, answered %q", got)
	}
}

// A workspace the login is not in gives it nothing, named or through the
// pulse, and one it is removed from stops answering on the next call of the
// same session, without signing in again.
func TestAWorkspaceTheLoginIsNotInGivesItNothingAndOneItLeavesStopsAtOnce(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	_, tok := c.signIn(t, "ana", false)
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	if pulse := first(run(t, cs, "tafereel_pulse", map[string]any{})); strings.Contains(pulse, "other") {
		t.Fatalf("ana's pulse shows a workspace she is not in:\n%s", pulse)
	}
	if got, refused := run(t, cs, "tafereel_brief", map[string]any{"task": "t1", "workspace": "other"}); !refused || strings.Contains(got, "do t1 in other") {
		t.Fatalf("ana read workspace other: %q", got)
	}

	_, tok = c.signIn(t, "Bo-GH", false)
	bo, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	if got := first(run(t, bo, "tafereel_brief", map[string]any{"task": "t1", "workspace": "other"})); !strings.Contains(got, "do t1 in other") {
		t.Fatalf("bo cannot read other before leaving it: %q", got)
	}
	b.mu.Lock()
	delete(b.doc.Members, "bob")
	b.mu.Unlock()
	if got, refused := run(t, bo, "tafereel_brief", map[string]any{"task": "t1", "workspace": "other"}); !refused || strings.Contains(got, "do t1 in other") {
		t.Fatalf("bo still reads other after its policy dropped him: %q", got)
	}
	if pulse := first(run(t, bo, "tafereel_pulse", map[string]any{})); strings.Contains(pulse, "bob's logs") {
		t.Fatalf("bo's pulse still shows other after its policy dropped him:\n%s", pulse)
	}
}

// GitHub lets a login pass to another account, so a login's name admits
// nobody: a policy that names the login ana, as a person or a member, with
// no account recorded for it, refuses every sign-in as ana. A login pinned
// to an account before admission went by account id still gets in by name,
// from that account alone.
func TestASignInIsAdmittedByItsGitHubAccountNeverByTheLoginsName(t *testing.T) {
	doc := kernel.PolicyDoc{
		People:  map[string]string{"ana": "ssh-ed25519 x"},
		Members: map[string]kernel.Member{"bo": {Name: "Bo", Aliases: []string{kernel.AliasOf("Bo-GH")}}},
	}
	f := newWorkspace(t, "ws", doc, "bo", "q")
	c := start(t, f)
	for _, login := range []string{"ana", "ana#7", "Bo-GH"} {
		if cb, tok := c.signIn(t, login, false); tok != "" || cb.StatusCode != http.StatusForbidden {
			t.Errorf("%s, named by the policy with no account recorded, answered %s", login, cb.Status)
		}
	}
	f.mu.Lock()
	f.doc.Members = map[string]kernel.Member{"ana": {Aliases: []string{kernel.AliasOf(kernel.GitHubAccount(7))}}}
	f.mu.Unlock()
	if _, tok := c.signIn(t, "ana#7", false); tok == "" {
		t.Fatal("ana's recorded account was refused")
	}
	if cb, tok := c.signIn(t, "ana#8", false); tok != "" {
		t.Fatalf("another account using the login ana answered %s", cb.Status)
	}
	// The account, not the name: ana's account signs in under a new login.
	if _, tok := c.signIn(t, "ana-renamed#7", false); tok == "" {
		t.Fatal("ana's account under a renamed login was refused")
	}

	// Pins from before: cy was pinned to account 9 when names admitted.
	state := t.TempDir()
	os.WriteFile(filepath.Join(state, "pins.json"), []byte(`{"cy":9}`), 0o600)
	g := newWorkspace(t, "old", kernel.PolicyDoc{People: map[string]string{"cy": "ssh-ed25519 x", "dee": "ssh-ed25519 x"}}, "cy", "q")
	old := startIn(t, state, g)
	if _, tok := old.signIn(t, "cy#9", false); tok == "" {
		t.Fatal("a login pinned before admission went by account was refused")
	}
	for _, login := range []string{"cy#10", "dee"} {
		if _, tok := old.signIn(t, login, false); tok != "" {
			t.Errorf("%s got in by name", login)
		}
	}
	// eve gets in by her recorded account, which pins her login; once the
	// account leaves the policy, a restart must not let her name in.
	g.mu.Lock()
	g.doc.Members = map[string]kernel.Member{"eve": {Aliases: []string{kernel.AliasOf(kernel.GitHubAccount(11))}}}
	g.mu.Unlock()
	if _, tok := old.signIn(t, "eve#11", false); tok == "" {
		t.Fatal("eve's recorded account was refused")
	}
	g.mu.Lock()
	g.doc.Members, g.doc.People["eve"] = nil, "ssh-ed25519 x"
	g.mu.Unlock()
	// A restart keeps the legacy set as it was, not as the pins grew.
	again := startIn(t, state, g)
	if _, tok := again.signIn(t, "cy#9", false); tok == "" {
		t.Fatal("after a restart the legacy pin was lost")
	}
	if _, tok := again.signIn(t, "eve#11", false); tok != "" {
		t.Fatal("a pin made after admission went by account became legacy on restart")
	}
}

func first(s string, _ bool) string { return s }

// A read from a workspace whose last sync failed starts with the failure and
// how old its data is, so an expired token never reads as a quiet
// workspace, and never with the error's text, which can name the remote; the pulse across workspaces says so only in that workspace's
// block, and the next good sync clears it.
func TestAReadFromAWorkspaceWhoseSyncFailsNamesTheFailureAndTheDataAgeUntilASyncWorks(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	_, tok := c.signIn(t, "Bo-GH", false)
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	a.record(nil, time.Now().Add(-10*time.Minute))
	b.record(nil, time.Now())
	a.record(errors.New("github said 401 Bad credentials"), time.Now())

	brief := first(run(t, cs, "tafereel_brief", map[string]any{"task": "t1", "workspace": "ws"}))
	if !strings.HasPrefix(brief, "note: this workspace's sync is failing; data as of 10m") || !strings.Contains(brief, "do t1 in ws") || strings.Contains(brief, "Bad credentials") {
		t.Fatalf("a brief from a workspace whose sync fails reads:\n%s", brief)
	}
	if other := first(run(t, cs, "tafereel_brief", map[string]any{"task": "t1", "workspace": "other"})); strings.Contains(other, "sync is failing") {
		t.Fatalf("a workspace whose sync works carries the other's note:\n%s", other)
	}
	pulse := first(run(t, cs, "tafereel_pulse", map[string]any{}))
	ws, other, _ := strings.Cut(pulse, "== other")
	if !strings.Contains(ws, "sync is failing") || strings.Contains(other, "sync is failing") {
		t.Fatalf("the pulse across workspaces puts the note in the wrong block:\n%s", pulse)
	}

	a.record(nil, time.Now())
	if brief := first(run(t, cs, "tafereel_brief", map[string]any{"task": "t1", "workspace": "ws"})); strings.Contains(brief, "sync is failing") {
		t.Fatalf("a good sync left the note:\n%s", brief)
	}
}

// The connector's own sync records a failure: a workspace whose clone cannot
// be fetched carries the note after one round of the loop.
func TestAWorkspaceWhoseSyncCannotRunRecordsTheFailure(t *testing.T) {
	ws := &workspace{label: "gone", repo: kernel.Repo{Dir: filepath.Join(t.TempDir(), "missing")}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ws.record(nil, time.Now())
	ws.syncOnce()
	if note := ws.staleness(time.Now()); !strings.Contains(note, "sync is failing") {
		t.Fatalf("a sync that could not run left %q", note)
	}
}

// Anyone may register a client, and GitHub skips its prompt for an app the
// person already approved, so the connector asks before a client reads as
// them. Signed in to GitHub, a person who follows a stranger's authorize
// link gets a page naming the client's address, and no code reaches the
// client until they allow it from the browser that signed in.
func TestASignInGivesTheClientNoCodeUntilThePersonAllowsItFromTheirBrowser(t *testing.T) {
	c := start(t, newFixture(t))
	client := c.register(t, "https://chat.example/cb")

	page := c.toConsent(t, client, "ana")
	if page.StatusCode != http.StatusOK || page.Header.Get("Location") != "" {
		t.Fatalf("the callback answered %s to %q, want the consent page", page.Status, page.Header.Get("Location"))
	}
	if page.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatal("the consent page may be framed by another site")
	}
	ck := cookieOf(page)
	body, _ := io.ReadAll(page.Body)
	if !bytes.Contains(body, []byte("chat.example")) || !bytes.Contains(body, []byte("ana")) {
		t.Fatalf("the consent page names neither the client's address nor the login: %s", body)
	}
	page.Body = io.NopCloser(bytes.NewReader(body))
	if res := c.answer(t, page, "yes", ""); res.StatusCode != http.StatusForbidden {
		t.Fatalf("an approval without the browser's cookie got %s", res.Status)
	}

	page = c.toConsent(t, client, "ana")
	ck = cookieOf(page)
	body, _ = io.ReadAll(page.Body)
	res := c.answer(t, &http.Response{Status: page.Status, Body: io.NopCloser(bytes.NewReader(body))}, "no", ck)
	back, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusFound || back.Query().Get("error") != "access_denied" || back.Query().Get("code") != "" || back.Query().Get("state") != "chat-state" {
		t.Fatalf("deny sent %s to %s", res.Status, back)
	}
	if res := c.answer(t, &http.Response{Status: page.Status, Body: io.NopCloser(bytes.NewReader(body))}, "yes", ck); res.StatusCode == http.StatusFound {
		t.Fatal("a consent token was used twice")
	}

	page = c.toConsent(t, client, "ana")
	res = c.answer(t, page, "yes", cookieOf(page))
	back, _ = url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusFound || back.Host != "chat.example" || back.Query().Get("code") == "" {
		t.Fatalf("allow sent %s to %s, want a code to the chat", res.Status, back)
	}
}

// An authorize request with a redirect_uri the client never registered, or
// none, is refused on the connector's own page: the browser is never sent
// to that address, even with the error the request has.
func TestAnAuthorizeRequestNeverRedirectsToAnAddressTheClientDidNotRegister(t *testing.T) {
	c := start(t, newFixture(t))
	client := c.register(t, "https://chat.example/cb")
	for name, q := range map[string]url.Values{
		"unregistered":   {"response_type": {"token"}, "client_id": {client}, "redirect_uri": {"https://evil.example/cb"}, "state": {"s"}},
		"missing":        {"response_type": {"code"}, "client_id": {client}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}},
		"unknown client": {"response_type": {"token"}, "client_id": {"nobody"}, "redirect_uri": {"https://evil.example/cb"}},
	} {
		res, err := c.c.Get(c.url + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" {
			t.Errorf("%s redirect_uri: %s to %q, want 400 and no redirect", name, res.Status, res.Header.Get("Location"))
		}
	}
}

// A redirect URI that Go and a browser could read as different addresses
// is refused at registration, so the consent page always names the host
// the browser is sent to, and never a host outside ASCII that could pass for
// a name the person knows; its punycode form registers and shows as such.
func TestRegistrationRefusesARedirectURIABrowserCouldReadDifferently(t *testing.T) {
	c := start(t, newFixture(t))
	for _, u := range []string{`https:\\evil.example\cb`, `https:///evil.example/cb`, `https:/\evil.example/cb`, `https:evil.example`, `http://evil.example/cb`, "https://cl\u0430ude.ai/cb"} {
		body, _ := json.Marshal(map[string]any{"redirect_uris": []string{u}})
		res, err := c.c.Post(c.url+"/register", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s registered: %s", u, res.Status)
		}
	}
	c.register(t, "https://chat.example/cb")
	c.register(t, "https://xn--clude-8ve.ai/cb")
}

// A refresh token is checked as a sign-in is: only the client it was issued
// to may trade it, never after its account has left every policy, and a
// spent one is gone. Credentials in the query string and oversized bodies
// are refused before anything is read.
func TestARefreshTokenWorksOnlyForItsClientWhileItsAccountIsStillAdmitted(t *testing.T) {
	f := newFixture(t)
	c := start(t, f)
	_, tok := c.signInAs(t, "ana", false)
	if tok.RefreshToken == "" {
		t.Fatal("no refresh token at sign-in")
	}
	other := c.register(t, "https://chat.example/cb")
	if got := c.refresh(t, other, tok.RefreshToken); got.AccessToken != "" {
		t.Fatal("another client traded ana's refresh token")
	}
	next := c.refresh(t, tok.client, tok.RefreshToken)
	if next.AccessToken == "" {
		t.Fatalf("ana's own client could not refresh: %s", next.Error)
	}
	if again := c.refresh(t, tok.client, tok.RefreshToken); again.AccessToken != "" {
		t.Fatal("a spent refresh token was traded again")
	}

	q := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {next.RefreshToken}, "client_id": {tok.client}}
	res, err := c.c.Post(c.url+"/token?"+q.Encode(), "application/x-www-form-urlencoded", strings.NewReader(q.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("a token request with credentials in its query string answered %s", res.Status)
	}
	big := q.Encode() + "&pad=" + strings.Repeat("x", 9<<10)
	res, err = c.c.Post(c.url+"/token", "application/x-www-form-urlencoded", strings.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("a 9 KiB token request answered %s", res.Status)
	}

	f.mu.Lock()
	delete(f.doc.People, "ana")
	delete(f.doc.Members, "ana")
	f.mu.Unlock()
	if got := c.refresh(t, tok.client, next.RefreshToken); got.AccessToken != "" {
		t.Fatal("ana refreshed after leaving every policy")
	}
}

// A hundred exchanges of one code at once yield one token: go-oauth2 reads a
// code and deletes it in two steps, so /token runs exchanges one at a time.
func TestACodeRedeemedManyTimesAtOnceYieldsOneToken(t *testing.T) {
	c := start(t, newFixture(t))
	for round := 0; round < 30; round++ {
		client := c.register(t, "https://chat.example/cb")
		cb := c.toConsent(t, client, "ana")
		cb = c.answer(t, cb, "yes", cookieOf(cb))
		back, _ := url.Parse(cb.Header.Get("Location"))
		form := url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "redirect_uri": {"https://chat.example/cb"}, "client_id": {client}, "code_verifier": {strings.Repeat("v", 50)}}.Encode()
		var wg sync.WaitGroup
		var won atomic.Int32
		for range 100 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := c.c.Post(c.url+"/token", "application/x-www-form-urlencoded", strings.NewReader(form))
				if err != nil {
					return
				}
				defer res.Body.Close()
				var tok tokens
				json.NewDecoder(res.Body).Decode(&tok)
				if tok.AccessToken != "" {
					won.Add(1)
				}
			}()
		}
		wg.Wait()
		if n := won.Load(); n != 1 {
			t.Fatalf("round %d: one code yielded %d tokens", round, n)
		}
	}
}

// Anyone may register a client, so clients no one has signed in through
// are capped: a registration past the cap evicts the oldest unused one and
// still succeeds, and a client someone signed in through is never evicted,
// so a flood of registrations neither fills the disk nor locks anyone out.
func TestAFloodOfRegistrationsEvictsOnlyUnusedClients(t *testing.T) {
	dir := t.TempDir()
	c := startIn(t, dir, newFixture(t))
	_, used := c.signInAs(t, "ana", false)
	if used.AccessToken == "" {
		t.Fatal("sign-in failed")
	}
	early := c.register(t, "https://chat.example/cb")
	var last string
	for range maxUnused {
		last = c.register(t, "https://chat.example/cb")
	}
	authorize := func(client string) int {
		q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {"https://chat.example/cb"}, "state": {"s"},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
		res, err := c.c.Get(c.url + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := authorize(early); code != http.StatusBadRequest {
		t.Errorf("the oldest unused client survived the flood: %d", code)
	}
	if code := authorize(last); code != http.StatusFound {
		t.Errorf("the newest registration was refused: %d", code)
	}
	cb := c.toConsent(t, used.client, "ana")
	if cb = c.answer(t, cb, "yes", cookieOf(cb)); cb.StatusCode != http.StatusFound {
		t.Fatalf("a client ana signed in through was evicted: %s", cb.Status)
	}
	b, err := os.ReadFile(filepath.Join(dir, "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]any
	if json.Unmarshal(b, &all); len(all) != maxUnused+1 {
		t.Fatalf("clients.json holds %d clients, want %d", len(all), maxUnused+1)
	}
}
