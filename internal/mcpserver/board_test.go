package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The board is listed and read back as an MCP App: the profile MIME type
// hosts look for, a page that does the ui/initialize handshake and renders
// the tool result it is handed, and never parses agent text as HTML.
func TestTheBoardPageIsServedAsAnMCPApp(t *testing.T) {
	cs, _ := connect(t, newFixture(t, "a"))
	ctx := context.Background()
	rs, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	for _, r := range rs.Resources {
		if strings.HasPrefix(r.URI, "ui://tafereel/board") && r.MIMEType == "text/html;profile=mcp-app" {
			listed++
		}
	}
	if listed != 2 { // the page under its hashed URI, and the plain alias hosts may have cached
		t.Fatalf("the board is not listed as an MCP App resource: %+v", rs.Resources)
	}
	if ext := cs.InitializeResult().Capabilities.Extensions; ext["io.modelcontextprotocol/ui"] == nil {
		t.Errorf("the server does not declare the MCP Apps extension: %v", ext)
	}
	got, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ui://tafereel/board"})
	if err != nil || len(got.Contents) != 1 {
		t.Fatalf("reading the board: %v %+v", err, got)
	}
	c := got.Contents[0]
	if c.MIMEType != "text/html;profile=mcp-app" {
		t.Errorf("the board is served as %q", c.MIMEType)
	}
	ui, _ := c.Meta["ui"].(map[string]any)
	if _, ok := ui["csp"]; !ok {
		t.Errorf("the page carries no _meta.ui.csp: %v", c.Meta)
	}
	// appInfo is required by the hosts' schema; without it ui/initialize is
	// refused. initialized goes out whatever the reply, and on a timer.
	for _, want := range []string{"<!DOCTYPE html>", `"ui/initialize"`, "appInfo:", "initialized(); }, initialized)", "setTimeout(initialized", `"ui/notifications/tool-result"`, "decisions", "done_at", "o.update.health", `"Objectives"`} {
		if !strings.Contains(c.Text, want) {
			t.Errorf("the board page lacks %s", want)
		}
	}
	if strings.Contains(c.Text, "innerHTML") || strings.Contains(c.Text, "insertAdjacentHTML") {
		t.Error("the board parses text as HTML; task text is written by agents")
	}
}

// tafereel_export names the board in _meta.ui.resourceUri, and that URI
// is one the server serves, so a host renders the page beside the result.
func TestExportNamesTheBoardPage(t *testing.T) {
	cs, _ := connect(t, newFixture(t, "a"))
	ctx := context.Background()
	ts, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var uri string
	for _, tool := range ts.Tools {
		if tool.Name == "tafereel_export" {
			ui, _ := tool.Meta["ui"].(map[string]any)
			uri, _ = ui["resourceUri"].(string)
		}
	}
	if uri == "" {
		t.Fatal("tafereel_export names no page in _meta.ui.resourceUri")
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri}); err != nil {
		t.Fatalf("the page tafereel_export names, %s, is not served: %v", uri, err)
	}
	if uri == "ui://tafereel/board" {
		t.Error("the page's URI carries no content hash, so a host serves a stale copy after a change")
	}
	res := call(t, cs, "tafereel_export", map[string]any{})
	rui, _ := res.Meta["ui"].(map[string]any)
	if rui["resourceUri"] != uri || res.Meta["ui/resourceUri"] != uri {
		t.Errorf("the export result does not name its page: %v", res.Meta)
	}
}

// A host that cached a tool list naming the page under an earlier hash
// still reads the page there: changing the page never strands it.
func TestTheBoardIsServedUnderAnEarlierHash(t *testing.T) {
	cs, _ := connect(t, newFixture(t, "a"))
	got, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "ui://tafereel/board-2baa67eb26bc.html"})
	if err != nil || len(got.Contents) != 1 || got.Contents[0].Text != boardHTML || got.Contents[0].MIMEType != boardMIME {
		t.Fatalf("the board under an earlier hash: %v %+v", err, got)
	}
	if _, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "ui://tafereel/other.html"}); err == nil {
		t.Fatal("an unknown page was served")
	}
}
