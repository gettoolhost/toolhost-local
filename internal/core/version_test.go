package core

import (
	"runtime/debug"
	"testing"
)

func buildInfo(version, revision string) *debug.BuildInfo {
	info := &debug.BuildInfo{Main: debug.Module{Version: version}}
	if revision != "" {
		info.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: revision}}
	}
	return info
}

// Release binaries are stamped by ldflags; source and go-install binaries
// are not. The fallback must therefore describe the build that actually
// produced the binary instead of freezing at the last hand-edited constant.
func TestResolveVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stamped string
		info    *debug.BuildInfo
		want    string
	}{
		{"ldflags wins", "0.0.5", buildInfo("v9.9.9", ""), "0.0.5"},
		{"module version strips v", "", buildInfo("v0.0.5", ""), "0.0.5"},
		{"bare module version", "", buildInfo("0.0.5", ""), "0.0.5"},
		{"devel carries short revision", "", buildInfo("(devel)", "abcdef1234567890"), "dev+abcdef1"},
		{"empty version carries short revision", "", buildInfo("", "abcdef1234567890"), "dev+abcdef1"},
		{"devel without revision", "", buildInfo("(devel)", ""), "dev"},
		{"missing build info", "", nil, "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveVersion(tc.stamped, tc.info); got != tc.want {
				t.Fatalf("resolveVersion(%q, %+v) = %q, want %q", tc.stamped, tc.info, got, tc.want)
			}
		})
	}
}
