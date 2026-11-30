package app

import (
	"errors"
	"os"
	"testing"

	"github.com/gettoolhost/toolhost-local/internal/config"
	"github.com/gettoolhost/toolhost-local/internal/core"
	"github.com/gettoolhost/toolhost-local/internal/frontdoor"
)

// While a hand edit leaves the config unreadable, the pool still changes. A
// backend that dies in that window must still take its tools off the
// surface: republish resolves against the last config that loaded instead
// of skipping the publish and leaving ghost tools served.
func TestDeadBackendLeavesWhileTheConfigIsBroken(t *testing.T) {
	live, _, cfgPath := testLive(t)
	live.fd = frontdoor.NewBare(&core.Resolution{}, live.sink, live.meta())
	up := newFakeUp("a", "x")
	live.ups["a"] = up
	f, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	live.configSnapshot = f
	if n := publishNow(t, live, cfgPath); n != 1 {
		t.Fatalf("publish = %d, want 1", n)
	}
	if err := os.WriteFile(cfgPath, []byte("{ broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	up.kill()
	live.dead <- deadSig{name: "a", up: up, err: errors.New("dropped")}
	live.mu.Lock()
	if live.drainDead() {
		live.republish()
	}
	live.mu.Unlock()
	if n := live.fd.Served(); n != 0 {
		t.Fatalf("a dead backend's tool is still served while the config is broken (served=%d)", n)
	}
}
