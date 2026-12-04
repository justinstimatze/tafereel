package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A workspace on github.com pushes with a token minted for its own repo's
// installation of the app; a repo the app is not installed on gets none.
func TestAWorkspacePushesWithATokenMintedForItsRepoAlone(t *testing.T) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyPath := filepath.Join(t.TempDir(), "app.pem")
	os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600)
	minted := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/issues/installation":
			fmt.Fprint(w, `{"id":7}`)
		case "/app/installations/7/access_tokens":
			minted++
			fmt.Fprintf(w, `{"token":"inst-%d","expires_at":%q}`, minted, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		default:
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	app := githubApp{id: 42, keyPath: keyPath, api: api.URL}

	src, err := app.tokenSource("https://github.com/acme/issues.git")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if tok, err := src(); err != nil || tok != "inst-1" {
			t.Fatalf("token: %q %v; want inst-1, minted once and reused while current", tok, err)
		}
	}
	if _, err := app.tokenSource("https://github.com/acme/other"); err == nil {
		t.Fatal("a repo the app is not installed on got a token source")
	}
	if _, err := app.tokenSource("https://gitlab.com/acme/issues"); err == nil {
		t.Fatal("a repo off github.com got a token source")
	}
}
