package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nlink-jp/mcp"
)

// Tool is one tool the server lists.
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema json.RawMessage
	Raw         json.RawMessage // the definition exactly as the server sent it
}

// ToolList is the result of ListTools. TTLMillis is the first page's ttlMs
// (a negative one reads as 0); HasTTL says whether the server sent one.
type ToolList struct {
	Tools     []Tool
	TTLMillis int64
	HasTTL    bool
}

// ToolResult is the result of a tools/call. Content blocks are returned
// uninterpreted.
type ToolResult struct {
	Content           []json.RawMessage
	StructuredContent json.RawMessage
	IsError           bool
}

// params builds a request's params for the era in use: in modern, _meta holds
// the protocol keys and the extra keys; in legacy, only the extra keys (and no
// _meta when there are none).
func (c *Client) params(base map[string]any, extra map[string]any) (map[string]any, error) {
	for k := range extra {
		if strings.HasPrefix(k, "io.modelcontextprotocol/") {
			return nil, fmt.Errorf("mcp: _meta key %q is reserved for the protocol", k)
		}
	}
	p := map[string]any{}
	for k, v := range base {
		p[k] = v
	}
	c.mu.Lock()
	era, version := c.era, c.version
	c.mu.Unlock()
	if era == mcp.EraModern {
		p["_meta"] = c.modernMeta(version, extra)
	} else if len(extra) > 0 {
		p["_meta"] = extra
	}
	return p, nil
}

// checkResultType accepts a result whose resultType is absent (an earlier
// revision) or "complete" (spec Messages §ResultType).
func checkResultType(res json.RawMessage) error {
	var r struct {
		ResultType *string `json:"resultType"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return fmt.Errorf("mcp: malformed result: %w", err)
	}
	if r.ResultType != nil && *r.ResultType != "complete" {
		return fmt.Errorf("%w: %q", ErrUnknownResultType, clip(*r.ResultType))
	}
	return nil
}

// ListTools lists the server's tools, following nextCursor within the bounds
// of MaxToolPages and MaxTools (design §4.3).
func (c *Client) ListTools(ctx context.Context) (*ToolList, error) {
	out := &ToolList{}
	cursor := ""
	seen := map[string]bool{}
	for page := 0; ; page++ {
		if page >= c.opts.MaxToolPages {
			return nil, fmt.Errorf("mcp: tools/list ran past %d pages", c.opts.MaxToolPages)
		}
		if seen[cursor] {
			return nil, fmt.Errorf("mcp: tools/list repeated cursor %q", clip(cursor))
		}
		seen[cursor] = true
		base := map[string]any{}
		if cursor != "" {
			base["cursor"] = cursor
		}
		p, err := c.params(base, nil)
		if err != nil {
			return nil, err
		}
		res, err := c.call(ctx, "tools/list", p, true)
		if err != nil {
			return nil, fmt.Errorf("mcp: tools/list: %w", err)
		}
		if err := checkResultType(res); err != nil {
			return nil, err
		}
		var r struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor string            `json:"nextCursor"`
			TTLMs      *int64            `json:"ttlMs"`
		}
		if err := json.Unmarshal(res, &r); err != nil {
			return nil, fmt.Errorf("mcp: tools/list result: %w", err)
		}
		if page == 0 && r.TTLMs != nil {
			out.HasTTL = true
			if *r.TTLMs > 0 {
				out.TTLMillis = *r.TTLMs
			}
		}
		for _, raw := range r.Tools {
			var t struct {
				Name        string          `json:"name"`
				Title       string          `json:"title"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			}
			if err := json.Unmarshal(raw, &t); err != nil {
				return nil, fmt.Errorf("mcp: tools/list: a tool definition: %w", err)
			}
			out.Tools = append(out.Tools, Tool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.InputSchema, Raw: raw})
		}
		if len(out.Tools) > c.opts.MaxTools {
			return nil, fmt.Errorf("mcp: tools/list returned more than %d tools", c.opts.MaxTools)
		}
		if r.NextCursor == "" {
			return out, nil
		}
		cursor = r.NextCursor
	}
}

// CallTool calls one tool. args nil sends {}; a json.RawMessage is sent as it
// is. meta adds _meta keys (e.g. jp.nlink/work_dir); a key under
// io.modelcontextprotocol/ is refused. errors.Is(err, ErrNotSent) tells a call
// that never reached the server (design §4.3).
func (c *Client) CallTool(ctx context.Context, name string, args any, meta map[string]any) (*ToolResult, error) {
	var a any = args
	if args == nil {
		a = map[string]any{}
	}
	p, err := c.params(map[string]any{"name": name, "arguments": a}, meta)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	res, err := c.call(ctx, "tools/call", p, true)
	if err != nil {
		return nil, err
	}
	if err := checkResultType(res); err != nil {
		return nil, err
	}
	var r struct {
		Content           []json.RawMessage `json:"content"`
		StructuredContent json.RawMessage   `json:"structuredContent"`
		IsError           bool              `json:"isError"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("mcp: tools/call result: %w", err)
	}
	return &ToolResult{Content: r.Content, StructuredContent: r.StructuredContent, IsError: r.IsError}, nil
}
