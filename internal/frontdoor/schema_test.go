package frontdoor

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/core"
)

type schemaUpstream struct {
	tools []*mcp.Tool
}

func (u *schemaUpstream) Namespace() string  { return "bad" }
func (u *schemaUpstream) Tools() []*mcp.Tool { return u.tools }
func (u *schemaUpstream) Close() error       { return nil }
func (u *schemaUpstream) Call(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{}, nil
}

// Resolve is the front door's shield: a backend may list a schema go-sdk's
// AddTool refuses, and building the governed surface still must not panic.
func TestNewBareDoesNotPanicOnUnregistrableSchemas(t *testing.T) {
	up := &schemaUpstream{tools: []*mcp.Tool{
		{Name: "ok", InputSchema: map[string]any{"type": "object"}},
		{Name: "noschema"},
		{Name: "wrongtype", InputSchema: map[string]any{"type": "array"}},
	}}
	res, err := core.Resolve([]core.Upstream{up}, map[string]bool{
		"bad__ok": true, "bad__noschema": true, "bad__wrongtype": true,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewBare panicked on a resolved surface: %v", r)
		}
	}()
	_ = NewBare(res, nil, nil)
}
