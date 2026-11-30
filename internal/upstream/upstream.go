// Package upstream is the driven adapter for backend MCP servers: it turns
// a config.Backend into a live core.Upstream over the go-sdk client.
//
// Transports: stdio spawns a subprocess (CommandTransport); http and sse
// dial remote endpoints (StreamableClientTransport / SSEClientTransport).
// Upstream auth — none, bearer, client_credentials, interactive OAuth — is
// assembled here from the backend's auth block; on streamable the SDK
// drives the OAuthHandler itself, on SSE we drive it once at connect.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/gettoolhost/toolhost-local/internal/config"
	"github.com/gettoolhost/toolhost-local/internal/core"
	"github.com/gettoolhost/toolhost-local/internal/oauth"
)

// maxDiscoveryItems bounds a single backend's tool list so a malfunctioning
// or malicious server can't stream synthetic pages indefinitely.
const maxDiscoveryItems = 10000

// inventoryRefreshTimeout bounds one notification-driven re-list. The
// gateway context doesn't reach upstream notifications, so every refresh
// needs its own deadline.
const inventoryRefreshTimeout = 30 * time.Second

// Options carries the cross-cutting things a connect needs that config
// doesn't know: where tokens persist and whether a flow may open a browser.
type Options struct {
	// Tokens is the persistent upstream-token store. Nil means no stored
	// grants — an oauth backend then can only authorize interactively.
	Tokens *oauth.Store
	// Interactive permits the oauth fetcher to open a browser and wait on a
	// loopback callback (`toolhost mcp auth`); serve/discover pass false so a
	// missing grant fails fast instead of surprising a terminal.
	Interactive bool
	// OpenURL launches the authorization URL — nil uses the platform opener.
	// Tests inject a redirect-following HTTP GET.
	OpenURL func(string) error
	// Out is where the interactive fetcher prints the authorization URL.
	Out io.Writer
	// defaultCallTimeout bounds upstream calls for backends without their
	// own call_timeout; zero means the caller's deadline alone. Atomic: a
	// hot reload sets it while calls run on the sessions it kept.
	defaultCallTimeout atomic.Int64
}

// SetDefaultCallTimeout sets the call_timeout for backends without their
// own. Safe while calls are in flight.
func (o *Options) SetDefaultCallTimeout(d time.Duration) { o.defaultCallTimeout.Store(int64(d)) }

// DefaultCallTimeout is the call_timeout for backends without their own.
func (o *Options) DefaultCallTimeout() time.Duration {
	return time.Duration(o.defaultCallTimeout.Load())
}

// Backend is a connected upstream MCP server.
type Backend struct {
	namespace   string
	session     *mcp.ClientSession
	inventory   *toolInventory
	passthrough bool
	callTimeout time.Duration
	opts        *Options
	stderr      *stderrRing
}

// toolInventory is the backend's mutable view of the upstream's tools.
// The slice is only ever replaced, never edited, and inventory installs are
// serialised with re-lists so a stale boot-time list can't overwrite a newer
// notification-driven one. changed carries an edge-triggered signal after a
// successful refresh; it is deliberately never closed (sends must never
// panic), so consumers tie its lifetime to Wait().
type toolInventory struct {
	mu      sync.RWMutex
	tools   []*mcp.Tool
	changed chan struct{}

	session atomic.Pointer[mcp.ClientSession]
	listMu  sync.Mutex

	relistMu  sync.Mutex
	relisting bool
	pending   bool
}

func newToolInventory() *toolInventory {
	return &toolInventory{changed: make(chan struct{}, 1)}
}

func (i *toolInventory) snapshot() []*mcp.Tool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return append([]*mcp.Tool(nil), i.tools...)
}

func (i *toolInventory) install(tools []*mcp.Tool) {
	i.mu.Lock()
	i.tools = append([]*mcp.Tool(nil), tools...)
	i.mu.Unlock()
}

// fetch serialises whole inventory reads AND installs. If a boot list and
// a notification refresh race, whichever starts second reads after the
// first finished and installs after it — a stale earlier response can never
// overwrite the newer inventory.
func (i *toolInventory) fetch(ctx context.Context, session *mcp.ClientSession) error {
	i.listMu.Lock()
	defer i.listMu.Unlock()
	tools, err := listAllTools(ctx, session)
	if err != nil {
		return err
	}
	i.install(tools)
	return nil
}

