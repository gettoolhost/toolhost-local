package frontdoor

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gettoolhost/toolhost-local/internal/core"
)

type failingUpstream struct {
	err error
}

func (u *failingUpstream) Namespace() string { return "fs" }
func (u *failingUpstream) Tools() []*mcp.Tool {
	return []*mcp.Tool{{Name: "read_file", InputSchema: map[string]any{"type": "object"}}}
}
func (u *failingUpstream) Close() error { return nil }
func (u *failingUpstream) Call(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error) {
	return nil, u.err
}

type recordingSink struct {
	mu  sync.Mutex
	evs []core.Event
}

func (s *recordingSink) Record(ev core.Event) {
	s.mu.Lock()
	s.evs = append(s.evs, ev)
	s.mu.Unlock()
}

func (s *recordingSink) events() []core.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]core.Event(nil), s.evs...)
}

type callErrLog struct {
	mu   sync.Mutex
	errs []error
}

func (l *callErrLog) record(_ core.Upstream, err error) {
	l.mu.Lock()
	l.errs = append(l.errs, err)
	l.mu.Unlock()
}

func (l *callErrLog) all() []error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]error(nil), l.errs...)
}

func failingCallSession(t *testing.T, callErr error) (*mcp.ClientSession, *recordingSink, *callErrLog) {
	t.Helper()
	up := &failingUpstream{err: callErr}
	res, err := core.Resolve([]core.Upstream{up}, map[string]bool{"fs__read_file": true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	callErrs := &callErrLog{}
	meta := &Meta{
		Status: func(string) (core.ToolInfo, bool) {
			return core.ToolInfo{Qualified: "fs__read_file", Approved: true, Enabled: true}, true
		},
		BackendState: func(string) string { return "up" },
		CallErr:      callErrs.record,
	}
	srv := NewBare(res, sink, meta)

	clientT, serverT := mcp.NewInMemoryTransports()
	serverCtx, stopServer := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.ServeConn(serverCtx, serverT) }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		stopServer()
		select {
		case <-serveDone:
		case <-time.After(time.Second):
			t.Error("front door did not stop after the test session closed")
		}
	})
	return session, sink, callErrs
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("missing tool result content: %+v", res)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("tool result content is %T, want text", res.Content[0])
	}
	return text.Text
}

// A backend execution failure is tool output, not a JSON-RPC protocol
// failure: the model can read isError text and choose its next step. The
// raw error still leaves the gateway as evidence and as a liveness signal.
func TestUpstreamCallFailureBecomesToolError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	session, sink, callErrs := failingCallSession(t, context.DeadlineExceeded)

	direct, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "fs__read_file"})
	if err != nil {
		t.Fatalf("direct call returned a protocol error instead of a tool result: %v", err)
	}
	if direct == nil || !direct.IsError {
		t.Fatalf("direct call result should be isError, got %+v", direct)
	}
	directText := resultText(t, direct)
	timeoutShape := regexp.MustCompile(`^"fs__read_file" timed out after [0-9]+m?s — the backend may still be working$`)
	if !timeoutShape.MatchString(directText) {
		t.Fatalf("timeout text %q does not name the tool, elapsed bound, and backend state", directText)
	}

	viaMeta, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "gateway__call",
		Arguments: map[string]any{"name": "fs__read_file", "arguments": map[string]any{}},
	})
	if err != nil {
		t.Fatalf("gateway__call returned a protocol error instead of a tool result: %v", err)
	}
	if viaMeta == nil || !viaMeta.IsError {
		t.Fatalf("gateway__call result should be isError, got %+v", viaMeta)
	}
	if got := resultText(t, viaMeta); !timeoutShape.MatchString(got) {
		t.Fatalf("gateway__call timeout text %q does not match the direct dispatch shape", got)
	}

	evs := sink.events()
	if len(evs) != 2 {
		t.Fatalf("want one audit event per dispatch, got %+v", evs)
	}
	for _, ev := range evs {
		if ev.Kind != core.EventToolCall || ev.Backend != "fs" || ev.Tool != "fs__read_file" || ev.Err != context.DeadlineExceeded.Error() {
			t.Fatalf("audit event lost the raw upstream failure: %+v", ev)
		}
	}
	reported := callErrs.all()
	if len(reported) != 2 || !errors.Is(reported[0], context.DeadlineExceeded) || !errors.Is(reported[1], context.DeadlineExceeded) {
		t.Fatalf("onCallErr did not receive the raw errors: %v", reported)
	}
}

func TestUpstreamCallFailureMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name    string
		callErr error
		want    string
	}{
		{"cancelled", context.Canceled, `"fs__read_file" was cancelled`},
		{"backend failure", errors.New("connection reset"), `"fs__read_file" failed — backend "fs": connection reset`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, _, _ := failingCallSession(t, tc.callErr)
			res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "fs__read_file"})
			if err != nil {
				t.Fatalf("call returned a protocol error instead of a tool result: %v", err)
			}
			if res == nil || !res.IsError {
				t.Fatalf("call result should be isError, got %+v", res)
			}
			if got := resultText(t, res); !strings.Contains(got, tc.want) {
				t.Fatalf("error text %q does not contain %q", got, tc.want)
			}
		})
	}
}

// A timeout message names the wait as configured, not rounded up to a
// second: a 300ms call_timeout must not read "1s".
func TestRoughlyNamesTheWait(t *testing.T) {
	for d, want := range map[time.Duration]string{
		300 * time.Millisecond:   "300ms",
		1004 * time.Millisecond:  "1s",
		59998 * time.Millisecond: "60s",
	} {
		if got := roughly(d); got != want {
			t.Errorf("roughly(%v) = %q, want %q", d, got, want)
		}
	}
}
