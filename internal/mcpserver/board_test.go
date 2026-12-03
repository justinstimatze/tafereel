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
	listed := false
	for _, r := range rs.Resources {
		listed = listed || (r.URI == "ui://tafereel/board" && r.MIMEType == "text/html;profile=mcp-app")
	}
	if !listed {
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
	for _, want := range []string{"<!DOCTYPE html>", `"ui/initialize"`, `"ui/notifications/initialized"`, `"ui/notifications/tool-result"`, "decisions", "done_at"} {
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
}
