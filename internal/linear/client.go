// Package linear imports a Linear workspace into tafereel (DESIGN.md, "Linear:
// import, export, optional sync"). Projects become objectives, issues become
// tasks, and comments and a completed state become evidence, never state.
// Only Push (push.go) writes to Linear. Writes to tafereel go through internal/gate,
// so an import is refused exactly where any agent's write would be.
//
// Every Linear detail used here was checked against Linear's developer docs
// and its published schema (packages/sdk/src/schema.graphql in linear/linear):
// a personal API key goes bare in Authorization; lists page Relay-style with
// first/after and pageInfo { hasNextPage endCursor }, 50 by default;
// stateHistory(last: 1) is the span of an issue's current state, its
// startedAt when the issue entered it; issues
// take orderBy: updatedAt and filter { team { key { eq } }, updatedAt { gte } };
// archived records are left out unless includeArchived is set; an API key may
// make 2,500 requests and spend 3,000,000 complexity points an hour, one query
// at most 10,000 points; a rate-limited call answers with the error code
// RATELIMITED and a Retry-After header.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultURL is Linear's GraphQL endpoint.
const DefaultURL = "https://api.linear.app/graphql"

// ErrRateLimited is Linear refusing a call for the rate limit.
var ErrRateLimited = errors.New("linear: rate limited")

// Client calls Linear's GraphQL API. It sends only the queries in this
// package, and the mutations push.go and create.go make (state, delegate,
// release, description, comment, and creating an issue).
type Client struct {
	URL  string       // DefaultURL when empty
	Key  string       // a personal API key as is, or "Bearer <OAuth token>"
	HTTP *http.Client // a 30-second client when nil

	Requests  int    // calls made
	Remaining string // X-RateLimit-Requests-Remaining after the last call
	Through   string // after Issues: the time up to which every issue is sure to be in
}

func (c *Client) do(ctx context.Context, query string, vars map[string]any, out any) error {
	url, hc := c.URL, c.HTTP
	if url == "" {
		url = DefaultURL
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.Key)
	resp, err := hc.Do(req)
	c.Requests++
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	defer resp.Body.Close()
	c.Remaining = resp.Header.Get("X-RateLimit-Requests-Remaining")
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("linear: reading the response: %w", err)
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Code   string `json:"code"`
				Reason string `json:"userPresentableMessage"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(b, &env)
	limited := resp.StatusCode == http.StatusTooManyRequests
	var msgs []string
	for _, e := range env.Errors {
		limited = limited || e.Extensions.Code == "RATELIMITED"
		m := e.Message
		if r := e.Extensions.Reason; r != "" && r != m {
			m += ": " + r // Linear's own reason; the message alone may be generic
		}
		msgs = append(msgs, m)
	}
	switch {
	case limited:
		return fmt.Errorf("%w; retry after %s s", ErrRateLimited, resp.Header.Get("Retry-After"))
	case len(msgs) > 0:
		return fmt.Errorf("linear: %s", strings.Join(msgs, "; "))
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("linear: HTTP %d", resp.StatusCode)
	case len(env.Data) == 0:
		return errors.New("linear: a response with no data")
	}
	return json.Unmarshal(env.Data, out)
}