// noteChanged queues one refresh. At most one re-list is in flight plus one
// pending: a burst of list_changed notifications coalesces instead of
// spawning an unbounded queue of readers.
func (i *toolInventory) noteChanged(session *mcp.ClientSession) {
	if session != nil {
		i.session.Store(session)
	}
	i.relistMu.Lock()
	if i.relisting {
		i.pending = true
		i.relistMu.Unlock()
		return
	}
	i.relisting = true
	i.relistMu.Unlock()
	go i.relistLoop()
}

func (i *toolInventory) relistLoop() {
	for {
		i.relistOnce()
		i.relistMu.Lock()
		if !i.pending {
			i.relisting = false
			i.relistMu.Unlock()
			return
		}
		i.pending = false
		i.relistMu.Unlock()
	}
}

func (i *toolInventory) relistOnce() {
	session := i.session.Load()
	if session == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), inventoryRefreshTimeout)
	err := i.fetch(ctx, session)
	cancel()
	if err != nil {
		// A broken session is reported through Wait() and reconnected; keep
		// the last good inventory rather than inventing an empty one.
		return
	}
	select {
	case i.changed <- struct{}{}:
	default:
	}
}

// Passthrough reports whether this upstream is a federated gateway — its
// tool names are already qualified. Part of core.Passthrough.
func (b *Backend) Passthrough() bool { return b.passthrough }

// Connect dials (or spawns) the backend and discovers its tool inventory.
// cfg's env: references resolve here — the copy that reaches transports
// carries secrets; the config file never does.
func Connect(ctx context.Context, name string, cfg *config.Backend, opts *Options) (*Backend, error) {
	if opts == nil {
		opts = &Options{}
	}
	rcfg, err := cfg.Resolved()
	if err != nil {
		return nil, fmt.Errorf("backend %q: %w", name, err)
	}
	cfg = rcfg
	transport, err := transportFor(ctx, name, cfg, opts)
	if err != nil {
		return nil, fmt.Errorf("backend %q: %w", name, err)
	}
	var stderr *stderrRing
	if st, ok := transport.(*stdioTransport); ok {
		stderr = st.stderr
	}

	inventory := newToolInventory()
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "toolhost-upstream",
		Version: core.Version,
	}, &mcp.ClientOptions{
		ToolListChangedHandler: func(_ context.Context, req *mcp.ToolListChangedRequest) {
			var session *mcp.ClientSession
			if req != nil {
				session, _ = req.GetSession().(*mcp.ClientSession)
			}
			inventory.noteChanged(session)
		},
	})

	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("backend %q: connect: %w", name, withStderr(err, stderr))
	}

	inventory.session.Store(session)
	if err := inventory.fetch(ctx, session); err != nil {
		_ = session.Close()
		return nil, fmt.Errorf("backend %q: list tools: %w", name, withStderr(err, stderr))
	}

	// Per-backend override is parsed once; the shared default is read from
	// opts per call so a hot-reloaded call_timeout reaches even unchanged
	// sessions.
	var timeout time.Duration
	if cfg.CallTimeout != "" {
		timeout, _ = time.ParseDuration(cfg.CallTimeout)
	}
	return &Backend{namespace: name, session: session, inventory: inventory,
		passthrough: cfg.Passthrough, callTimeout: timeout, opts: opts, stderr: stderr}, nil
}

func (b *Backend) Namespace() string { return b.namespace }

// Tools returns the current inventory. It is safe for concurrent use: a
// list_changed refresh swaps the whole slice under the inventory lock.
func (b *Backend) Tools() []*mcp.Tool { return b.inventory.snapshot() }

// ToolsChanged carries an edge-triggered signal after the inventory refresh
// installed a new list. The channel is never closed; consumers tied to the
// backend's lifetime should also select on Wait(), as watchSession does.
func (b *Backend) ToolsChanged() <-chan struct{} { return b.inventory.changed }

func (b *Backend) Call(ctx context.Context, tool string, args json.RawMessage) (*mcp.CallToolResult, error) {
	dctx, cancel := detached(ctx)
	defer cancel()
	// The per-backend override wins; the shared default is read live so a
	// hot-reloaded call_timeout reaches sessions that were kept.
	timeout := b.callTimeout
	if timeout <= 0 && b.opts != nil {
		timeout = b.opts.DefaultCallTimeout()
	}
	if timeout > 0 {
		var tcancel context.CancelFunc
		dctx, tcancel = context.WithTimeout(dctx, timeout)
		defer tcancel()
	}
	return b.session.CallTool(dctx, &mcp.CallToolParams{
		Name:      tool,
		Arguments: args,
	})
}

