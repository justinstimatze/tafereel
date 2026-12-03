package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/go-oauth2/oauth2/v4/models"
)

// A client may name itself by the https URL of a JSON document it hosts, a
// Client ID Metadata Document, which MCP 2026-07-28 prefers to dynamic
// registration. The connector fetches the document when such a client first
// asks to authorize, and again once its copy is a day old. The document
// must name that same URL as its client_id, and its redirect URIs are held
// to the rules a registration's are.
//
// The fetch reaches an address a stranger chose, so it is bounded: a short
// timeout, a size cap, no redirects, and public unicast addresses only,
// checked when the connection is made, so a name that resolves elsewhere
// after a check (DNS rebinding) is refused too.

const (
	cimdMax   = 64 << 10
	cimdWait  = 5 * time.Second
	cimdFresh = 24 * time.Hour
)

// cimdHTTP fetches metadata documents; a test points it at its own server.
var cimdHTTP = func() *http.Client {
	d := &net.Dialer{Timeout: cimdWait, Control: publicOnly}
	return &http.Client{
		Timeout:       cimdWait,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: cimdWait,
			ResponseHeaderTimeout: cimdWait, MaxResponseHeaderBytes: 16 << 10},
	}
}()

// publicOnly refuses a connection to any address that is not public
// unicast: loopback, private, link-local, shared (100.64/10), unspecified
// or multicast.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	shared := netip.MustParsePrefix("100.64.0.0/10")
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || shared.Contains(ip) {
		return fmt.Errorf("%s is not a public address", host)
	}
	return nil
}

// isMetadataURL says a client id is the URL of a metadata document: https,
// with a path, and no fragment or user part.
func isMetadataURL(id string) bool {
	u, err := url.Parse(id)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Path != "" && u.Path != "/" &&
		u.Fragment == "" && u.User == nil && u.String() == id
}

// resolveClient makes a client that names itself by its metadata document
// known to the store, fetching the document when the store lacks it or its
// copy is older than cimdFresh. Any other client id is left to the store.
func (o *oauthServer) resolveClient(ctx context.Context, id string) error {
	if !isMetadataURL(id) {
		return nil
	}
	o.mu.Lock()
	at, ok := o.fetched[id]
	o.mu.Unlock()
	if ok && time.Since(at) < cimdFresh {
		return nil
	}
	uris, err := fetchMetadata(ctx, id)
	if err != nil {
		return err
	}
	if err := o.clients.put(&models.Client{ID: id, Domain: strings.Join(uris, " "), Public: true}, time.Now()); err != nil {
		return err
	}
	o.mu.Lock()
	o.fetched[id] = time.Now()
	o.mu.Unlock()
	return nil
}

// fetchMetadata reads the metadata document at id and returns its redirect
// URIs, or why it is refused.
func fetchMetadata(ctx context.Context, id string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, cimdWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := cimdHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("client metadata document %s could not be fetched: %w", id, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("client metadata document %s answered %s", id, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, cimdMax+1))
	if err != nil {
		return nil, err
	}
	if len(body) > cimdMax {
		return nil, fmt.Errorf("client metadata document %s is over %d bytes", id, cimdMax)
	}
	var doc struct {
		ClientID     string   `json:"client_id"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("client metadata document %s is not JSON: %w", id, err)
	}
	if doc.ClientID != id {
		return nil, fmt.Errorf("client metadata document %s names client_id %q, not its own URL", id, doc.ClientID)
	}
	if doc.AuthMethod != "" && doc.AuthMethod != "none" {
		return nil, errors.New("only public clients sign in here: token_endpoint_auth_method must be none")
	}
	if err := checkRedirectURIs(doc.RedirectURIs); err != nil {
		return nil, err
	}
	return doc.RedirectURIs, nil
}

// issWriter names the issuer on the redirect an authorization response
// makes (RFC 9207), so a client that signs in to several authorization
// servers can tell which one answered.
type issWriter struct {
	http.ResponseWriter
	iss string
}

func (w issWriter) WriteHeader(code int) {
	if code == http.StatusFound || code == http.StatusSeeOther {
		if u, err := url.Parse(w.Header().Get("Location")); err == nil && u.Scheme != "" {
			q := u.Query()
			q.Set("iss", w.iss)
			u.RawQuery = q.Encode()
			w.Header().Set("Location", u.String())
		}
	}
	w.ResponseWriter.WriteHeader(code)
}
