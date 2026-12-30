package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// router is one signed-in login's MCP server over every workspace it is in
// and its sign-in chose (allow). Each tool is the hosted menu's own, with an
// optional workspace argument; the call goes to a server for that workspace
// signing as connector@<the login's id there>, or cloud@<it> for a coding
// session's sign-in, with the key the connector
// keeps for that person (keys.go). Membership is read again on every call, never kept
// from sign-in, so someone removed from a workspace's policy loses it at
// once, and one in two workspaces under different ids reads each as itself.
type router struct {
	who   who
	srcs  []source
	allow map[string]bool // workspace names the token's scope names
	work  bool            // the sign-in is a coding session's: sign as cloud@<person>
	keys  string          // the state directory the person keys live in
	log   *slog.Logger

	mu    sync.Mutex
	inner map[string]*mcp.ClientSession // workspace and id -> its server
}

// place is a workspace the login is in now, and its id there.
type place struct {
	src source
	id  string
}

func (rt *router) places() []place {
	var out []place
	for _, s := range rt.srcs {
		if !rt.allow[s.name()] { // the sign-in did not choose it
			continue
		}
		if id := s.member(rt.who); id != "" {
			out = append(out, place{s, id})
		}
	}
	return out
}

func (rt *router) session(ctx context.Context, p place) (*mcp.ClientSession, error) {
	key := p.src.name() + "\x00" + p.id
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if cs, ok := rt.inner[key]; ok {
		return cs, nil
	}
	name := chatAgent
	if rt.work {
		name = workAgent
	}
	priv, err := personKey(rt.keys, p.src.name(), name, p.id)
	if err != nil {
		return nil, err
	}
	s, err := mcpserver.New(mcpserver.Config{Repo: p.src.repository(), Signer: kernel.Signer{Agent: name + "@" + p.id, Key: priv}, Hosted: !rt.work, Work: rt.work,
		Auth: p.src.auth, Log: rt.log, Shared: p.src.shared()})
	if err != nil {
		return nil, err
	}
	ct, st := mcp.NewInMemoryTransports()
	if _, err := s.MCP().Connect(context.Background(), st, nil); err != nil {
		return nil, err
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "connector"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		return nil, err
	}
	rt.log.Info("mcp server", "person", p.id, "workspace", p.src.name())
	rt.inner[key] = cs
	return cs, nil
}

// writes are the hosted menu's tools that sign an event; taskWrites are what
// the work menu adds to them.
var writes = map[string]bool{"tafereel_comment": true, "tafereel_question": true, "tafereel_file": true}
var taskWrites = map[string]bool{"tafereel_next": true, "tafereel_claim": true, "tafereel_renew": true, "tafereel_patch": true, "tafereel_evidence": true, "tafereel_release": true}

func names(ps []place) string {
	var n []string
	for _, p := range ps {
		n = append(n, p.src.name())
	}
	return strings.Join(n, ", ")
}

func refusal(format string, a ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, a...)}}}
}

