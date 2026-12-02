package mcpserver

import (
	"context"
	"slices"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A session connects and lists its tools while the server's first fold is
// still running, as it is for seconds after a rebuild that changes the
// fold, so the client's connect timeout never meets it. Once the fold
// lands, the narrow menu of a lease the agent already held replaces the
// full one, with a list-changed notice.
func TestASessionConnectsBeforeTheFirstFoldFinishes(t *testing.T) {
	f := newFixture(t, "t1")
	if _, err := f.repo.Claim(f.worker, "t1", 300, 101, f.keys); err != nil {
		t.Fatal(err)
	}
	folding := make(chan struct{})
	srv, err := New(Config{Repo: f.repo, Signer: f.worker, Now: func() int64 { return 200 },
		Auth: func() (kernel.Auth, error) { <-folding; return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	changed := &atomic.Int32{}
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed.Add(1) },
	})
	connectCtx, connectCancel := context.WithTimeout(ctx, 2*time.Second)
	defer connectCancel()
	cs, err := c.Connect(connectCtx, ct, nil)
	if err != nil {
		t.Fatalf("connect waited on the first fold: %v", err)
	}
	defer cs.Close()
	if got := tools(t, cs); !slices.Contains(got, "tafereel_next") {
		t.Fatalf("before the fold, menu = %v, want the full one", got)
	}
	close(folding)
	// The menu changes a tool at a time, one notice each, and a notice can
	// arrive after the menu settles: wait for both.
	want := slices.Clone(narrow)
	sort.Strings(want)
	var got []string
	for got = tools(t, cs); (!slices.Equal(got, want) || changed.Load() == 0) && ctx.Err() == nil; got = tools(t, cs) {
		time.Sleep(5 * time.Millisecond)
	}
	if !slices.Equal(got, want) || changed.Load() == 0 {
		t.Fatalf("after the fold, menu = %v (%d notices), want the lease's narrow one %v", got, changed.Load(), want)
	}
}
