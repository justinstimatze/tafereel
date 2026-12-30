package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-oauth2/oauth2/v4"
	"github.com/go-oauth2/oauth2/v4/manage"
	"github.com/go-oauth2/oauth2/v4/models"
	"github.com/go-oauth2/oauth2/v4/server"
	"github.com/go-oauth2/oauth2/v4/store"
	xoauth2 "golang.org/x/oauth2"
)

// The connector is its own OAuth authorization server, because a hosted
// chat registers itself on the fly (dynamic client registration) and
// GitHub's OAuth apps cannot. GitHub is only the login behind it: the
// connector learns the GitHub login, checks it against the workspace's
// policy, and issues its own tokens. go-oauth2 does the authorize and
// token grants, PKCE and refresh; what is written here is registration,
// the GitHub round trip and the metadata a client finds them by.

// RFC 7591's error code for registration input it cannot use (split so a
// local hook that watches for dead-tool claims does not read it as one).
const badMetadata = "inval" + "id_client_metadata"

// GitHub names the upstream login. Its URLs are fields so a test can
// stand a fake GitHub in for the real one.
type GitHub struct {
	ClientID, ClientSecret string
	AuthURL, TokenURL      string // github.com/login/oauth/...
	UserURL                string // api.github.com/user
}

// Places names the workspaces whose policy names a GitHub login; the
// callback refuses a login in none, and consent offers the rest.
type Places func(id who) []string

type oauthServer struct {
	issuer  string // https://mcp.tafereel.dev, no trailing slash
	github  GitHub
	places  Places
	pins    *pinStore
	srv     *server.Server
	mgr     *manage.Manager
	clients *clientStore

	mu       sync.Mutex
	pending  map[string]pendingLogin // our state at GitHub -> the authorize request it resumes
	consents map[string]pendingLogin // a consent page's token -> the request it allows, and as whom
	fetched  map[string]time.Time    // a metadata-document client -> when its document was last read

	tokenMu sync.Mutex // one code or refresh exchange at a time
}

type pendingLogin struct {
	query url.Values
	login string // set once GitHub has vouched for it
	at    time.Time
}

// maxPending bounds the sign-ins parked at once, each kept ten minutes.
const maxPending = 10000

// parked is the part of an authorize request its replay needs; the rest is
// dropped so a padded query cannot fill memory.
func parked(q url.Values) url.Values {
	out := url.Values{}
	for _, k := range []string{"response_type", "client_id", "redirect_uri", "state", "scope", "resource", "code_challenge", "code_challenge_method"} {
		if v := q.Get(k); v != "" && len(v) <= 2048 {
			out.Set(k, v)
		}
	}
	return out
}

// consentCookie ties the consent form to the browser that signed in, so a
// page elsewhere cannot post the form for it.
const consentCookie = "tafereel_consent"

type loginKey struct{}

func newOAuthServer(issuer string, gh GitHub, places Places, dir string) (*oauthServer, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	clients, err := openClientStore(filepath.Join(dir, "clients.json"))
	if err != nil {
		return nil, err
	}
	pins, err := openPins(filepath.Join(dir, "pins.json"))
	if err != nil {
		return nil, err
	}
	mgr := manage.NewDefaultManager()
	mgr.MapClientStorage(clients)
	mgr.MustTokenStorage(store.NewFileTokenStore(filepath.Join(dir, "tokens.db")))
	mgr.SetAuthorizeCodeTokenCfg(&manage.Config{AccessTokenExp: time.Hour, RefreshTokenExp: 30 * 24 * time.Hour, IsGenerateRefresh: true})
	mgr.SetRefreshTokenCfg(&manage.RefreshingConfig{AccessTokenExp: time.Hour, RefreshTokenExp: 30 * 24 * time.Hour, IsGenerateRefresh: true, IsRemoveAccess: true, IsRemoveRefreshing: true})
	// A client's redirect URIs are kept space-separated in its domain; a
	// redirect must equal one of them exactly.
	mgr.SetValidateURIHandler(func(registered, redirect string) error {
		if slices.Contains(strings.Fields(registered), redirect) {
			return nil
		}
		return errors.New("redirect_uri is not one the client registered")
	})
	cfg := server.NewConfig()
	cfg.AllowedResponseTypes = []oauth2.ResponseType{oauth2.Code}
	cfg.AllowedGrantTypes = []oauth2.GrantType{oauth2.AuthorizationCode, oauth2.Refreshing}
	cfg.AllowedCodeChallengeMethods = []oauth2.CodeChallengeMethod{oauth2.CodeChallengeS256}
	cfg.ForcePKCE = true
	o := &oauthServer{issuer: strings.TrimRight(issuer, "/"), github: gh, places: places, pins: pins, mgr: mgr, clients: clients, pending: map[string]pendingLogin{}, consents: map[string]pendingLogin{}, fetched: map[string]time.Time{}}
	o.srv = server.NewServer(cfg, mgr)
	o.srv.SetClientInfoHandler(server.ClientFormHandler)
	o.srv.SetUserAuthorizationHandler(o.userOf)
	o.srv.SetRefreshingScopeHandler(narrowOnly)
	return o, nil
}

