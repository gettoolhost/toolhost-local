package core

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The front door passes schemas straight to go-sdk's AddTool, which panics
// on shapes the MCP client does not filter out of tools/list. Those tools
// are unregistrable, so Resolve must skip them per-tool — fail closed, but
// never darken the backend's good tools.
func TestResolveSkipsUnregistrableSchemas(t *testing.T) {
	badAnnotation := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"payload": map[string]any{"type": "object", "x-mcp-header": "X-Payload"},
		},
	}
	up := &stub{ns: "fs", tools: []*mcp.Tool{
		tool("ok"),
		{Name: "noschema"},
		{Name: "wrongtype", InputSchema: map[string]any{"type": "string"}},
		{Name: "scalar", InputSchema: "not a schema object"},
		{Name: "badinput", InputSchema: map[string]any{"type": "object", "bad": func() {}}},
		{Name: "badoutput", InputSchema: map[string]any{"type": "object"}, OutputSchema: map[string]any{"bad": func() {}}},
		{Name: "badheader", InputSchema: badAnnotation},
	}}
	approved := map[string]bool{}
	for _, tool := range up.tools {
		approved["fs__"+tool.Name] = true
	}

	res, err := Resolve([]Upstream{up}, approved, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := qualifiedNames(res); len(got) != 1 || got[0] != "fs__ok" {
		t.Fatalf("unregistrable schemas must leave only fs__ok, got %v", got)
	}
	if len(res.Skipped) != 6 {
		t.Fatalf("want 6 skipped tools, got %+v", res.Skipped)
	}
	for _, skip := range res.Skipped {
		if skip.Backend != "fs" || skip.Qualified != "fs__"+skip.Tool || skip.Reason == "" {
			t.Fatalf("schema skip lacks evidence: %+v", skip)
		}
		if !strings.Contains(skip.Reason, "schema") && !strings.Contains(skip.Reason, "annotations") {
			t.Fatalf("schema skip reason should name the contract problem: %+v", skip)
		}
	}
}

// The SDK's JSON reader is case-sensitive and depth-bounded. Since Resolve
// is mirroring registration exactly, a differently-cased extension key is
// not an x-mcp-header annotation, while a schema deeper than the SDK's
// reader accepts is unregistrable rather than a gateway crash.
func TestResolveMatchesSDKSchemaDecodingLimits(t *testing.T) {
	caseVariant := tool("casevariant")
	caseVariant.InputSchema = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"payload": map[string]any{"type": "object", "X-MCP-HEADER": "X-Payload"},
		},
	}
	up := &stub{ns: "fs", tools: []*mcp.Tool{caseVariant}}
	res, err := Resolve([]Upstream{up}, map[string]bool{"fs__casevariant": true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 {
		t.Fatalf("case-variant extension key is not an SDK annotation and must not skip the tool: %+v", res.Skipped)
	}

	deep := map[string]any{"type": "object"}
	cur := deep
	for i := 0; i < 1001; i++ {
		child := map[string]any{"type": "object"}
		cur["properties"] = map[string]any{"nested": child}
		cur = child
	}
	up = &stub{ns: "fs", tools: []*mcp.Tool{{Name: "deep", InputSchema: deep}}}
	res, err = Resolve([]Upstream{up}, map[string]bool{"fs__deep": true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 0 || len(res.Skipped) != 1 {
		t.Fatalf("schema past the SDK's decode depth must be skipped, got tools=%v skipped=%+v", qualifiedNames(res), res.Skipped)
	}
}
