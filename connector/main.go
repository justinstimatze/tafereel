// Command connector serves tafereel workspaces to hosted chats (claude.ai
// and the like) over MCP with GitHub sign-in, for people with nothing
// installed. A sign-in reads the workspaces its person ticks, and writes
// there (comment, answer or ask, file) as connector@<person> once a person
// grants that key (keys.go, DESIGN.md "Signing through the connector"). It is its own module so the OAuth library it uses stays
// out of tafereel's core go.mod.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/mcpserver"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address; Caddy in front terminates TLS")
	issuer := flag.String("issuer", "https://mcp.tafereel.dev", "the public URL people add as a connector")
	clone := flag.String("clone", "", "one workspace's URL; the connector keeps its own clone (token in $TAFEREEL_GITHUB_TOKEN)")
	roots := flag.String("roots", "", "that workspace's pinned person keys ('<person> ssh-ed25519 ...'), as for tafereel -roots")
	config := flag.String("workspaces", "", `several workspaces, a JSON list of {"name","clone","roots","token_env"}, in place of -clone and -roots`)
	state := flag.String("state", "", "directory for registered clients and tokens (default: the user config dir)")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	fail := func(err error) { log.Error("connector", "error", err); os.Exit(1) }
	var specs []spec
	switch {
	case *config != "":
		b, err := os.ReadFile(*config)
		if err == nil {
			err = json.Unmarshal(b, &specs)
		}
		if err != nil || len(specs) == 0 {
			fail(fmt.Errorf("-workspaces %s: %v", *config, err))
		}
	case *clone != "" && *roots != "":
		specs = []spec{{Name: strings.TrimSuffix(filepath.Base(*clone), ".git"), Clone: *clone, Roots: *roots, TokenEnv: "TAFEREEL_GITHUB_TOKEN"}}
	default:
		fail(fmt.Errorf("connector needs -workspaces, or -clone and -roots"))
	}
	if *state == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			fail(err)
		}
		*state = filepath.Join(d, "tafereel-connector")
	}
	var app *githubApp
	if id := os.Getenv("GITHUB_APP_ID"); id != "" {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || os.Getenv("GITHUB_APP_KEY") == "" {
			fail(fmt.Errorf("GITHUB_APP_ID needs a number and GITHUB_APP_KEY the path of the app's private key"))
		}
		app = &githubApp{id: n, keyPath: os.Getenv("GITHUB_APP_KEY")}
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		fail(err)
	}
	var wss []*workspace
	var srcs []source
	for _, sp := range specs {
		r, err := kernel.OpenManaged(sp.Clone, filepath.Join(cache, "tafereel", "clones"), os.Getenv(sp.TokenEnv))
		if err != nil {
			fail(fmt.Errorf("%s: %w", sp.Name, err))
		}
		if app != nil {
			if src, err := app.tokenSource(sp.Clone); err != nil {
				log.Warn("github app", "workspace", sp.Name, "error", err, "pushes with", sp.TokenEnv)
			} else {
				r.TokenSource = src
				log.Info("github app", "workspace", sp.Name, "pushes with", "installation token")
			}
		}
		// A ref the remote lost is kept here and named by every later sync;
		// it is no reason to stay down.
		if _, err := r.Sync(); err != nil && !errors.Is(err, kernel.ErrRolledBack) && !errors.Is(err, kernel.ErrForked) {
			fail(fmt.Errorf("%s: %w", sp.Name, err))
		}
		rootKeys, err := loadRoots(sp.Roots)
		if err != nil {
			fail(err)
		}
		ws := &workspace{label: sp.Name, repo: r, roots: rootKeys, log: log.With("workspace", sp.Name)}
		ws.record(nil, time.Now())
		if err := ws.reload(); err != nil {
			fail(fmt.Errorf("%s: %w", sp.Name, err))
		}
		wss, srcs = append(wss, ws), append(srcs, ws)
	}
	gh := GitHub{
		ClientID: os.Getenv("GITHUB_CLIENT_ID"), ClientSecret: os.Getenv("GITHUB_CLIENT_SECRET"),
		AuthURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token",
		UserURL: "https://api.github.com/user",
	}
	if gh.ClientID == "" || gh.ClientSecret == "" {
		fail(fmt.Errorf("set GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET (the GitHub OAuth app)"))
	}
	h, err := newHandler(*issuer, gh, srcs, *state, log)
	if err != nil {
		fail(err)
	}
	for _, ws := range wss {
		go ws.syncLoop(context.Background(), 15*time.Second)
	}
	log.Info("connector listening", "addr", *addr, "issuer", *issuer, "workspaces", len(wss))
	srv := &http.Server{Addr: *addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10}
	fail(srv.ListenAndServe())
}

