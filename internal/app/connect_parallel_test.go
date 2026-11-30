package app_test

// Boot must not serialize backend latency: a client waiting for initialize
// cares about the slowest backend, not the sum of every backend. These
// fixtures delay only initialize so the wall clock separates serial dials
// (3×delay) from parallel ones (~1×delay).

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/app"
	"github.com/gettoolhost/toolhost-local/internal/config"
)

func slowInitializeBackend(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "slow", Version: "0"}, nil)
	srv.AddTool(&mcp.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err == nil {
			r.Body = io.NopCloser(strings.NewReader(string(body)))
		}
		if strings.Contains(string(body), `"method":"initialize"`) {
			time.Sleep(delay)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(httpSrv.Close)
	return httpSrv
}

func TestConnectBackendsDialsInParallel(t *testing.T) {
	const delay = 400 * time.Millisecond
	cfg := &config.File{Backends: map[string]*config.Backend{}}
	for _, name := range []string{"c", "a", "b"} {
		cfg.Backends[name] = &config.Backend{Transport: "http", URL: slowInitializeBackend(t, delay).URL}
	}

	start := time.Now()
	ups, errs := app.ConnectBackends(context.Background(), cfg, nil, nil, nil)
	elapsed := time.Since(start)
	t.Logf("3 backends at %v initialize latency connected in %v", delay, elapsed)
	defer func() {
		for _, up := range ups {
			_ = up.Close()
		}
	}()
	if len(errs) != 0 {
		t.Fatalf("slow fixtures should connect: %v", errs)
	}
	if len(ups) != 3 {
		t.Fatalf("want 3 upstreams, got %d", len(ups))
	}
	for i, want := range []string{"a", "b", "c"} {
		if ups[i].Namespace() != want {
			t.Fatalf("returned upstreams lost sorted-name order at %d: want %s, got %s", i, want, ups[i].Namespace())
		}
	}
	if elapsed >= 2*delay {
		t.Fatalf("connects look serial: 3 backends at %v initialize latency took %v", delay, elapsed)
	}
}
