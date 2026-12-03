// Command tokencount counts the tokens in each file `go run ./bench render`
// wrote, with Anthropic's count_tokens endpoint, and writes tokens.json next
// to them. It is its own module so tafereel's module takes no Anthropic dependency.
//
//	go run . -dir DIR [-model claude-opus-5-5]
//
// Counts are cached in DIR/tokens-cache.json keyed by sha256(model, text), so
// a rerun over unchanged renderings makes no request. Each file is counted as
// the text of one user message, less the count for a one-character message,
// so the framing of the request is not charged to the verb. A tool list
// (mcp-tools-*.json, each tool's name, description and input_schema) is
// counted as the request's tools param instead, less the count with none,
// so it includes the tool-use preamble the API adds whenever tools are given.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

func main() {
	dir := flag.String("dir", "", "directory bench render wrote")
	model := flag.String("model", "claude-opus-5-5", "model whose tokenizer counts")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "tokencount needs -dir")
		os.Exit(2)
	}
	var manifest struct {
		Files []struct {
			File  string `json:"file"`
			Bytes int    `json:"bytes"`
		} `json:"files"`
	}
	raw, err := os.ReadFile(filepath.Join(*dir, "manifest.json"))
	must(err)
	must(json.Unmarshal(raw, &manifest))

	cachePath := filepath.Join(*dir, "tokens-cache.json")
	cache := map[string]int64{}
	if b, err := os.ReadFile(cachePath); err == nil {
		must(json.Unmarshal(b, &cache))
	} else if !errors.Is(err, os.ErrNotExist) {
		must(err)
	}
	client := anthropic.NewClient()
	ctx := context.Background()
	// count counts text as one user message, with tools, a JSON tool list,
	// as the request's tools param when it is not "".
	count := func(text, tools string) int64 {
		h := sha256.Sum256([]byte(*model + "\x00" + text + "\x00" + tools))
		key := hex.EncodeToString(h[:])
		if n, ok := cache[key]; ok {
			return n
		}
		p := anthropic.MessageCountTokensParams{
			Model:    *model,
			Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(text))},
		}
		if tools != "" {
			p.Tools = toolParams(tools)
		}
		res, err := client.Messages.CountTokens(ctx, p)
		must(err)
		cache[key] = res.InputTokens
		return res.InputTokens
	}

	base := count(".", "") - 1
	type row struct {
		File   string `json:"file"`
		Bytes  int    `json:"bytes"`
		Tokens int64  `json:"tokens"`
	}
	var rows []row
	for _, f := range manifest.Files {
		var n int64
		if f.Bytes > 0 { // an empty result is no content at all, so no tokens
			b, err := os.ReadFile(filepath.Join(*dir, f.File))
			must(err)
			if strings.HasPrefix(f.File, "mcp-tools-") {
				n = count(".", string(b)) - count(".", "")
			} else {
				n = count(string(b), "") - base
			}
		}
		rows = append(rows, row{f.File, f.Bytes, n})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].File < rows[j].File })

	b, _ := json.MarshalIndent(cache, "", "  ")
	must(os.WriteFile(cachePath, b, 0o644))
	b, _ = json.MarshalIndent(map[string]any{"model": *model, "framing": base, "files": rows}, "", "  ")
	must(os.WriteFile(filepath.Join(*dir, "tokens.json"), append(b, '\n'), 0o644))
	fmt.Printf("%-24s %7s %7s %6s\n", "file", "bytes", "tokens", "B/tok")
	for _, r := range rows {
		ratio := "-"
		if r.Tokens > 0 {
			ratio = fmt.Sprintf("%.2f", float64(r.Bytes)/float64(r.Tokens))
		}
		fmt.Printf("%-24s %7d %7d %6s\n", r.File, r.Bytes, r.Tokens, ratio)
	}
}

// toolParams turns a tool list as bench render writes it into the tools
// param, each input schema passed through whole.
func toolParams(raw string) []anthropic.MessageCountTokensToolUnionParam {
	var tools []struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"input_schema"`
	}
	must(json.Unmarshal([]byte(raw), &tools))
	out := make([]anthropic.MessageCountTokensToolUnionParam, 0, len(tools))
	for _, t := range tools {
		schema := anthropic.ToolInputSchemaParam{Properties: t.InputSchema["properties"], ExtraFields: map[string]any{}}
		for k, v := range t.InputSchema {
			switch k {
			case "type", "properties":
			case "required":
				for _, r := range v.([]any) {
					schema.Required = append(schema.Required, r.(string))
				}
			default:
				schema.ExtraFields[k] = v
			}
		}
		u := anthropic.MessageCountTokensToolParamOfTool(schema, t.Name)
		u.OfTool.Description = anthropic.String(t.Description)
		out = append(out, u)
	}
	return out
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
