// Package core holds the domain model and the ports that adapters implement.
//
// The MCP protocol's own types (*mcp.Tool, *mcp.CallToolResult,
// json.RawMessage arguments) are the domain vocabulary: this is an MCP
// gateway, so the protocol model IS the model. Adapters translate the world
// into these types; the core never imports transport or storage code.
package core

import (
	"context"
	"encoding/json"
	"runtime/debug"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Version is the single source for what the binary reports to MCP clients.
// Release builds stamp it: -ldflags "-X .../internal/core.Version=X.Y.Z".
// The constant-shaped initial value is deliberate: ldflags -X cannot replace
// a value whose initializer makes a function call.
var Version = ""

func init() {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		info = nil
	}
	Version = resolveVersion(Version, info)
}

// resolveVersion chooses the reported version. A linker-stamped value always
// wins; otherwise module builds know their own version, while a source build
// is honestly development rather than whichever release constant happened to
// be left behind. The short revision is enough to find the commit without
// putting forty hex characters into every MCP handshake.
func resolveVersion(stamped string, info *debug.BuildInfo) string {
	if stamped != "" {
		return stamped
	}
	if info == nil {
		return "dev"
	}
	// go install stamps the module version (v0.0.5 → "0.0.5"). A build in a
	// git checkout gets Go's pseudo-version, such as 0.0.6-0.<time>-<rev>,
	// which sorts after the last tag and names the commit (+dirty if edited).
	if version := info.Main.Version; version != "" && version != "(devel)" {
		return strings.TrimPrefix(version, "v")
	}
	for _, setting := range info.Settings {
		if setting.Key != "vcs.revision" || setting.Value == "" {
			continue
		}
		revision := setting.Value
		if len(revision) > 7 {
			revision = revision[:7]
		}
		return "dev+" + revision
	}
	return "dev"
}

// Upstream is one connected backend MCP server — the driven port every
// backend adapter implements.
type Upstream interface {
	// Namespace is the backend's short lowercase name ("fs", "github").
	Namespace() string
	// Tools is the discovered inventory, original upstream names.
	Tools() []*mcp.Tool
	// Call invokes one discovered tool by its ORIGINAL name.
	Call(ctx context.Context, tool string, args json.RawMessage) (*mcp.CallToolResult, error)
	// Close releases the session (subprocess or HTTP connection).
	Close() error
}

// ToolInfo is one catalog entry — a discovered tool plus its governance
// state, as reported by the gateway's own gateway__* verbs.
type ToolInfo struct {
	Qualified   string `json:"qualified"`
	Description string `json:"description,omitempty"`
	Approved    bool   `json:"approved"`
	Enabled     bool   `json:"enabled"`
	// Requested marks an agent-filed approval request still waiting on a
	// human — visible so the agent knows it already asked.
	Requested bool `json:"requested,omitempty"`
	// Drifted marks an approved tool whose upstream schema no longer
	// matches the schema hash recorded at approve time — the approval
	// lapsed; re-approving pins the new schema.
	Drifted bool `json:"drifted,omitempty"`
	// Denied marks a petition a human refused — the agent sees the verdict
	// rather than re-asking into a silent wall.
	Denied       bool   `json:"denied,omitempty"`
	DeniedReason string `json:"denied_reason,omitempty"`
}

// ServerSpec is an agent-proposed backend — the petition payload
// gateway__request files for a human to materialize into config.
// Topology only, never credentials: a proposal can't smuggle secrets
// into the envelope.
type ServerSpec struct {
	Name      string   `json:"name"`
	Transport string   `json:"transport"` // "stdio" | "http"
	URL       string   `json:"url,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
}

// Event is one governed action's evidence — the driven audit port.
type Event struct {
	TS      time.Time `json:"ts"`
	Kind    string    `json:"kind"` // tool_call | auth_failed | backend_error | reload
	Backend string    `json:"backend,omitempty"`
	Tool    string    `json:"tool,omitempty"`
	MS      int64     `json:"ms,omitempty"`
	Err     string    `json:"err,omitempty"`
	Remote  string    `json:"remote,omitempty"`
}

// AuditSink receives every Event (driven port). Implementations must not
// block the call path meaningfully — append-and-go.
type AuditSink interface {
	Record(Event)
}

// Event kinds.
const (
	EventToolCall      = "tool_call"
	EventAuthFailed    = "auth_failed"
	EventBackendError  = "backend_error"
	EventBackendUp     = "backend_up"
	EventToolForbidden = "tool_forbidden"
	EventSchemaDrift   = "schema_drift"
	EventReload        = "reload"
	EventGovern        = "govern"
)
