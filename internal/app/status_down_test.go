package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stdio gateway has no listener, so an unreachable HTTP address says
// nothing about whether one is running. Status must not call the setup
// DOWN; it says what it can see and why that is all it can see.
func TestStatusDoesNotCallAStdioSetupDown(t *testing.T) {
	t.Setenv("TOOLHOST_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	cfg := filepath.Join(dir, "toolhost.json")
	body := `{"listen":"127.0.0.1:1","token":"th_fixture","audit_log":"audit.jsonl"}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Status(context.Background(), cfg, false, &out); err != nil {
		t.Fatalf("status: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"no HTTP gateway is answering at http://127.0.0.1:1/mcp",
		"stdio gateway",
		"status can't see",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "says DOWN") || strings.Contains(got, "gateway: DOWN") {
		t.Errorf("status still calls a stdio setup DOWN:\n%s", got)
	}

	// The JSON view scripts read keeps its shape.
	var js bytes.Buffer
	if err := Status(context.Background(), cfg, true, &js); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(js.String(), `"up": false`) || !strings.Contains(js.String(), `"config"`) {
		t.Errorf("status --json shape changed:\n%s", js.String())
	}
}