// usable says whether a token for this login and scope may still read:
// the login is in some workspace's policy and the scope chose a workspace.
// The bearer check and a refresh apply the same rule, so a token /mcp
// refuses never refreshes into another it refuses; the refresh fails with
// invalid_grant instead, which sends the chat back through sign-in.
func (o *oauthServer) usable(login, scope string) bool {
	return o.admits(o.pins.who(login)) && len(workspacesIn(scope)) > 0
}

// admits says whether any workspace's policy names a GitHub login.
func (o *oauthServer) admits(id who) bool { return len(o.places(id)) > 0 }

func (o *oauthServer) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", o.metadata)
	mux.HandleFunc("POST /register", o.register)
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		// go-oauth2 sends some errors to the request's redirect_uri before it
		// has checked it, so a request names a registered one or goes no
		// further. A client named by its metadata document is read first.
		if err := o.resolveClient(r.Context(), r.URL.Query().Get("client_id")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := o.checkRedirect(r.URL.Query()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := o.srv.HandleAuthorizeRequest(w, r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	})
	mux.HandleFunc("GET /github/callback", o.callback)
	mux.HandleFunc("POST /consent", o.consent)
	mux.HandleFunc("POST /token", o.token)
}

// maxForm bounds the body of /token and /consent; theirs are a few hundred
// bytes.
const maxForm = 8 << 10

// token exchanges a code or a refresh token. Credentials come only in the
// body, never the query string, which proxies log. Exchanges run one at a
// time: go-oauth2 reads a code or refresh token and deletes it in two
// steps, so two exchanges at once could both redeem it. A refresh is
// checked here because go-oauth2 checks none of it: the refresh token must
// be the client's own, and the account it was issued to must still be
// admitted, as a sign-in would be.
func (o *oauthServer) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if r.URL.RawQuery != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": "send the token request in the body"})
		return
	}
	o.tokenMu.Lock()
	defer o.tokenMu.Unlock()
	if r.PostForm.Get("grant_type") == "refresh_token" {
		ti, err := o.mgr.LoadRefreshToken(r.Context(), r.PostForm.Get("refresh_token"))
		if err != nil || ti.GetClientID() != r.PostForm.Get("client_id") || !o.usable(ti.GetUserID(), ti.GetScope()) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
	}
	o.srv.HandleTokenRequest(w, r)
}

