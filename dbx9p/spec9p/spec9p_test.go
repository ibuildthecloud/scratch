package spec9p

import (
	"os"
	"path/filepath"
	"testing"
)

// specDir is discobox's reference checkout, beside dbx9p.
const specDir = "../../third_party/discobox/api/openapi"

// TestEveryOperationClassified holds the built-in overlay to discobox's
// documents: every operation is mapped, annotated or excluded, and every
// overlay entry names an operation.
func TestEveryOperationClassified(t *testing.T) {
	if _, err := os.Stat(filepath.Join(specDir, "server.yaml")); err != nil {
		t.Skip("no discobox checkout at", specDir)
	}
	load := func(name string) *Doc {
		d, err := Load(filepath.Join(specDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	server, sandbox, agentOnly := load("server.yaml"), load("sandbox.yaml"), load("sandbox-agent-only.yaml")
	agentOnly.Shared = server
	for _, d := range []*Doc{server, sandbox, agentOnly} {
		if err := d.Index(); err != nil {
			t.Fatal(err)
		}
	}
	ov := DefaultOverlay()
	rs, err := New(server, ov, sandbox, agentOnly).Classify()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rs {
		seen[r.Op.ID] = true
		if r.Class == Unknown {
			t.Errorf("%s %s: unclassified: %s", r.Op.Doc.Name, r.Op.ID, r.Need)
		}
	}
	for id := range ov.Ops {
		if !seen[id] {
			t.Errorf("overlay entry %s names no operation", id)
		}
	}
}

func TestKeyFor(t *testing.T) {
	item := &Schema{Kind: Object, Props: []*Prop{
		{Name: "id", Schema: &Schema{Kind: Scalar, Type: "string"}},
		{Name: "name", Schema: &Schema{Kind: Scalar, Type: "string"}},
		{Name: "slug", Schema: &Schema{Kind: Scalar, Type: "string"}},
	}}
	for param, want := range map[string]string{"sandboxId": "id", "gatewayName": "name", "slug": "slug", "": "id"} {
		if got, _, ok := KeyFor(item, param); !ok || got != want {
			t.Errorf("KeyFor(%q) = %q, %v; want %q", param, got, ok, want)
		}
	}
}

func TestTreePath(t *testing.T) {
	op := &Op{Path: "/projects/{projectId}/sandboxes/{sandboxId}/agent/execs", X: map[string]any{"x-sandbox-agent": true}}
	if got := TreePath(op); got != "projects/{projectId}/sandboxes/{sandboxId}/execs" {
		t.Errorf("forwarded: %s", got)
	}
	op = &Op{Path: "/api/projects/{projectId}/sandboxes/{sandboxId}/execs", X: map[string]any{}}
	if got := TreePath(op); got != "projects/{projectId}/sandboxes/{sandboxId}/execs" {
		t.Errorf("sandbox document: %s", got)
	}
}
