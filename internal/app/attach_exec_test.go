package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A package manager's stable entry point is a symlink into a versioned
// directory; client configs and units must name the symlink, not the
// version, so an upgrade doesn't leave them pointing at a removed path.
func TestStableExecutablePrefersSameFileOnPATH(t *testing.T) {
	root := t.TempDir()
	cask := filepath.Join(root, "Caskroom", "toolhost", "0.0.4")
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(cask, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(cask, "toolhost")
	if err := os.WriteFile(real, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(bin, "toolhost")
	if err := os.Symlink(real, linked); err != nil {
		t.Fatal(err)
	}

	if got, want := stableExecutableAt(real, bin), linked; got != want {
		t.Fatalf("stableExecutableAt = %q, want the PATH entry %q", got, want)
	}
	// os.Executable may hand us the symlink it was invoked through.
	if got, want := stableExecutableAt(linked, bin), linked; got != want {
		t.Fatalf("stableExecutableAt(symlink) = %q, want %q", got, want)
	}
}

// A different toolhost on PATH proves nothing; the resolved binary stays.
func TestStableExecutableKeepsResolvedWhenPATHDiffers(t *testing.T) {
	root := t.TempDir()
	cask := filepath.Join(root, "Caskroom", "toolhost", "0.0.4")
	other := filepath.Join(root, "other")
	for _, d := range []string{cask, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	real := filepath.Join(cask, "toolhost")
	if err := os.WriteFile(real, []byte("ours"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "toolhost"), []byte("theirs"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}

	if got := stableExecutableAt(real, other); got != resolved {
		t.Fatalf("stableExecutableAt = %q, want the resolved %q", got, resolved)
	}
}

// Attach recognises an entry written before the fix (the resolved
// Caskroom path) and after it (the PATH entry), so neither is treated as
// a foreign server.
func TestLooksLikeOursAcceptsBothExecutableForms(t *testing.T) {
	for _, command := range []string{
		"/private/tmp/hb-th/Caskroom/toolhost/0.0.4/toolhost",
		"/private/tmp/hb-th/bin/toolhost",
	} {
		entry := map[string]any{
			"command": command,
			"args":    []any{"serve", "--stdio", "-c", "/tmp/toolhost.json"},
		}
		if !looksLikeOurs(entry) {
			t.Errorf("looksLikeOurs rejected our own entry: %+v", entry)
		}
	}
}
