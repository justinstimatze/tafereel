package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ModelTools is a tools/list result as the model receives it: each tool's
// name, description and input schema, in the shape of the Messages API's
// tools param. A host drops the rest (annotations, output schema, _meta)
// before the model sees the list, so only this costs tokens on every turn.
func ModelTools(tools []*mcp.Tool) ([]byte, error) {
	type tool struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema any    `json:"input_schema"`
	}
	out := make([]tool, 0, len(tools))
	for _, t := range tools {
		out = append(out, tool{t.Name, t.Description, t.InputSchema})
	}
	return json.Marshal(out)
}

// leanList shortens each input schema in a tools/list result to what a
// model needs to call the tool: no additionalProperties false, and a
// nullable type ["null", T] as T. Every tool pays for these on every turn
// of a host that loads the list whole. Calls are still validated against
// the full schema, so an unknown argument or a null is judged as before.
func leanList(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		lr, ok := res.(*mcp.ListToolsResult)
		if err != nil || !ok || method != "tools/list" {
			return res, err
		}
		out := *lr
		out.Tools = make([]*mcp.Tool, len(lr.Tools))
		for i, t := range lr.Tools {
			tt := *t // the server's own tool keeps its schema for validation
			var m map[string]any
			if b, err := json.Marshal(t.InputSchema); err == nil && json.Unmarshal(b, &m) == nil {
				tt.InputSchema = leanSchema(m)
			}
			out.Tools[i] = &tt
		}
		return &out, nil
	}
}

func leanSchema(m map[string]any) map[string]any {
	if v, ok := m["additionalProperties"].(bool); ok && !v {
		delete(m, "additionalProperties")
	}
	if ts, ok := m["type"].([]any); ok && len(ts) == 2 && ts[0] == "null" {
		m["type"] = ts[1]
	}
	if props, ok := m["properties"].(map[string]any); ok {
		for _, p := range props {
			if pm, ok := p.(map[string]any); ok {
				leanSchema(pm)
			}
		}
	}
	for _, k := range []string{"items", "additionalProperties"} {
		if sub, ok := m[k].(map[string]any); ok {
			leanSchema(sub)
		}
	}
	return m
}
