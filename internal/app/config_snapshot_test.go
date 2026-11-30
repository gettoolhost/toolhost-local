package app_test

// The served surface is the last successfully published one, so the catalog
// must come from the same configuration generation. A broken hand edit must
// never turn gateway__discover into null while tools/list still serves.

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/app"
	"github.com/gettoolhost/toolhost-local/internal/config"
)

func TestDiscoverReadsTheLastLoadedConfigWhenDiskBreaks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	up := fixtureUpstream(t)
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
			"up": {Transport: "http", URL: up.URL},
		},
		Approved: []string{"up__echo"},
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

	// Break the file with the sort of hand-edit the running gateway must
	// survive. The wire surface stays the last good publish.
	if err := os.WriteFile(cfgPath, []byte(`{"approved": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	served := false
	for _, tool := range listed.Tools {
		if tool.Name == "up__echo" {
			served = true
		}
	}
	if !served {
		t.Fatal("precondition lost: up__echo is not on the served surface")
	}

	callDiscover := func(args map[string]any) string {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "gateway__discover", Arguments: args})
		if err != nil {
			t.Fatalf("gateway__discover: %v", err)
		}
		if res.IsError {
			t.Fatalf("gateway__discover refused: %s", res.Content[0].(*mcp.TextContent).Text)
		}
		return strings.TrimSpace(res.Content[0].(*mcp.TextContent).Text)
	}

	catalog := callDiscover(map[string]any{"query": "echo"})
	if catalog == "null" || !strings.Contains(catalog, "up__echo") {
		t.Fatalf("discover with a broken config on disk = %s, want the live catalog entry", catalog)
	}
	if empty := callDiscover(map[string]any{"query": "matches-nothing"}); empty != "[]" {
		t.Fatalf("empty discover result = %s, want [] (never null)", empty)
	}
}
