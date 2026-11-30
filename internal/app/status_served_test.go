package app

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gettoolhost/toolhost-local/internal/config"
	"github.com/gettoolhost/toolhost-local/internal/core"
	"github.com/gettoolhost/toolhost-local/internal/frontdoor"
)

// During a resolve clash the gateway fails closed and serves nothing, but
// the catalogue still lists every discovered entry. Status must report the
// served count (zero), not the catalogue's per-server overcount, while the
// JSON keeps the catalogue fields and adds "served" beside them.
func TestStatusCountsWhatIsServedDuringResolveClash(t *testing.T) {
	t.Setenv("TOOLHOST_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	live, _, cfgPath := testLive(t)
	fd, err := frontdoor.New(&core.Resolution{}, "fixture-invalid-token", live.sink, live.meta(), &frontdoor.Options{Stateless: true})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(fd.Handler())
	t.Cleanup(srv.Close)
	live.fd = fd
	live.listen = strings.TrimPrefix(srv.URL, "http://")

	f := &config.File{
		Listen:   live.listen,
		Token:    "fixture-invalid-token",
		AuditLog: "audit.jsonl",
		Approved: []string{"a__x", "bad__y"},
		Backends: map[string]*config.Backend{
			"a":   {Transport: "stdio", Command: "true"},
			"bad": {Transport: "stdio", Command: "true"},
		},
	}
	if err := f.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	live.cfgs = map[string]*config.Backend{"a": f.Backends["a"], "bad": f.Backends["bad"]}
	live.ups["a"] = newFakeUp("a", "x")
	// The same qualified name twice: core.Resolve refuses, and the
	// gateway serves no governed tools at all.
	live.ups["bad"] = newFakeUp("bad", "y", "y")
	if n := publishNow(t, live, cfgPath); n != -1 {
		t.Fatalf("publish = %d, want -1 for the clash", n)
	}

	report, ok := live.metaReport().(map[string]any)
	if !ok {
		t.Fatalf("metaReport is %T", live.metaReport())
	}
	if served, _ := report["served"].(int); served != 0 {
		t.Errorf("served = %v, want 0 while the resolve fails", report["served"])
	}
	if approved, _ := report["approved"].(int); approved != 3 {
		t.Errorf("approved = %v, want the catalogue's 3 (the clashing name twice)", report["approved"])
	}
	if _, ok := report["enabled"]; !ok {
		t.Error("the JSON lost its enabled field")
	}

	var st bytes.Buffer
	if err := Status(context.Background(), cfgPath, false, &st); err != nil {
		t.Fatalf("status: %v\n%s", err, st.String())
	}
	if !strings.Contains(st.String(), "tools:   0 served") {
		t.Errorf("status does not count the served zero:\n%s", st.String())
	}
	if strings.Contains(st.String(), "tools:   3 enabled") {
		t.Errorf("status still prints the catalogue's overcount as live:\n%s", st.String())
	}

	var js bytes.Buffer
	if err := Status(context.Background(), cfgPath, true, &js); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"served": 0`, `"enabled": 3`, `"approved": 3`} {
		if !strings.Contains(js.String(), want) {
			t.Errorf("status --json lacks %s:\n%s", want, js.String())
		}
	}

	// Once the clash goes, the served count is what the gateway serves.
	live.ups["bad"] = newFakeUp("bad", "y")
	if n := publishNow(t, live, cfgPath); n < 0 {
		t.Fatal("publish still failing without the clash")
	}
	report = live.metaReport().(map[string]any)
	if served, _ := report["served"].(int); served != 2 {
		t.Errorf("served = %v after the clash went, want 2", report["served"])
	}
	st.Reset()
	if err := Status(context.Background(), cfgPath, false, &st); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.String(), "tools:   2 served") {
		t.Errorf("status does not count the served two:\n%s", st.String())
	}
}
