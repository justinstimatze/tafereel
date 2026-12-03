package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// metadataHost serves a client metadata document at /client.json over
// TLS, naming clientID (its own URL when ""), and points the connector's
// fetches at it.
func metadataHost(t *testing.T, clientID string) string {
	t.Helper()
	var self string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := clientID
		if id == "" {
			id = self
		}
		writeJSON(w, http.StatusOK, map[string]any{"client_id": id, "client_name": "chat",
			"redirect_uris": []string{"https://chat.example/cb"}, "token_endpoint_auth_method": "none"})
	}))
	t.Cleanup(ts.Close)
	self = ts.URL + "/client.json"
	was := cimdHTTP
	cimdHTTP = ts.Client()
	t.Cleanup(func() { cimdHTTP = was })
	return self
}

// authorize sends a chat's first authorize request for client and returns
// the response.
func (c *connector) authorize(t *testing.T, client string) *http.Response {
	t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {"https://chat.example/cb"}, "state": {"s"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	res, err := c.c.Get(c.url + "/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A chat that names itself by the URL of its client metadata document, as
// MCP 2026-07-28 prefers, signs in with no registration: the connector
// reads the document, and the code it hands back is redeemed for a token.
func TestAClientNamedByItsMetadataDocumentSignsInWithoutRegistering(t *testing.T) {
	c := start(t, newFixture(t))
	client := metadataHost(t, "")
	cb := c.toConsent(t, client, "Bo-GH")
	if cb.StatusCode != http.StatusOK {
		t.Fatalf("a client named by its metadata document did not reach consent: %s", cb.Status)
	}
	cb = c.answer(t, cb, "yes", cookieOf(cb))
	back, _ := url.Parse(cb.Header.Get("Location"))
	res, err := c.c.PostForm(c.url+"/token", url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")},
		"redirect_uri": {"https://chat.example/cb"}, "client_id": {client}, "code_verifier": {strings.Repeat("v", 50)}})
	if err != nil {
		t.Fatal(err)
	}
	var tok tokens
	json.NewDecoder(res.Body).Decode(&tok)
	if tok.AccessToken == "" {
		t.Fatalf("no token for a client named by its metadata document: %+v", tok)
	}
}

// A metadata document must name the URL it is served from, or anyone could
// serve a document claiming another client's id and redirects.
func TestAMetadataDocumentNamingAnotherClientIsRefused(t *testing.T) {
	c := start(t, newFixture(t))
	client := metadataHost(t, "https://claude.ai/oauth/client.json")
	res := c.authorize(t, client)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not its own URL") {
		t.Fatalf("a document naming another client: %s %s", res.Status, body)
	}
}

// The connector fetches a URL a stranger chose, so it never reaches an
// address that is not public: a metadata document on loopback (or any
// private network) is refused before a connection is made.
func TestAMetadataDocumentOnAPrivateAddressIsRefused(t *testing.T) {
	c := start(t, newFixture(t))
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the connector reached a document on a private address")
	}))
	defer ts.Close()
	res := c.authorize(t, ts.URL+"/client.json")
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not a public address") {
		t.Fatalf("a document on loopback: %s %s", res.Status, body)
	}
	for _, ip := range []string{"10.0.0.1:443", "192.168.1.1:443", "169.254.169.254:80", "100.64.0.1:443", "[::1]:443", "[fd00::1]:443", "0.0.0.0:443"} {
		if publicOnly("tcp", ip, nil) == nil {
			t.Errorf("%s passed as public", ip)
		}
	}
	if err := publicOnly("tcp", "140.82.112.3:443", nil); err != nil {
		t.Errorf("a public address was refused: %v", err)
	}
}

// Every authorization response names its issuer (RFC 9207), allowed or
// denied, and the metadata says it will.
func TestTheAuthorizationResponseNamesItsIssuer(t *testing.T) {
	c := start(t, newFixture(t))
	for _, allow := range []string{"yes", "no"} {
		client := c.register(t, "https://chat.example/cb")
		cb := c.toConsent(t, client, "Bo-GH")
		cb = c.answer(t, cb, allow, cookieOf(cb))
		back, _ := url.Parse(cb.Header.Get("Location"))
		if got := back.Query().Get("iss"); got != c.url {
			t.Errorf("allow=%s: the redirect to the chat names iss %q, want %q", allow, got, c.url)
		}
		if back.Query().Get("state") != "chat-state" {
			t.Errorf("allow=%s: the state was lost adding iss: %s", allow, back)
		}
	}
}

// A client finds everything from the URL it was given: /mcp refuses it
// with a pointer to the protected-resource document, which names /mcp as
// the resource and the issuer as its authorization server, whose metadata
// names every endpoint and the registrations it takes.
func TestTheDiscoveryDocumentsLeadFromTheMCPEndpointToSignIn(t *testing.T) {
	c := start(t, newFixture(t))
	res, err := c.c.Get(c.url + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	prmURL := c.url + "/.well-known/oauth-protected-resource/mcp"
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), `resource_metadata="`+prmURL+`"`) {
		t.Fatalf("/mcp without a token: %s %q", res.Status, res.Header.Get("WWW-Authenticate"))
	}
	get := func(u string) map[string]any {
		t.Helper()
		res, err := c.c.Get(u)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %v %v", u, err, res.Status)
		}
		var m map[string]any
		if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		return m
	}
	for _, u := range []string{prmURL, c.url + "/.well-known/oauth-protected-resource"} {
		prm := get(u)
		if prm["resource"] != c.url+"/mcp" {
			t.Errorf("%s names resource %v, want %s/mcp", u, prm["resource"], c.url)
		}
		if as, _ := prm["authorization_servers"].([]any); len(as) != 1 || as[0] != c.url {
			t.Errorf("%s names authorization servers %v", u, prm["authorization_servers"])
		}
	}
	as := get(c.url + "/.well-known/oauth-authorization-server")
	for k, want := range map[string]any{"issuer": c.url, "authorization_endpoint": c.url + "/authorize", "token_endpoint": c.url + "/token",
		"registration_endpoint": c.url + "/register", "client_id_metadata_document_supported": true,
		"authorization_response_iss_parameter_supported": true} {
		if as[k] != want {
			t.Errorf("authorization server metadata %s = %v, want %v", k, as[k], want)
		}
	}
}