// spec is one served workspace: its name in tools, its clone URL, its
// pinned person keys, and the variable holding its read-only token.
type spec struct {
	Name     string `json:"name"`
	Clone    string `json:"clone"`
	Roots    string `json:"roots"`
	TokenEnv string `json:"token_env"`
}

// workspace is the connector's clone and the policy read from it, reloaded
// after each sync, so adding or removing a person counts within one sync.
// freshness is a workspace's last sync: when one last succeeded and the
// error of the last one if it failed. A read through a workspace whose last
// sync failed says so and how old its data is, so an expired token or a
// host outage never reads as a quiet workspace. The error itself goes to
// the connector's log, never to the reader: git's stderr can name the
// remote, its address and the host's paths.
type freshness struct {
	fmu    sync.Mutex
	good   time.Time
	failed error
}

func (f *freshness) record(err error, now time.Time) {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	if err != nil {
		f.failed = err
		return
	}
	f.good, f.failed = now, nil
}

// staleness is the line a read starts with, or "" while the last sync worked.
func (f *freshness) staleness(now time.Time) string {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	if f.failed == nil {
		return ""
	}
	age := "never synced since the connector started"
	if !f.good.IsZero() {
		age = "data as of " + now.Sub(f.good).Round(time.Second).String() + " ago"
	}
	return "note: this workspace's sync is failing; " + age + "; whoever runs the connector has the error in its log."
}

type workspace struct {
	freshness
	label string
	sh    mcpserver.Shared // one fold for every person reading it
	repo  kernel.Repo
	roots []ed25519.PublicKey
	log   *slog.Logger

	mu  sync.RWMutex
	pol kernel.Auth
	doc kernel.PolicyDoc
}

func (w *workspace) reload() error {
	p, err := w.repo.LoadPolicy(w.roots)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.pol, w.doc = p, p.Doc
	w.mu.Unlock()
	return nil
}

func (w *workspace) syncLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		w.syncOnce()
	}
}

// syncOnce pushes this clone's pending events, fetches the workspace,
// reloads its policy and records how that went.
func (w *workspace) syncOnce() error {
	_, err := w.repo.Sync()
	if err == nil {
		err = w.reload()
	}
	w.record(err, time.Now())
	if err != nil {
		w.log.Warn("sync", "error", err)
	}
	return err
}

// publish pushes a write a person just made, so it reaches the workspace
// now and not at the next sync.
func (w *workspace) publish() error { return w.syncOnce() }

func (w *workspace) auth() (kernel.Auth, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.pol, nil
}

func (w *workspace) repository() kernel.Repo   { return w.repo }
func (w *workspace) name() string              { return w.label }
func (w *workspace) shared() *mcpserver.Shared { return &w.sh }

// who is a signed-in GitHub account: its login, its numeric id, and
// whether the login was pinned to that id before admission went by id
// (legacy), when a policy naming the login was how one got in.
type who struct {
	login  string
	uid    int64
	legacy bool
}

// member is the id a GitHub account has in the policy: the member whose
// aliases hold the account (kernel.GitHubAccount, recorded by invite).
// A login's name alone admits nobody, since GitHub lets a login pass to
// another account. Only a legacy sign-in is still matched by name.
func (w *workspace) member(id who) string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return memberOf(w.doc, id)
}

func memberOf(doc kernel.PolicyDoc, w who) string {
	if w.uid > 0 {
		if id := doc.ByAlias(kernel.GitHubAccount(w.uid)); id != "" && !strings.Contains(id, "@") {
			return id
		}
	}
	if !w.legacy {
		return ""
	}
	login := strings.ToLower(w.login)
	if _, ok := doc.People[login]; ok {
		return login
	}
	if _, ok := doc.Members[login]; ok {
		return login
	}
	if id := doc.ByAlias(login); id != "" && !strings.Contains(id, "@") {
		return id
	}
	return ""
}

