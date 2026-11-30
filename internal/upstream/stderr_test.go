package upstream

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gettoolhost/toolhost-local/internal/config"
)

// A stdio backend's own words are the difference between "EOF" and a
// fixable mistake. They belong on the connect error — bounded and without
// control characters — not forwarded wholesale to the gateway's stderr.
func TestStdioConnectErrorCarriesStderrTail(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	script := `printf 'first line\nfatal: GITHUB_TOKEN is not set\nwith\a control\n' >&2; exit 1`
	_, err := Connect(ctx, "gh", &config.Backend{
		Transport: "stdio",
		Command:   "/bin/sh",
		Args:      []string{"-c", script},
	}, nil)
	if err == nil {
		t.Fatal("connect succeeded for a backend that exits 1")
	}
	got := err.Error()
	for _, want := range []string{
		`backend "gh": connect:`,
		" — stderr: ",
		"fatal: GITHUB_TOKEN is not set",
		"first line",
		"with control",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("connect error lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"\a", "\x1b", "\r"} {
		if strings.Contains(got, bad) {
			t.Errorf("connect error carries control character %q:\n%q", bad, got)
		}
	}
}

// The capture is a ring, not a pipe of unbounded memory: only the tail is
// kept, and multi-line output collapses to a few readable lines.
func TestStderrRingBoundedAndSanitised(t *testing.T) {
	ring := &stderrRing{}
	if got := ring.tail(); got != "" {
		t.Fatalf("empty ring tail = %q, want empty", got)
	}
	long := strings.Repeat("x", stderrTailBytes+200)
	_, _ = ring.Write([]byte(long + "\n"))
	_, _ = ring.Write([]byte("one\ntwo   spaced\nthree\x00four\nfourth\r\n"))
	got := ring.tail()
	if len(got) > stderrTailBytes {
		t.Fatalf("sanitised tail is %d bytes, cap %d", len(got), stderrTailBytes)
	}
	if strings.Contains(got, strings.Repeat("x", 100)) {
		t.Errorf("tail kept the oversized prefix: %.120q", got)
	}
	for _, bad := range []string{"\x00", "\r", "\n\n"} {
		if strings.Contains(got, bad) {
			t.Errorf("tail carries unsanitised %q: %q", bad, got)
		}
	}
	// Only the last few lines survive; the oversized first line is gone.
	want := "two spaced | threefour | fourth"
	if got != want {
		t.Fatalf("tail = %q, want %q", got, want)
	}
}
