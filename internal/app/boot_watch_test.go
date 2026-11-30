package app_test

// A backend may change its tools while its siblings are still connecting.
// Its list_changed refresh then sits queued when Serve starts the session
// watchers, so a watcher republishes the moment it exists. Serve must have
// the front door and the session pool in place before that can happen:
// otherwise boot panics on a nil front door, and the pool map is written
// while a watcher reads it.

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/app"
	"github.com/gettoolhost/toolhost-local/internal/config"
)

func TestBootListChangedBeforeFrontDoor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ok := func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	}
	schema := map[string]any{"type": "object"}

	// a: adds a tool as soon as the gateway's session is initialised, which
	// sends the gateway notifications/tools/list_changed during boot.
	var aServer *mcp.Server
	aServer = mcp.NewServer(&mcp.Implementation{Name: "a", Version: "0"}, &mcp.ServerOptions{
		InitializedHandler: func(context.Context, *mcp.InitializedRequest) {
			go aServer.AddTool(&mcp.Tool{Name: "late", InputSchema: schema}, ok)
		},
	})
	aServer.AddTool(&mcp.Tool{Name: "x", InputSchema: schema}, ok)
	a := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return aServer }, nil))
	defer a.Close()

	// b: slow to answer its first request, so boot is still connecting
	// when a's refresh lands and queues its signal.
	bServer := mcp.NewServer(&mcp.Implementation{Name: "b", Version: "0"}, nil)
	bServer.AddTool(&mcp.Tool{Name: "y", InputSchema: schema}, ok)
	bHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return bServer }, nil)
	var delayed atomic.Bool
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delayed.CompareAndSwap(false, true) {
			time.Sleep(500 * time.Millisecond)
		}
		bHandler.ServeHTTP(w, r)
	}))
	defer b.Close()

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
			"a": {Transport: "http", URL: a.URL},
			"b": {Transport: "http", URL: b.URL},
		},
		Approved: []string{"a__x", "a__late", "b__y"},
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
		time.Sleep(20 * time.Millisecond)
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

	// The queued refresh was applied, not lost: the late tool is served
	// beside the boot-time ones.
	if err := waitForSurface(ctx, session, func(tools map[string]*mcp.Tool) bool {
		return tools["a__x"] != nil && tools["a__late"] != nil && tools["b__y"] != nil
	}, "a__x, a__late and b__y served"); err != nil {
		t.Fatal(err)
	}
}
