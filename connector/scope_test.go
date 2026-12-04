package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-oauth2/oauth2/v4/models"
	"github.com/go-oauth2/oauth2/v4/store"
)

// The consent page lists the workspaces the login is in, and a sign-in
// that ticks one reads only that one: the pulse leaves out the other's
// question, and naming the other is refused as a workspace it is not in.
func TestASignInReadsOnlyTheWorkspacesItsPersonTicked(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	client := c.register(t, "https://chat.example/cb")
	page := c.toConsent(t, client, "Bo-GH")
	body, _ := io.ReadAll(page.Body)
	for _, ws := range []string{"ws", "other"} {
		if !strings.Contains(string(body), `name="ws" value="`+ws+`">`) {
			t.Fatalf("the consent page does not offer workspace %s unticked:\n%s", ws, body)
		}
	}
	if strings.Contains(string(body), "checked") || !strings.Contains(string(body), `value="all">Allow all`) {
		t.Fatalf("the consent page ticks a workspace for the person, or offers no Allow all:\n%s", body)
	}

	_, tok := c.signInChoosing(t, "Bo-GH", false, []string{"ws"})
	cs, err := c.session(t, tok.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	pulse := first(run(t, cs, "tafereel_pulse", map[string]any{}))
	if !strings.Contains(pulse, "which region is bo's cache in?") || strings.Contains(pulse, "which bucket holds bob's logs?") {
		t.Fatalf("a sign-in that ticked only ws pulses:\n%s", pulse)
	}
	if got, refused := run(t, cs, "tafereel_brief", map[string]any{"task": "t1", "workspace": "other"}); !refused {
		t.Fatalf("a sign-in that did not tick other read it: %q", got)
	}
}

// A chat cannot ask for more than the person ticks: a scope the chat put on
// its authorize request is replaced by the person's choice.
func TestTheChatsOwnScopeGivesWayToWhatThePersonTicked(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	client := c.register(t, "https://chat.example/cb")
	page := c.toConsentWith(t, client, "Bo-GH", url.Values{"scope": {"workspace:ws workspace:other"}})
	cb := c.answerWith(t, page, "yes", cookieOf(page), []string{"ws"})
	back, _ := url.Parse(cb.Header.Get("Location"))
	res, err := c.c.PostForm(c.url+"/token", url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")},
		"redirect_uri": {"https://chat.example/cb"}, "client_id": {client}, "code_verifier": {strings.Repeat("v", 50)}})
	if err != nil {
		t.Fatal(err)
	}
	var tok tokens
	json.NewDecoder(res.Body).Decode(&tok)
	cs, err := c.session(t, tok.AccessToken)
	if err != nil {
		t.Fatalf("session: %v (%+v)", err, tok)
	}
	if pulse := first(run(t, cs, "tafereel_pulse", map[string]any{})); strings.Contains(pulse, "which bucket holds bob's logs?") {
		t.Fatalf("the chat's own scope reached a workspace the person did not tick:\n%s", pulse)
	}
}

// What the form says is checked against the policies: a workspace the login
// is not in is dropped, and Allow with none left shows the page again,
// still usable, and grants nothing.
func TestATickedWorkspaceTheLoginIsNotInIsDroppedAndNoneShowsThePageAgain(t *testing.T) {
	c := start(t, newFixture(t))
	client := c.register(t, "https://chat.example/cb")
	page := c.toConsent(t, client, "Bo-GH")
	cookie := cookieOf(page)
	res := c.answerWith(t, page, "yes", cookie, []string{"someone-elses"})
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("a sign-in ticking only a workspace the login is not in: %s %s", res.Status, body)
	}
	if res = c.answerWith(t, res, "yes", cookie, []string{"ws"}); res.StatusCode != http.StatusFound {
		t.Fatalf("the page shown again could not be answered: %s", res.Status)
	}
}

// Allow all gives the chat every workspace the login is in, with one click.
func TestAllowAllReadsEveryWorkspaceTheLoginIsIn(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	_, tok := c.signIn(t, "Bo-GH", false) // answers with Allow all
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	if pulse := first(run(t, cs, "tafereel_pulse", map[string]any{})); !strings.Contains(pulse, "which bucket holds bob's logs?") {
		t.Fatalf("Allow all left out a workspace the login is in:\n%s", pulse)
	}
}

// A refresh keeps the workspaces the sign-in chose and cannot add one: the
// person chose them, and go-oauth2 would otherwise take the scope a
// refresh names.
func TestARefreshCannotWidenTheWorkspacesASignInChose(t *testing.T) {
	a, b := twoWorkspaces(t)
	c := start(t, a, b)
	_, tok := c.signInChoosing(t, "Bo-GH", false, []string{"ws"})
	res, err := c.c.PostForm(c.url+"/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken},
		"client_id": {tok.client}, "scope": {"workspace:ws workspace:other"}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode == http.StatusOK {
		t.Fatalf("a refresh widened its workspaces: %s", body)
	}
	again := c.refresh(t, tok.client, tok.RefreshToken)
	if again.AccessToken == "" {
		t.Fatalf("a plain refresh after a refused widening: %+v", again)
	}
	cs, err := c.session(t, again.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if pulse := first(run(t, cs, "tafereel_pulse", map[string]any{})); strings.Contains(pulse, "which bucket holds bob's logs?") {
		t.Fatalf("a refreshed token reads a workspace its sign-in did not choose:\n%s", pulse)
	}
}

// A token from before the choice names no workspace; it is refused, so it
// cannot read a workspace added to the connector after it was issued, and
// so is its refresh.
func TestATokenThatChoseNoWorkspaceIsRefusedAndCannotRefresh(t *testing.T) {
	dir := t.TempDir()
	ts, err := store.NewFileTokenStore(filepath.Join(dir, "tokens.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.Create(context.Background(), &models.Token{ClientID: "old-chat", UserID: "Bo-GH", Access: "old-token",
		AccessCreateAt: time.Now(), AccessExpiresIn: time.Hour,
		Refresh: "old-refresh", RefreshCreateAt: time.Now(), RefreshExpiresIn: 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	clients, _ := json.Marshal(map[string]*models.Client{"old-chat": {ID: "old-chat", Domain: "https://claude.ai/api/mcp/auth_callback", Public: true}})
	if err := os.WriteFile(filepath.Join(dir, "clients.json"), clients, 0o600); err != nil {
		t.Fatal(err)
	}
	if c, ok := ts.(interface{ Close() error }); ok {
		c.Close()
	}
	// Bo-GH signed in here before, so the login is pinned to its account and
	// admitted: only the missing choice can refuse the token.
	pins, _ := json.Marshal(map[string]int64{"Bo-GH": ghid("Bo-GH")})
	for _, f := range []string{"pins.json", "pins.json-legacy"} {
		body := pins
		if f == "pins.json-legacy" {
			body = []byte("{}")
		}
		if err := os.WriteFile(filepath.Join(dir, f), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := startIn(t, dir, newFixture(t))
	req, _ := http.NewRequest("POST", c.url+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer old-token")
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a token that chose no workspace answered %s", res.Status)
	}
	// Its refresh fails with invalid_grant, which sends the chat back through
	// sign-in; a refresh that succeeded would mint another refused token, and
	// the chat would loop on it until the connector was removed by hand.
	res, err = c.c.PostForm(c.url+"/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"old-refresh"}, "client_id": {"old-chat"}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"invalid_grant"`) {
		t.Fatalf("the refresh of a token that chose no workspace answered %s %s", res.Status, body)
	}
}