// source is what the handler needs from a workspace; a test stands a
// fixture in for the connector's own clone.
type source interface {
	name() string
	shared() *mcpserver.Shared
	auth() (kernel.Auth, error)
	member(id who) string
	repository() kernel.Repo
	staleness(now time.Time) string
	publish() error
}

// unauthorized is the SDK's sentinel that RequireBearerToken answers with
// 401, which sends a client back through sign-in; any other error is a 500
// (verified at 01:15Z by reading go-sdk v1.8.0 auth/auth.go, verify()).
var unauthorized = auth.ErrInvalidToken

// chatPath is the address a person adds to a chat, workPath the one they
// give their cloud coding sessions (scope.go, workScope).
const (
	chatPath = "/mcp"
	workPath = "/work/mcp"
)

// newHandler is every route: the OAuth server's, the protected-resource
// metadata, and /mcp and /work/mcp behind the bearer check, where each
// signed-in login gets an MCP server of its own over the workspaces its sign-in chose.
func newHandler(issuer string, gh GitHub, srcs []source, stateDir string, log *slog.Logger) (http.Handler, error) {
	issuer = strings.TrimRight(issuer, "/")
	places := func(id who) []string {
		var in []string
		for _, s := range srcs {
			if s.member(id) != "" {
				in = append(in, s.name())
			}
		}
		return in
	}
	o, err := newOAuthServer(issuer, gh, places, stateDir)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	o.routes(mux)
	prm := func(path string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"resource":                 issuer + path,
				"authorization_servers":    []string{issuer},
				"bearer_methods_supported": []string{"header"},
			})
		}
	}
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", prm(chatPath))
	mux.HandleFunc("GET /.well-known/oauth-protected-resource"+chatPath, prm(chatPath))
	mux.HandleFunc("GET /.well-known/oauth-protected-resource"+workPath, prm(workPath))

	var mu sync.Mutex
	servers := map[string]*mcp.Server{}
	// One server per login and the workspaces its token may read: two chat
	// accounts signed in as one login with different choices get different
	// servers.
	serverFor := func(r *http.Request) *mcp.Server {
		ti := auth.TokenInfoFromContext(r.Context())
		key := ti.UserID + "\x00" + strings.Join(ti.Scopes, " ")
		mu.Lock()
		defer mu.Unlock()
		if s, ok := servers[key]; ok {
			return s
		}
		scope := strings.Join(ti.Scopes, " ")
		s, err := newRouter(o.pins.who(ti.UserID), srcs, workspacesIn(scope), forWork(scope), stateDir, log)
		if err != nil {
			log.Error("mcp server", "login", ti.UserID, "error", err)
			return nil
		}
		servers[key] = s
		return s
	}
	verify := func(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
		login, scope, exp, err := o.verify(ctx, token)
		if err != nil || !o.usable(login, scope) { // removed from every policy, or from before the choice of workspaces
			return nil, unauthorized
		}
		if forWork(scope) != (r.URL.Path == workPath) { // a token acts only at the address it was signed in for
			return nil, unauthorized
		}
		return &auth.TokenInfo{UserID: login, Scopes: strings.Fields(scope), Expiration: exp}, nil
	}
	// The SDK refuses a loopback listener a request whose Host is not
	// loopback (DNS-rebinding protection for servers on a person's own
	// machine). The connector listens on loopback behind Caddy, which
	// forwards only its public name, so every real request would be refused;
	// the bearer check above is what guards it.
	// Each address keeps its own sessions, so a session id from one opens
	// nothing at the other.
	for _, path := range []string{chatPath, workPath} {
		mcpHandler := mcp.NewStreamableHTTPHandler(serverFor, &mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute, DisableLocalhostProtection: true})
		mux.Handle(path, auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL: issuer + "/.well-known/oauth-protected-resource" + path,
		})(mcpHandler))
	}
	return mux, nil
}

func loadRoots(path string) ([]ed25519.PublicKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []ed25519.PublicKey
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		_, rest, ok := strings.Cut(line, " ")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		k, err := sshsig.ParseAuthorizedKey(rest)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, k)
	}
	return out, nil
}
