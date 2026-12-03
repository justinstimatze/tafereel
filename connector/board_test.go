package main

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A signed-in chat sees the board page tafereel_export links to and can
// read it, so claude.ai renders the same MCP App a local host does.
func TestTheConnectorServesTheBoardPage(t *testing.T) {
	c := start(t, newFixture(t))
	_, tok := c.signIn(t, "Bo-GH", false)
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ext := cs.InitializeResult().Capabilities.Extensions; ext["io.modelcontextprotocol/ui"] == nil {
		t.Errorf("through the connector, the server does not declare the MCP Apps extension: %v", ext)
	}
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var uri string
	for _, tl := range list.Tools {
		if tl.Name == "tafereel_export" {
			ui, _ := tl.Meta["ui"].(map[string]any)
			uri, _ = ui["resourceUri"].(string)
		}
	}
	if uri == "" {
		t.Fatal("through the connector, tafereel_export names no page")
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "tafereel_export", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("export through the connector: %v %+v", err, res)
	}
	if rui, _ := res.Meta["ui"].(map[string]any); rui["resourceUri"] != uri {
		t.Errorf("through the connector, the export result does not name its page: %v", res.Meta)
	}
	page, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil || len(page.Contents) != 1 || page.Contents[0].MIMEType != "text/html;profile=mcp-app" || !strings.Contains(page.Contents[0].Text, "ui/initialize") {
		t.Fatalf("the board through the connector: %v %+v", err, page)
	}
}