// newRouter builds the login's server from the menu of the first workspace
// it is in: the same tools, each taking a workspace.
func newRouter(id who, srcs []source, allow map[string]bool, work bool, keys string, log *slog.Logger) (*mcp.Server, error) {
	rt := &router{who: id, srcs: srcs, allow: allow, work: work, keys: keys, log: log, inner: map[string]*mcp.ClientSession{}}
	ps := rt.places()
	if len(ps) == 0 {
		return nil, fmt.Errorf("%s is in no workspace", id.login)
	}
	first, err := rt.session(context.Background(), ps[0])
	if err != nil {
		return nil, err
	}
	tools, err := first.ListTools(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	how := "Every tool takes an optional workspace (" + names(ps) + "). With none, tafereel_pulse covers every workspace you are in, and the other tools need one named when you are in more than one."
	if len(ps) == 1 {
		how = "You are in one workspace, " + ps[0].src.name() + "; tools need no workspace."
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "tafereel"}, &mcp.ServerOptions{Instructions: first.InitializeResult().Instructions + "\n\n" + how,
		Capabilities: mcpserver.Capabilities()})
	srv.AddReceivingMiddleware(rt.logMethods)
	for _, t := range tools.Tools {
		var schema map[string]any
		b, _ := json.Marshal(t.InputSchema)
		if err := json.Unmarshal(b, &schema); err != nil || schema == nil {
			schema = map[string]any{"type": "object"}
		}
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		props["workspace"] = map[string]any{"type": "string", "description": "which workspace: " + names(ps)}
		schema["properties"] = props
		front := *t
		front.InputSchema, front.OutputSchema = schema, nil
		srv.AddTool(&front, rt.handler(t.Name))
	}
	// The pages tools link to (MCP Apps, such as the board tafereel_export
	// names) are static and alike in every workspace: serve the first's.
	if rs, err := first.ListResources(context.Background(), nil); err == nil {
		for _, r := range rs.Resources {
			srv.AddResource(r, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				cs, err := rt.session(ctx, ps[0])
				if err != nil {
					return nil, err
				}
				return cs.ReadResource(ctx, req.Params)
			})
		}
	}
	return srv, nil
}

func (rt *router) handler(tool string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := map[string]any{}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return refusal("arguments are not a JSON object: %v", err), nil
			}
		}
		want, _ := args["workspace"].(string)
		delete(args, "workspace")
		ps := rt.places()
		switch {
		case len(ps) == 0:
			return refusal("you are in no workspace here any more"), nil
		case want != "":
			for _, p := range ps {
				if p.src.name() == want {
					return rt.call(ctx, p, tool, args)
				}
			}
			return refusal("you are not in a workspace named %q; yours: %s", want, names(ps)), nil
		case len(ps) == 1:
			return rt.call(ctx, ps[0], tool, args)
		case tool == "tafereel_pulse":
			var b strings.Builder
			for _, p := range ps {
				res, err := rt.call(ctx, p, tool, args)
				fmt.Fprintf(&b, "== %s\n", p.src.name())
				if err != nil {
					fmt.Fprintf(&b, "unavailable: %v\n", err)
					continue
				}
				for _, c := range res.Content {
					if tc, ok := c.(*mcp.TextContent); ok {
						b.WriteString(tc.Text + "\n")
					}
				}
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, nil
		default:
			return refusal("name a workspace: %s", names(ps)), nil
		}
	}
}

func (rt *router) call(ctx context.Context, p place, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	cs, err := rt.session(ctx, p)
	if err != nil {
		return nil, err
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return nil, err
	}
	if (writes[tool] || taskWrites[tool]) && !res.IsError {
		if err := p.src.publish(); err != nil { // the cause is in the log, never in a chat
			res.Content = append(res.Content, &mcp.TextContent{Text: "note: written, but not yet pushed to the workspace; the connector tries again within a minute."})
		}
	}
	if note := p.src.staleness(time.Now()); note != "" {
		res.Content = append([]mcp.Content{&mcp.TextContent{Text: note}}, res.Content...)
	}
	return res, nil
}

// logMethods records each MCP method a chat sends, and at initialize the
// extensions it says it supports, so whether a host asked for a page can be
// read from the log. Names only; no arguments or results.
func (rt *router) logMethods(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		attrs := []any{"login", rt.who.login, "method", method}
		if p, ok := req.GetParams().(*mcp.InitializeParams); ok && p.Capabilities != nil {
			var ext []string
			for k := range p.Capabilities.Extensions {
				ext = append(ext, k)
			}
			sort.Strings(ext)
			client := ""
			if p.ClientInfo != nil {
				client = p.ClientInfo.Name
			}
			attrs = append(attrs, "client", client, "extensions", strings.Join(ext, ","))
		}
		if p, ok := req.GetParams().(*mcp.ReadResourceParams); ok {
			attrs = append(attrs, "uri", p.URI)
		}
		rt.log.Info("mcp", attrs...)
		return next(ctx, method, req)
	}
}