// detached returns a context carrying ctx's deadline and cancellation but
// none of its values. Request-scoped values are transport-local: the SDK
// stores the downstream client's negotiated protocol version in the request
// ctx, and letting it cross into an upstream call would stamp that version
// onto requests to a server that may have negotiated something older —
// rejected as Bad Request. Lifetime crosses the gateway boundary; values
// never do.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	dctx, cancel := context.WithCancel(context.Background())
	if dl, ok := ctx.Deadline(); ok {
		dctx, cancel = context.WithDeadline(context.Background(), dl)
	}
	stop := context.AfterFunc(ctx, cancel)
	return dctx, func() { stop(); cancel() }
}

func (b *Backend) Close() error {
	if b == nil || b.session == nil {
		return nil
	}
	return b.session.Close()
}

// Wait blocks until the upstream session ends — the liveness signal the
// gateway's reconnect loop consumes. A backend that dies mid-session is
// detected here, not only at the next config reload.
func (b *Backend) Wait() error {
	return withStderr(b.session.Wait(), b.stderr)
}

var _ core.Upstream = (*Backend)(nil)

// stderrTailBytes is the bounded memory a stdio backend's diagnostics may
// use: enough for the fatal line that matters, never enough to be a memory
// sink. stderrTailLines keeps the error text readable after multi-line noise.
const (
	stderrTailBytes = 2048
	stderrTailLines = 3
)

// stderrRing is the last stderrTailBytes of a child process's stderr. The
// subprocess-copying goroutine writes while Connect or Wait reads, so every
// byte moves through mu.
type stderrRing struct {
	mu   sync.Mutex
	buf  [stderrTailBytes]byte
	next int // next write position; the oldest byte once full
	len  int
}

func (r *stderrRing) Write(p []byte) (int, error) {
	written := len(p)
	r.mu.Lock()
	for len(p) > 0 {
		n := copy(r.buf[r.next:], p)
		r.next = (r.next + n) % len(r.buf)
		if r.len < len(r.buf) {
			r.len += n
			if r.len > len(r.buf) {
				r.len = len(r.buf)
			}
		}
		p = p[n:]
	}
	r.mu.Unlock()
	return written, nil
}

func (r *stderrRing) bytes() []byte {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.len == 0 {
		return nil
	}
	out := make([]byte, 0, r.len)
	if r.len < len(r.buf) {
		return append(out, r.buf[:r.len]...)
	}
	out = append(out, r.buf[r.next:]...)
	out = append(out, r.buf[:r.next]...)
	return out
}

// tail is the diagnostics fit for an error string: control characters are
// stripped, whitespace collapsed, and only the last few non-empty lines kept.
func (r *stderrRing) tail() string {
	return sanitiseStderr(string(r.bytes()))
}

