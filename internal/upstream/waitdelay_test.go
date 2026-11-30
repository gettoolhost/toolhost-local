package upstream

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/gettoolhost/toolhost-local/internal/config"
)

// A backend that leaves a grandchild holding its stderr — npx's node, say —
// must not stall Close: the stderr capture is a pipe, and exec waits for
// every pipe to close unless told otherwise.
func TestCloseDoesNotWaitOnAGrandchildsStderr(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	server := `import sys, json
for line in sys.stdin:
    m = json.loads(line); i = m.get("id"); meth = m.get("method")
    if i is None: continue
    if meth == "initialize":
        r = {"protocolVersion": m["params"]["protocolVersion"], "capabilities": {"tools": {}}, "serverInfo": {"name": "g", "version": "1"}}
    elif meth == "tools/list":
        r = {"tools": []}
    else:
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": i, "error": {"code": -32601, "message": "no"}}) + "\n"); sys.stdout.flush(); continue
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": i, "result": r}) + "\n"); sys.stdout.flush()
`
	cfg := &config.Backend{Transport: "stdio", Command: "sh", Args: []string{"-c",
		// The background sleep inherits only stderr, like a grandchild would.
		`sleep 8 </dev/null >/dev/null & exec python3 -c "$0"`, server}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := Connect(ctx, "g", cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = b.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Close took %v waiting on a grandchild's stderr", d.Round(time.Millisecond))
	}
}
