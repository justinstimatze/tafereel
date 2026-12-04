package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
)

// The connector pushes a person's writes with a GitHub App installation
// token, minted from the app's key for the workspace's repo and refreshed
// before it expires (ghinstallation). The app is installed on each
// workspace repo it may write to, with contents read and write only, so a
// token reaches those repos and nothing else. Without an app, or on a repo
// it is not installed on, the workspace keeps its configured token, and a
// write there is kept in the connector's clone until a push succeeds.

// githubApp is the app's id and the path of its private key.
type githubApp struct {
	id      int64
	keyPath string
	api     string // GitHub's API; a test stands in a fake
}

// repoOf is owner/repo of a github.com clone URL, or "" for any other host.
func repoOf(clone string) string {
	rest, ok := strings.CutPrefix(clone, "https://github.com/")
	if !ok {
		return ""
	}
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
	if strings.Count(rest, "/") != 1 {
		return ""
	}
	return rest
}

// tokenSource is a source of installation tokens for clone's repo: the
// installation is looked up once, then each call returns a current token.
func (a githubApp) tokenSource(clone string) (func() (string, error), error) {
	repo := repoOf(clone)
	if repo == "" {
		return nil, fmt.Errorf("%s is not a github.com repository", clone)
	}
	apps, err := ghinstallation.NewAppsTransportKeyFromFile(http.DefaultTransport, a.id, a.keyPath)
	if err != nil {
		return nil, err
	}
	if a.api != "" {
		apps.BaseURL = a.api
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apps.BaseURL, "/")+"/repos/"+repo+"/installation", nil)
	res, err := (&http.Client{Transport: apps}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var inst struct {
		ID int64 `json:"id"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&inst) != nil || inst.ID == 0 {
		return nil, fmt.Errorf("the app is not installed on %s (%s)", repo, res.Status)
	}
	tr := ghinstallation.NewFromAppsTransport(apps, inst.ID)
	return func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return tr.Token(ctx)
	}, nil
}
