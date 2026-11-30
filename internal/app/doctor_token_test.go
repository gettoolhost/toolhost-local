package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stdio needs no token: the bearer only gates the HTTP front door. An
// empty token is information, not a failed check — and never a raw nil.
func TestDoctorEmptyTokenIsInformational(t *testing.T) {
	t.Setenv("TOOLHOST_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	cfg := filepath.Join(dir, "toolhost.json")
	if err := os.WriteFile(cfg, []byte(`{"listen":"127.0.0.1:1","audit_log":"audit.jsonl"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Doctor(context.Background(), cfg, &out); err != nil {
		t.Fatalf("doctor failed a stdio-only setup: %v\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "- no gateway token — only the HTTP front door needs one") {
		t.Errorf("doctor lacks the informational token line:\n%s", got)
	}
	if strings.Contains(got, "<nil>") {
		t.Errorf("doctor printed a raw nil:\n%s", got)
	}
	if !strings.Contains(got, "all checks passed") {
		t.Errorf("doctor did not pass:\n%s", got)
	}
}

// An env: reference that resolves to nothing is a real failure, and the
// line carries the resolver's error rather than <nil>.
func TestDoctorUnresolvedTokenEnvFails(t *testing.T) {
	t.Setenv("TOOLHOST_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TH_DOCTOR_MISSING_TOKEN", "")
	dir := t.TempDir()
	cfg := filepath.Join(dir, "toolhost.json")
	if err := os.WriteFile(cfg, []byte(`{"listen":"127.0.0.1:1","token":"env:TH_DOCTOR_MISSING_TOKEN","audit_log":"audit.jsonl"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Doctor(context.Background(), cfg, &out); err == nil {
		t.Fatalf("doctor passed a token whose env: reference doesn't resolve:\n%s", out.String())
	}
	got := out.String()
	if !strings.Contains(got, "✗ gateway token:") || !strings.Contains(got, "TH_DOCTOR_MISSING_TOKEN") {
		t.Errorf("doctor lacks the real resolution error:\n%s", got)
	}
	if strings.Contains(got, "<nil>") {
		t.Errorf("doctor printed a raw nil:\n%s", got)
	}
}
