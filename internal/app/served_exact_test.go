package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gettoolhost/toolhost-local/internal/core"
	"github.com/gettoolhost/toolhost-local/internal/frontdoor"
)

// A config that stops loading keeps the previous surface serving, so the
// served count must stay what the front door holds — not drop to the zero
// an unreadable catalogue would suggest.
func TestServedCountHoldsWhileTheConfigDoesNotLoad(t *testing.T) {
	live, _, cfgPath := testLive(t)
	live.fd = frontdoor.NewBare(&core.Resolution{}, live.sink, live.meta())
	live.ups["a"] = newFakeUp("a", "x")
	if n := publishNow(t, live, cfgPath); n != 1 {
		t.Fatalf("publish = %d, want 1 tool", n)
	}
	if err := os.WriteFile(cfgPath, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	live.reload()

	report := live.metaReport().(map[string]any)
	if served, _ := report["served"].(int); served != 1 {
		t.Fatalf("served = %v while the previous surface still serves a__x, want 1", report["served"])
	}
}

// A relative PATH entry names whatever folder the client starts in, so it
// is never the stable name a client config or service unit may record.
func TestStableExecutableIgnoresRelativePATHEntries(t *testing.T) {
	root := t.TempDir()
	cask := filepath.Join(root, "Caskroom", "toolhost", "0.0.4")
	bin := filepath.Join(root, "bin")
	for _, d := range []string{cask, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	real := filepath.Join(cask, "toolhost")
	if err := os.WriteFile(real, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(bin, "toolhost")); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(bin)
	for _, pathEnv := range []string{".", "", "bin"} {
		if got := stableExecutableAt(real, pathEnv); got != resolved {
			t.Errorf("PATH %q: stableExecutableAt = %q, want the resolved %q", pathEnv, got, resolved)
		}
	}
}
