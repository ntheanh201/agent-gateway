package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// Proxy aggregates any number of upstream servers. It never keeps connections
// open: listTools/callTool create and close one client per server/operation.
type Proxy struct {
	Servers []ServerConfig
}

// NewProxy builds a proxy for the given servers.
func NewProxy(servers []ServerConfig) *Proxy { return &Proxy{Servers: servers} }

// ListTools fetches tools from every server in parallel, prefixes names with
// "<server>_" and descriptions with "[<server>] ", and flattens the results in
// server order. Like the original Promise.all implementation, any server
// failure fails the whole call.
func (p *Proxy) ListTools(ctx context.Context) ([]map[string]any, error) {
	results := make([][]map[string]any, len(p.Servers))
	errs := make([]error, len(p.Servers))

	var wg sync.WaitGroup
	for i, cfg := range p.Servers {
		wg.Add(1)
		go func(i int, cfg ServerConfig) {
			defer wg.Done()
			client := New(cfg)
			if err := client.Connect(ctx); err != nil {
				errs[i] = err
				return
			}
			defer func() { _ = client.Close(ctx) }()
			tools, err := client.ListTools(ctx)
			if err != nil {
				errs[i] = err
				return
			}
			results[i] = PrefixTools(cfg.Name, tools)
		}(i, cfg)
	}
	wg.Wait()

	all := []map[string]any{}
	for i := range p.Servers {
		if errs[i] != nil {
			return nil, errs[i]
		}
		all = append(all, results[i]...)
	}
	return all, nil
}

// CallTool splits a prefixed tool name at the first underscore and dispatches
// to the matching server.
func (p *Proxy) CallTool(ctx context.Context, toolName string, args any) (json.RawMessage, error) {
	parts := strings.SplitN(toolName, "_", 2)
	if len(parts) < 2 {
		return nil, fmt.Errorf("Invalid tool name format: %s", toolName)
	}
	serverName := parts[0]
	originalToolName := parts[1]

	var cfg *ServerConfig
	for i := range p.Servers {
		if p.Servers[i].Name == serverName {
			cfg = &p.Servers[i]
			break
		}
	}
	if cfg == nil {
		return nil, fmt.Errorf("Server not found: %s", serverName)
	}

	client := New(*cfg)
	if err := client.Connect(ctx); err != nil {
		return nil, err
	}
	defer func() { _ = client.Close(ctx) }()
	return client.CallTool(ctx, originalToolName, args)
}

// Close is a no-op; no persistent connections exist.
func (p *Proxy) Close(ctx context.Context) error { return nil }

// PrefixTools rewrites each tool's name and description using the server name
// exactly like MCPProxy.listTools. Extra tool fields (inputSchema, annotations,
// title, outputSchema, ...) are preserved verbatim.
func PrefixTools(serverName string, tools []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		cp := make(map[string]any, len(tool)+2)
		for k, v := range tool {
			cp[k] = v
		}
		upstreamName, _ := tool["name"].(string)
		cp["name"] = serverName + "_" + upstreamName

		desc, present := tool["description"]
		switch {
		case !present:
			// JS template interpolation of `undefined`.
			cp["description"] = "[" + serverName + "] undefined"
		case desc == nil:
			cp["description"] = "[" + serverName + "] null"
		default:
			cp["description"] = "[" + serverName + "] " + jsString(desc)
		}
		out = append(out, cp)
	}
	return out
}

func jsString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return "undefined"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return fmt.Sprintf("%v", x)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}