func sanitiseStderr(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	var lines []string
	for _, line := range strings.Split(cleaned, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > stderrTailLines {
		lines = lines[len(lines)-stderrTailLines:]
	}
	return strings.Join(lines, " | ")
}

// withStderr appends the captured tail without losing the underlying error
// chain — a backend's own fatal line is the remedy the user can act on.
func withStderr(err error, stderr *stderrRing) error {
	if err == nil || stderr == nil {
		return err
	}
	if tail := stderr.tail(); tail != "" {
		return fmt.Errorf("%w — stderr: %s", err, tail)
	}
	return err
}

// stdioTransport carries the capture beside the SDK transport. The wrapper
// is peeled off at Connect; nothing downstream needs to know stderr exists.
type stdioTransport struct {
	mcp.Transport
	stderr *stderrRing
}

func transportFor(ctx context.Context, name string, cfg *config.Backend, opts *Options) (mcp.Transport, error) {
	switch cfg.Transport {
	case "stdio":
		if cfg.Command == "" {
			return nil, fmt.Errorf("stdio transport requires command")
		}
		cmd := exec.Command(cfg.Command, cfg.Args...)
		cmd.Env = stdioEnv(cfg)
		if cfg.Cwd != "" {
			cmd.Dir = cfg.Cwd
		}
		stderr := &stderrRing{}
		cmd.Stderr = stderr
		// A non-file Stderr makes exec copy through a pipe, and Wait then
		// waits for that pipe to close too — which a grandchild (npx's
		// node, say) can hold open after the backend itself has exited.
		// Bound it, so closing a session never stalls on someone else's
		// descriptor.
		cmd.WaitDelay = time.Second
		return &stdioTransport{Transport: &mcp.CommandTransport{Command: cmd}, stderr: stderr}, nil

	case "http", "streamable_http":
		if err := validateHTTPURL(cfg.URL); err != nil {
			return nil, err
		}
		handler, err := oauth.NewHandler(ctx, name, cfg.Auth, opts.Tokens, opts.Interactive, opts.OpenURL, opts.Out)
		if err != nil {
			return nil, err
		}
		return &mcp.StreamableClientTransport{
			Endpoint:     cfg.URL,
			HTTPClient:   baseClient(cfg),
			OAuthHandler: handler,
		}, nil

	case "sse":
		if err := validateHTTPURL(cfg.URL); err != nil {
			return nil, err
		}
		// SSEClientTransport has no OAuthHandler seam — drive the grant
		// ourselves, once, at connect.
		hc, err := sseClient(ctx, name, cfg, opts)
		if err != nil {
			return nil, err
		}
		return &mcp.SSEClientTransport{Endpoint: cfg.URL, HTTPClient: hc}, nil

	default:
		return nil, fmt.Errorf("transport must be %q, %q or %q, got %q", "stdio", "http", "sse", cfg.Transport)
	}
}

// baselineEnv is the environment every stdio subprocess gets — enough for
// runtimes (npx, uvx, python) to work without forwarding credentials.
// Anything else reaches a backend only by being named: env entries,
// env_allowlist names, or env_inherit for the everything-goes opt-out.
// Least privilege is the gateway's whole pitch; env is no exception.
var baselineEnv = []string{
	"PATH", "HOME", "LANG", "LC_ALL", "TMPDIR", "TEMP", "TMP",
	"USERPROFILE", "SystemRoot", "SystemDrive", "APPDATA", "COMSPEC",
	"SHELL", "TERM", "USER", "LOGNAME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME",
}

// stdioEnv builds the subprocess environment: the whole host env under
// env_inherit, else baseline + env_allowlist names present in it. Configured
// env entries win on collision either way.
func stdioEnv(cfg *config.Backend) []string {
	env := map[string]string{}
	if cfg.EnvInherit {
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
	} else {
		allowed := make(map[string]bool, len(baselineEnv)+len(cfg.EnvAllowlist))
		for _, n := range baselineEnv {
			allowed[n] = true
		}
		for _, n := range cfg.EnvAllowlist {
			allowed[n] = true
		}
		for _, kv := range os.Environ() {
			if k, v, _ := strings.Cut(kv, "="); allowed[k] {
				env[k] = v
			}
		}
	}
	for k, v := range cfg.Env {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// originOf is scheme://host:port, lowercased, with the default port made
// explicit — "https://h" and "https://h:443" are one origin; http and https
// on the same host are two.
func originOf(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("requires an http(s) url, got %q", raw)
	}
	return nil
}

// baseClient returns the HTTP client every remote transport shares: static
// headers plus the auth.bearer sugar (auth wins over a literal Authorization
// in headers — configured credentials beat loose strings).
func baseClient(cfg *config.Backend) *http.Client {
	headers := make(map[string]string, len(cfg.Headers)+1)
	for k, v := range cfg.Headers {
		headers[k] = v
	}
	if cfg.Auth != nil && cfg.Auth.Type == "bearer" && cfg.Auth.Token != "" {
		headers["Authorization"] = "Bearer " + cfg.Auth.Token
	}
	return credClient(newHeaderTransport(cfg.URL, headers))
}

// credClient is the only way a credential-carrying client is built: it
// refuses any redirect that leaves the origin the request was sent to.
func credClient(rt http.RoundTripper) *http.Client {
	return &http.Client{Transport: rt, CheckRedirect: sameOriginRedirects}
}

// sameOriginRedirects refuses a redirect to another origin instead of
// following it. Credentials here are attached by transports on every hop —
// static headers by headerTransport, OAuth bearers by oauth2.Transport — so
// net/http's own cross-origin Authorization strip can't protect them: a
// followed redirect would hand them to whatever host, port or plain-http
// URL the redirect names. A changed scheme, host or port fails the request.
func sameOriginRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if from, to := originOf(via[0].URL), originOf(req.URL); from != to {
		return fmt.Errorf("refused redirect from %s to %s: upstream credentials never follow a redirect to another origin — configure the final URL instead", from, to)
	}
	return nil
}

// sseClient builds the HTTP client for an SSE backend, resolving auth the
// SDK can't: client_credentials drives its own grant against the probed 401,
// oauth reuses the stored grant (or points at `toolhost mcp auth`).
func sseClient(ctx context.Context, name string, cfg *config.Backend, opts *Options) (*http.Client, error) {
	// Every SSE request goes through the origin guard: the server's
	// endpoint event can name any URL, and nothing may follow it elsewhere.
	origin := ""
	if u, err := url.Parse(cfg.URL); err == nil && u.Host != "" {
		origin = originOf(u)
	}
	guarded := func(rt http.RoundTripper) *http.Client { return credClient(originGuard{origin: origin, next: rt}) }
	base := newHeaderTransport(cfg.URL, cfg.Headers)
	plain := guarded(base)

	if cfg.Auth == nil {
		return plain, nil
	}
	switch cfg.Auth.Type {
	case "", "none", "bearer":
		return guarded(baseClient(cfg).Transport), nil

	case "client_credentials":
		h, err := oauth.NewHandler(ctx, name, cfg.Auth, opts.Tokens, false, opts.OpenURL, opts.Out)
		if err != nil {
			return nil, err
		}
		if err := oauth.AuthorizeOnce(ctx, cfg.URL, h, plain); err != nil {
			return nil, err
		}
		ts, err := h.TokenSource(ctx)
		if err != nil {
			return nil, err
		}
		return guarded(&oauth2.Transport{Source: ts, Base: base}), nil

	case "oauth":
		if opts.Tokens == nil {
			return nil, fmt.Errorf("backend %q needs an OAuth grant — run: toolhost mcp auth %s", name, name)
		}
		ts := opts.Tokens.Source(ctx, name)
		if ts == nil {
			return nil, fmt.Errorf("backend %q needs an OAuth grant — run: toolhost mcp auth %s", name, name)
		}
		return guarded(&oauth2.Transport{Source: ts, Base: base}), nil
	}
	return plain, nil
}

// originGuard refuses any request to an origin other than the backend's
// configured one. An SSE server names the URL its client POSTs to, and
// that URL may point anywhere: neither credentials nor tool arguments
// follow it off the configured origin.
type originGuard struct {
	origin string // originOf the configured URL; "" refuses everything
	next   http.RoundTripper
}

func (g originGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if to := originOf(req.URL); g.origin == "" || to != g.origin {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("refused request to %s: the backend is configured at %s, and the gateway sends nothing to another origin", to, g.origin)
	}
	return g.next.RoundTrip(req)
}

// headerTransport injects per-backend static headers (e.g. an upstream API
// key) on requests to the backend's own origin. Anything the client sends
// elsewhere — the SDK's OAuth discovery hop to an authorization server, say
// — goes without them. An empty origin (an unparseable URL) injects nothing.
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
	origin  string
}

func newHeaderTransport(rawURL string, headers map[string]string) headerTransport {
	t := headerTransport{base: http.DefaultTransport, headers: headers}
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		t.origin = originOf(u)
	}
	return t
}

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if len(t.headers) == 0 || t.origin == "" || originOf(req.URL) != t.origin {
		return base.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	for k, v := range t.headers {
		if !strings.EqualFold(k, "Host") {
			clone.Header.Set(k, v)
		}
	}
	return base.RoundTrip(clone)
}

// listAllTools pages through the upstream tool list.
func listAllTools(ctx context.Context, session *mcp.ClientSession) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	cursor := ""
	for {
		result, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		tools = append(tools, result.Tools...)
		if len(tools) > maxDiscoveryItems {
			return nil, fmt.Errorf("upstream tool list exceeds %d items — refusing", maxDiscoveryItems)
		}
		if result.NextCursor == "" {
			return tools, nil
		}
		cursor = result.NextCursor
	}
}
