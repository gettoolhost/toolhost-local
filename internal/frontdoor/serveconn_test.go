package frontdoor

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/core"
)

// serve --stdio owns a process, not just a pipe: SIGTERM cancels the serve
// context, and that must end the session even while the client keeps stdin
// open. session.Wait alone only observes transport EOF.
func TestServeConnReturnsWhenContextCancelled(t *testing.T) {
	srv := NewBare(&core.Resolution{}, nil, nil)
	clientT, serverT := mcp.NewInMemoryTransports()

	serveCtx, stopServe := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.ServeConn(serveCtx, serverT) }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer client.Close()

	stopServe()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("context shutdown should be clean, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ServeConn still blocked 1s after its context was cancelled")
	}
}

// EOF remains the ordinary end of a stdio session: the client closing its
// side must still unblock ServeConn without any context cancellation.
func TestServeConnStillReturnsOnTransportEOF(t *testing.T) {
	srv := NewBare(&core.Resolution{}, nil, nil)
	clientT, serverT := mcp.NewInMemoryTransports()

	done := make(chan error, 1)
	go func() { done <- srv.ServeConn(context.Background(), serverT) }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("client close: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("transport EOF should be clean, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ServeConn did not end when the transport reached EOF")
	}
}
