package mcpserver

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The board is an MCP App (ext-apps 2026-01-26): one static page a host
// such as Claude Desktop or claude.ai renders beside a tafereel_export
// result, showing the decisions waiting on the reader, what shipped and the
// totals. The host hands the page the tool's result; the page fetches
// nothing. Hosts without MCP Apps ignore the link and show the text.

//go:embed board.html
var boardHTML string

// Hosts cache a page by its URI, so the URI carries a hash of the page and
// changes when it does; the plain URI stays served for hosts that cached a
// tool list naming it.
var boardURI = func() string {
	h := sha256.Sum256([]byte(boardHTML))
	return "ui://tafereel/board-" + hex.EncodeToString(h[:6]) + ".html"
}()

const (
	boardAlias = "ui://tafereel/board"
	boardMIME  = "text/html;profile=mcp-app"
)

// boardMeta links a tool, and each of its results, to the board page, in
// the nested form the spec gives and the flat one some hosts still read.
var boardMeta = mcp.Meta{"ui": map[string]any{"resourceUri": boardURI}, "ui/resourceUri": boardURI}

// pageMeta says the page needs no outside origin: it fetches nothing.
var pageMeta = mcp.Meta{"ui": map[string]any{"csp": map[string]any{"connectDomains": []string{}, "resourceDomains": []string{}}}}

// Capabilities are the server's declared defaults: logging, as go-sdk
// gives by default, and the MCP Apps extension, so a host that negotiates
// extensions both ways (SEP-1724) knows the server serves pages.
func Capabilities() *mcp.ServerCapabilities {
	c := &mcp.ServerCapabilities{Logging: &mcp.LoggingCapabilities{}}
	c.AddExtension("io.modelcontextprotocol/ui", map[string]any{"mimeTypes": []string{boardMIME}})
	return c
}

// boardTemplate matches every hashed board URI, the current one and every
// earlier one: a host that cached a tool list naming the page before it
// changed reads the current page there, not an unknown resource.
const boardTemplate = "ui://tafereel/board-{hash}.html"

func (s *Server) addBoard() {
	s.srv.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: boardTemplate, Name: "tafereel board", MIMEType: boardMIME, Meta: pageMeta,
		Description: "The board page at any earlier hashed URI"},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: boardMIME, Text: boardHTML, Meta: pageMeta}}}, nil
		})
	for _, uri := range []string{boardURI, boardAlias} {
		s.srv.AddResource(&mcp.Resource{URI: uri, Name: "tafereel board", MIMEType: boardMIME, Meta: pageMeta,
			Description: "Decisions waiting on you and what shipped, from tafereel_export"},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: boardMIME, Text: boardHTML, Meta: pageMeta}}}, nil
			})
	}
}
