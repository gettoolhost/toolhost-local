package app_test

// Live inventory: an upstream's tools/list_changed must reach the running
// gateway without a restart — new approved tools join the surface, schema
// drift drops tools whose approval was pinned to the old contract, and a
// changed description reaches clients through the same-name replacement.

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/app"
	"github.com/gettoolhost/toolhost-local/internal/config"
	"github.com/gettoolhost/toolhost-local/internal/core"
)

// mutableUpstream is a real MCP server whose inventory the test edits
// mid-session. Server.AddTool both replaces same-name tools and emits
// notifications/tools/list_changed — exactly what a live upstream does.
type mutableUpstream struct {
	server *mcp.Server
	http   *httptest.Server
}

func newMutableUpstream(t *testing.T) *mutableUpstream {
	t.Helper()
	u := &mutableUpstream{server: mcp.NewServer(&mcp.Implementation{Name: "mutable", Version: "0"}, nil)}
	u.http = httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return u.server }, nil))
	t.Cleanup(u.http.Close)
	return u
}

func (u *mutableUpstream) putTool(name, description string, schema map[string]any) {
	u.server.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: schema},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		})
}

func objectSchema(properties map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": properties}
}

func surfaceTools(ctx context.Context, session *mcp.ClientSession) (map[string]*mcp.Tool, error) {
	listed, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	out := make(map[string]*mcp.Tool, len(listed.Tools))
	for _, tool := range listed.Tools {
		out[tool.Name] = tool
	}
	return out, nil
}

func waitForSurface(ctx context.Context, session *mcp.ClientSession, want func(map[string]*mcp.Tool) bool, what string) error {
	deadline := time.Now().Add(8 * time.Second)
	var lastErr error
	var names []string
	for {
		tools, err := surfaceTools(ctx, session)
		if err != nil {
			lastErr = err
		} else {
			names = names[:0]
			for name := range tools {
				names = append(names, name)
			}
			sort.Strings(names)
			if want(tools) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return &surfaceWaitError{what: what, names: names}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

type surfaceWaitError struct {
	what  string
	names []string
}

func (e *surfaceWaitError) Error() string {
	return "timed out waiting for " + e.what + "; surface=" + jsonMust(e.names)
}

func jsonMust(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "<unmarshallable>"
	}
	return string(raw)
}

func TestLiveInventoryRefreshEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	up := newMutableUpstream(t)
	aSchemaV1 := objectSchema(map[string]any{"message": map[string]any{"type": "string"}})
	aSchemaV2 := objectSchema(map[string]any{
		"message": map[string]any{"type": "string"},
		"count":   map[string]any{"type": "integer"},
	})
	bSchema := objectSchema(map[string]any{"query": map[string]any{"type": "string"}})
	descSchema := objectSchema(nil)
	up.putTool("a", "the first version", aSchemaV1)
	up.putTool("desc", "before the change", descSchema)

	pin := func(schema map[string]any) string {
		return core.SchemaHash(&mcp.Tool{InputSchema: schema})
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "toolhost.json")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	cfg := &config.File{
		Token:    "test-token",
		Listen:   addr,
		AuditLog: filepath.Join(dir, "audit.jsonl"),
		Backends: map[string]*config.Backend{
			"d": {Transport: "http", URL: up.http.URL},
		},
		// d__b is approved before it exists: nothing may appear until the
		// upstream's own list_changed makes the running gateway re-resolve.
		Approved: []string{"d__a", "d__b", "d__desc"},
		ApprovedSchemas: map[string]string{
			"d__a":    pin(aSchemaV1),
			"d__b":    pin(bSchema),
			"d__desc": pin(descSchema),
		},
	}
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}

	serveDone := make(chan error, 1)
	go func() { serveDone <- app.Serve(ctx, cfgPath, io.Discard, false) }()
	defer func() {
		cancel()
		if err := <-serveDone; err != nil {
			t.Fatalf("serve: %v", err)
		}
	}()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := http.Get("http://" + addr + "/healthz"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("serve never came up")
		}
		time.Sleep(50 * time.Millisecond)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://" + addr + "/mcp",
		HTTPClient: &http.Client{Transport: authTransport{token: "test-token"}},
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	initial, err := surfaceTools(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if initial["d__a"] == nil || initial["d__desc"] == nil || initial["d__b"] != nil {
		names := make([]string, 0, len(initial))
		for name := range initial {
			names = append(names, name)
		}
		sort.Strings(names)
		t.Fatalf("initial surface = %v, want d__a and d__desc but no d__b", names)
	}

	// (i) A newly added, approved tool appears without a restart. Its pin
	// already matches, so only a live inventory re-resolve can expose it.
	up.putTool("b", "arrived mid-session", bSchema)
	if err := waitForSurface(ctx, session, func(tools map[string]*mcp.Tool) bool {
		return tools["d__b"] != nil
	}, "d__b to appear"); err != nil {
		t.Fatal(err)
	}

	// (ii) An approved tool whose input schema changes is dropped as
	// drifted: approval was pinned to the contract the human reviewed.
	up.putTool("a", "the first version", aSchemaV2)
	if err := waitForSurface(ctx, session, func(tools map[string]*mcp.Tool) bool {
		return tools["d__a"] == nil
	}, "drifted d__a to disappear"); err != nil {
		t.Fatal(err)
	}

	// (iii) A changed description reaches tools/list even though the
	// upstream session and tool name are unchanged.
	up.putTool("desc", "after the change", descSchema)
	if err := waitForSurface(ctx, session, func(tools map[string]*mcp.Tool) bool {
		return tools["d__desc"] != nil && tools["d__desc"].Description == "after the change"
	}, "d__desc's new description"); err != nil {
		t.Fatal(err)
	}
}