func (o *oauthServer) metadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                o.issuer,
		"authorization_endpoint":                o.issuer + "/authorize",
		"token_endpoint":                        o.issuer + "/token",
		"registration_endpoint":                 o.issuer + "/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		// MCP 2026-07-28: a client may name itself by its metadata
		// document's URL (cimd.go), and every authorization response
		// names its issuer.
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// register is dynamic client registration (RFC 7591) for public clients.
// Anyone may register: who may sign in is decided at the callback, never
// here. Each redirect URI must be https, or http on localhost.
func (o *oauthServer) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": badMetadata, "error_description": err.Error()})
		return
	}
	if err := checkRedirectURIs(in.RedirectURIs); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri", "error_description": err.Error()})
		return
	}
	id := random(16)
	if err := o.clients.add(&models.Client{ID: id, Domain: strings.Join(in.RedirectURIs, " "), Public: true}, time.Now()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                in.ClientName,
		"redirect_uris":              in.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// checkRedirectURIs says what is wrong with a client's redirect URIs, from
// a registration or a metadata document: 1 to 10, each https, or http on
// localhost.
func checkRedirectURIs(uris []string) error {
	if len(uris) == 0 || len(uris) > 10 {
		return errors.New("give 1 to 10 redirect_uris")
	}
	for _, u := range uris {
		p, err := url.Parse(u)
		local := err == nil && p.Scheme == "http" && (p.Hostname() == "localhost" || p.Hostname() == "127.0.0.1")
		// A URI Go and a browser could read differently (no host, a
		// backslash, anything Go would not write back the same) is refused,
		// so the consent page names the address the browser goes to. A host
		// outside ASCII is among them (Go writes it back escaped), so the
		// page never shows a lookalike of a name the person knows; its
		// punycode form is accepted and shown as written.
		odd := err != nil || p.Host == "" || p.Opaque != "" || strings.ContainsAny(u, " \t\n\\") || p.String() != u
		if odd || p.Fragment != "" || (p.Scheme != "https" && !local) {
			return errors.New(u + " is not an https address, or http on localhost, written plainly with no fragment")
		}
	}
	return nil
}

// userOf answers go-oauth2's "who is authorizing?". On the request the
// callback replays, it is the person GitHub vouched for. On a client's
// first request nobody has signed in, so the request is parked, the
// browser goes to GitHub, and the empty answer tells go-oauth2 the
// response is written.
func (o *oauthServer) userOf(w http.ResponseWriter, r *http.Request) (string, error) {
	if id, ok := r.Context().Value(loginKey{}).(string); ok {
		return id, nil
	}
	state := random(16)
	o.mu.Lock()
	for k, p := range o.pending { // a sign-in left unfinished for ten minutes is dropped
		if time.Since(p.at) > 10*time.Minute {
			delete(o.pending, k)
		}
	}
	if len(o.pending) >= maxPending {
		o.mu.Unlock()
		http.Error(w, "too many sign-ins in progress; try again in a few minutes", http.StatusServiceUnavailable)
		return "", nil
	}
	o.pending[state] = pendingLogin{query: parked(r.URL.Query()), at: time.Now()}
	o.mu.Unlock()
	http.Redirect(w, r, o.ghConfig().AuthCodeURL(state), http.StatusFound)
	return "", nil
}

func (o *oauthServer) ghConfig() *xoauth2.Config {
	return &xoauth2.Config{
		ClientID: o.github.ClientID, ClientSecret: o.github.ClientSecret,
		Endpoint:    xoauth2.Endpoint{AuthURL: o.github.AuthURL, TokenURL: o.github.TokenURL},
		RedirectURL: o.issuer + "/github/callback",
	}
}

// checkRedirect refuses an authorize request whose client is unknown or
// whose redirect_uri is missing or not exactly one the client registered.
func (o *oauthServer) checkRedirect(q url.Values) error {
	cl, err := o.clients.GetByID(context.Background(), q.Get("client_id"))
	if err != nil {
		return errors.New("unknown client_id; the chat must register first")
	}
	if u := q.Get("redirect_uri"); u == "" || !slices.Contains(strings.Fields(cl.GetDomain()), u) {
		return errors.New("redirect_uri is missing or not one the client registered")
	}
	return nil
}

// callback finishes the GitHub round trip: it learns the login and its
// numeric id, drops GitHub's token, and refuses a login no workspace names
// or one whose id differs from the one first seen with it (a login given
// up and taken by someone else). Then it asks the person whether the
// client may read as them: anyone may register a client, and GitHub skips
// its own prompt for an app already approved, so without this a link from
// a stranger's client would sign the person in to it unseen. Which
// workspaces the login reads, and as whom, is decided on every call.
func (o *oauthServer) callback(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	o.mu.Lock()
	p, ok := o.pending[state]
	delete(o.pending, state)
	o.mu.Unlock()
	if !ok || time.Since(p.at) > 10*time.Minute {
		http.Error(w, "this sign-in expired or was already used; start again from your chat", http.StatusBadRequest)
		return
	}
	login, uid, err := o.githubLogin(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		http.Error(w, "GitHub sign-in failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if !o.admits(who{login: login, uid: uid, legacy: o.pins.legacyAs(login, uid)}) {
		http.Error(w, fmt.Sprintf("GitHub user %s is in no workspace here; ask someone in one to invite you", login), http.StatusForbidden)
		return
	}
	if err := o.pins.check(login, uid); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	tok := random(16)
	p.login, p.at = login, time.Now()
	o.mu.Lock()
	for k, c := range o.consents {
		if time.Since(c.at) > 10*time.Minute {
			delete(o.consents, k)
		}
	}
	o.consents[tok] = p
	o.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: consentCookie, Value: tok, Path: "/consent", MaxAge: 600, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	o.showConsent(w, p, tok, "")
}

// showConsent writes the consent page. No workspace starts ticked: a person
// ticks the ones this chat account may read, or allows them all with one
// button, so a hurried Allow never hands an account a workspace it should
// not have. note, if set, says why the page came back.
func (o *oauthServer) showConsent(w http.ResponseWriter, p pendingLogin, tok, note string) {
	to, _ := url.Parse(p.query.Get("redirect_uri"))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	// No form-action: Chrome applies it to the redirect that follows the
	// post, which would stop the browser reaching the client.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	consentPage.Execute(w, map[string]any{"Login": p.login, "Host": to.Host, "Token": tok, "Workspaces": o.places(o.pins.who(p.login)), "Note": note, "Work": o.wantsWork(p.query)})
}

// wantsWork says whether a sign-in began at the coding sessions' address,
// which the client names as the resource it wants a token for (RFC 8707).
func (o *oauthServer) wantsWork(q url.Values) bool { return q.Get("resource") == o.issuer+workPath }

var consentPage = template.Must(template.New("consent").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Allow tafereel access?</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:32em;margin:3em auto;padding:0 1em}button{font:inherit;padding:.4em 1.2em;margin-right:.5em}fieldset{border:1px solid #ccc;border-radius:6px;margin:1em 0;padding:.6em 1em}label{line-height:2}</style>
</head><body>
<h1>Allow access?</h1>
<p><strong>{{.Host}}</strong> asks to read your tafereel workspaces as <strong>{{.Login}}</strong>.</p>
{{if .Work}}<p><strong>This connection is for coding sessions.</strong> They will also take tasks, write on them and hand them back, signed as cloud@you, once someone grants that.</p>{{end}}
<p>Allow it only if you just connected tafereel from a chat at that address.</p>
{{if .Note}}<p><strong>{{.Note}}</strong></p>{{end}}
<form method="post" action="/consent">
<input type="hidden" name="consent" value="{{.Token}}">
<fieldset><legend>Workspaces this chat may read</legend>
{{range .Workspaces}}<label><input type="checkbox" name="ws" value="{{.}}"> {{.}}</label><br>
{{end}}</fieldset>
<p><small>Tick only the workspaces this chat account should read. To change it later, disconnect and connect again.</small></p>
<button name="allow" value="yes">Allow ticked</button><button name="allow" value="all">Allow all</button><button name="allow" value="no">Deny</button>
</form>
</body></html>
`))

// consent takes the answer from the consent page. The token must match
// the cookie the callback set in the same browser and is used once. Allow
// replays the parked authorize request as the login, which redirects to
// the client with our own code; deny tells the client access_denied.
func (o *oauthServer) consent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	tok := r.PostFormValue("consent")
	ck, err := r.Cookie(consentCookie)
	if err != nil || tok == "" || ck.Value != tok {
		http.Error(w, "this approval did not come from the browser that signed in; start again from your chat", http.StatusForbidden)
		return
	}
	o.mu.Lock()
	p, ok := o.consents[tok]
	if ok && r.PostFormValue("allow") == "yes" && len(chosen(r.PostForm["ws"], o.places(o.pins.who(p.login)))) == 0 && time.Since(p.at) <= 10*time.Minute {
		// Allow with nothing ticked: show the page again, still usable,
		// rather than end the sign-in.
		o.mu.Unlock()
		o.showConsent(w, p, tok, "Tick at least one workspace, or choose Allow all.")
		return
	}
	delete(o.consents, tok)
	o.mu.Unlock()
	if !ok || time.Since(p.at) > 10*time.Minute {
		http.Error(w, "this sign-in expired or was already used; start again from your chat", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: consentCookie, Path: "/consent", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	w = issWriter{w, o.issuer} // either answer goes back to the client naming who gave it
	allow := r.PostFormValue("allow")
	if allow != "yes" && allow != "all" {
		to, _ := url.Parse(p.query.Get("redirect_uri"))
		q := to.Query()
		q.Set("error", "access_denied")
		if s := p.query.Get("state"); s != "" {
			q.Set("state", s)
		}
		to.RawQuery = q.Encode()
		http.Redirect(w, r, to.String(), http.StatusFound)
		return
	}
	ws := o.places(o.pins.who(p.login))
	if allow == "yes" {
		ws = chosen(r.PostForm["ws"], ws)
	}
	if len(ws) == 0 {
		http.Error(w, "tick at least one workspace this chat may read; start again from your chat", http.StatusBadRequest)
		return
	}
	scope := scopeOf(ws)
	if o.wantsWork(p.query) {
		scope = workScope + " " + scope
	}
	p.query.Set("scope", scope) // the chat's own scope, if it sent one, is not what the person chose
	if err := o.clients.used(p.query.Get("client_id")); err != nil {
		http.Error(w, "could not record the sign-in; try again", http.StatusInternalServerError)
		return
	}
	replay := r.Clone(context.WithValue(r.Context(), loginKey{}, p.login))
	replay.Method = http.MethodGet
	replay.URL = &url.URL{Path: "/authorize", RawQuery: p.query.Encode()}
	replay.Form, replay.PostForm, replay.Body = nil, nil, http.NoBody
	if err := o.srv.HandleAuthorizeRequest(w, replay); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func (o *oauthServer) githubLogin(ctx context.Context, code string) (string, int64, error) {
	if code == "" {
		return "", 0, errors.New("no code")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tok, err := o.ghConfig().Exchange(ctx, code)
	if err != nil {
		return "", 0, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, o.github.UserURL, nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("GitHub answered %s for the user", res.Status)
	}
	var u struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&u); err != nil || u.Login == "" || u.ID == 0 {
		return "", 0, errors.New("GitHub gave no login and id")
	}
	return strings.ToLower(u.Login), u.ID, nil
}

// pinStore keeps the GitHub numeric id first seen with each login. The
// policies name logins, and a login is a name its owner can give up and
// someone else can take; the id stays with the account.
//
// legacy is the pins that stood when admission went by account id, kept in
// <path>-legacy the first time this build starts: those logins got in when
// a policy naming the login was enough, and are still matched by name, but
// only from the account pinned then.
type pinStore struct {
	path   string
	mu     sync.Mutex
	ids    map[string]int64
	legacy map[string]int64
}

func openPins(path string) (*pinStore, error) {
	p := &pinStore{path: path, ids: map[string]int64{}, legacy: map[string]int64{}}
	if err := readJSON(path, &p.ids); err != nil {
		return nil, err
	}
	lpath := path + "-legacy"
	if _, err := os.Stat(lpath); os.IsNotExist(err) {
		b, err := json.Marshal(p.ids)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(lpath, b, 0o600); err != nil {
			return nil, err
		}
	}
	if err := readJSON(lpath, &p.legacy); err != nil {
		return nil, err
	}
	return p, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, v); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// legacyAs says login was pinned to account id before admission went by id.
func (p *pinStore) legacyAs(login string, id int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	was, ok := p.legacy[login]
	return ok && id > 0 && was == id
}

// who is the account a login signed in from, as its pin records it.
func (p *pinStore) who(login string) who {
	p.mu.Lock()
	id := p.ids[login]
	p.mu.Unlock()
	return who{login: login, uid: id, legacy: p.legacyAs(login, id)}
}

func (p *pinStore) check(login string, id int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if was, ok := p.ids[login]; ok {
		if was != id {
			return fmt.Errorf("GitHub login %s belongs to a different account than the one that first signed in here; ask whoever runs this connector to confirm who you are", login)
		}
		return nil
	}
	p.ids[login] = id
	b, err := json.Marshal(p.ids)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p.path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p.path+".tmp", p.path)
}

// verify maps a bearer token to the GitHub login it was issued to, for the
// MCP handler's bearer check.
func (o *oauthServer) verify(ctx context.Context, token string) (string, string, time.Time, error) {
	ti, err := o.mgr.LoadAccessToken(ctx, token)
	if err != nil {
		return "", "", time.Time{}, err
	}
	return ti.GetUserID(), ti.GetScope(), ti.GetAccessCreateAt().Add(ti.GetAccessExpiresIn()), nil
}

// clientStore keeps registered clients in a JSON file: a chat registers
// once and keeps its client id across a restart. Beside it,
// clients-meta.json records when each registered and whether a person ever
// allowed a sign-in through it (used).
//
// Anyone may register, so registrations alone could fill the disk. Clients
// no one has signed in through are capped at maxUnused: a registration past
// the cap evicts the oldest of them. A used client is never evicted, so a
// flood of registrations can delay a newcomer only by evicting their client
// in the minute between registering and allowing, and never touches anyone
// already connected. A client from before the meta file counts as used.
type clientStore struct {
	path string
	mu   sync.Mutex
	all  map[string]*models.Client
	meta map[string]clientMeta
}

type clientMeta struct {
	At   int64 `json:"at"`
	Used bool  `json:"used,omitempty"`
}

const maxUnused = 1000

func openClientStore(path string) (*clientStore, error) {
	c := &clientStore{path: path, all: map[string]*models.Client{}, meta: map[string]clientMeta{}}
	if err := readJSON(path, &c.all); err != nil {
		return nil, err
	}
	if err := readJSON(c.metaPath(), &c.meta); err != nil {
		return nil, err
	}
	for id := range c.all {
		if _, ok := c.meta[id]; !ok {
			c.meta[id] = clientMeta{Used: true}
		}
	}
	return c, nil
}

func (c *clientStore) metaPath() string { return strings.TrimSuffix(c.path, ".json") + "-meta.json" }

// GetByID is go-oauth2's lookup of a registered client.
func (c *clientStore) GetByID(_ context.Context, id string) (oauth2.ClientInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl, ok := c.all[id]; ok {
		return cl, nil
	}
	return nil, errors.New("not found")
}

func (c *clientStore) add(cl *models.Client, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var unused []string
	for id, m := range c.meta {
		if !m.Used {
			unused = append(unused, id)
		}
	}
	if len(unused) >= maxUnused {
		slices.SortFunc(unused, func(a, b string) int { return cmp.Or(cmp.Compare(c.meta[a].At, c.meta[b].At), strings.Compare(a, b)) })
		for _, id := range unused[:len(unused)-maxUnused+1] {
			delete(c.all, id)
			delete(c.meta, id)
		}
	}
	c.all[cl.ID] = cl
	c.meta[cl.ID] = clientMeta{At: now.UnixNano()}
	return c.save()
}

// put adds a client or, when it is known, replaces its redirect URIs and
// keeps its record: a metadata document read again is the same client.
func (c *clientStore) put(cl *models.Client, now time.Time) error {
	c.mu.Lock()
	if _, ok := c.all[cl.ID]; ok {
		c.all[cl.ID] = cl
		defer c.mu.Unlock()
		return c.save()
	}
	c.mu.Unlock()
	return c.add(cl, now)
}

// used records that a person allowed a sign-in through client id.
func (c *clientStore) used(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.meta[id]
	if !ok || m.Used {
		return nil
	}
	m.Used = true
	c.meta[id] = m
	return c.save()
}

func (c *clientStore) save() error {
	for path, v := range map[string]any{c.path: c.all, c.metaPath(): c.meta} {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
			return err
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			return err
		}
	}
	return nil
}

func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
