package mcpserver

import (
	"context"
	_ "embed"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The board is an MCP App (ext-apps 2026-01-26): one static page a host
// such as Claude Desktop or claude.ai renders beside a tafereel_export
// result, showing the decisions waiting on the reader, what shipped and the
// totals. The host hands the page the tool's result; the page fetches
// nothing. Hosts without MCP Apps ignore the link and show the text.

//go:embed board.html
var boardHTML string

const (
	boardURI  = "ui://tafereel/board"
	boardMIME = "text/html;profile=mcp-app"
)

// boardMeta links a tool to the board page.
var boardMeta = mcp.Meta{"ui": map[string]any{"resourceUri": boardURI}}

func (s *Server) addBoard() {
	s.srv.AddResource(&mcp.Resource{URI: boardURI, Name: "tafereel board", MIMEType: boardMIME,
		Description: "Decisions waiting on you and what shipped, from tafereel_export"},
		func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: boardURI, MIMEType: boardMIME, Text: boardHTML}}}, nil
		})
}
