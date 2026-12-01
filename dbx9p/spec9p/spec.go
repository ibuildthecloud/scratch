// Package spec9p reads discobox's OpenAPI documents and decides, for every
// operation, how a 9P file tree serves it: which directory, file or ctl verb
// it becomes, from REST conventions, or from an x-9p annotation where the
// conventions cannot decide.
//
// It has no dependency on the rest of dbx9p (only on a YAML parser), so it
// can move into discobox as a package. Today cmd/spec9p prints its
// classification; the runtime will build its router from the same Routes.
package spec9p

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Methods are the HTTP methods an operation can have, in the order they are
// reported.
var Methods = []string{"get", "put", "post", "patch", "delete"}

// Doc is one OpenAPI document.
type Doc struct {
	Name string // file name: server.yaml
	Root map[string]any
	Ops  []*Op
	// Shared supplies components a document only refers to, as
	// sandbox-agent-only.yaml takes its shared components from server.yaml.
	Shared *Doc
}

// Op is one operation.
type Op struct {
	Doc      *Doc
	Method   string // lower case
	Path     string // template, as the document writes it
	ID       string
	Summary  string
	Desc     string
	Raw      map[string]any
	Params   []Param
	Body     *Body // request body, or nil
	Response *Body // the success response (lowest 2xx/101), or nil
	Status   string
	X        map[string]any // x-* extensions on the operation
}

// Param is one parameter.
type Param struct {
	Name     string
	In       string // path, query, header
	Required bool
	Desc     string
	Schema   *Schema
}

// Body is a request or response body.
type Body struct {
	Type   string // media type; "" when there is no content
	Types  []string
	Schema *Schema
}

// Load reads a document.
func Load(path string) (*Doc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return LoadBytes(filepath.Base(path), b)
}

// LoadBytes reads a document from its YAML (or JSON) text; name is what
// reports call it.
func LoadBytes(name string, b []byte) (*Doc, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(b, &n); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	root, ok := plain(&n).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: not a YAML mapping", name)
	}
	return &Doc{Name: name, Root: root}, nil
}

// Version is the document's info.version.
func (d *Doc) Version() string {
	info, _ := d.Root["info"].(map[string]any)
	v, _ := info["version"].(string)
	return v
}

// Index builds Ops. It is separate from Load so that Shared can be set
// first.
func (d *Doc) Index() error {
	paths, _ := d.Root["paths"].(map[string]any)
	if len(paths) == 0 {
		return fmt.Errorf("%s: no paths", d.Name)
	}
	for _, p := range sortedKeys(paths) {
		item, _ := paths[p].(map[string]any)
		var shared []any
		if ps, ok := item["parameters"].([]any); ok {
			shared = ps
		}
		for _, m := range Methods {
			raw, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			op := &Op{Doc: d, Method: m, Path: p, Raw: raw, X: map[string]any{}}
			op.ID, _ = raw["operationId"].(string)
			op.Summary, _ = raw["summary"].(string)
			op.Desc, _ = raw["description"].(string)
			if op.ID == "" {
				return fmt.Errorf("%s: %s %s has no operationId", d.Name, m, p)
			}
			for k, v := range raw {
				if strings.HasPrefix(k, "x-") {
					op.X[k] = v
				}
			}
			ps, _ := raw["parameters"].([]any)
			for _, pv := range append(slices.Clone(shared), ps...) {
				pm, _ := d.deref(pv).(map[string]any)
				if pm == nil {
					continue
				}
				prm := Param{}
				prm.Name, _ = pm["name"].(string)
				prm.In, _ = pm["in"].(string)
				prm.Required, _ = pm["required"].(bool)
				prm.Desc, _ = pm["description"].(string)
				prm.Schema = d.schema(pm["schema"])
				op.Params = append(op.Params, prm)
			}
			if rb, ok := d.deref(raw["requestBody"]).(map[string]any); ok {
				op.Body = d.body(rb)
			}
			op.Status, op.Response = d.success(raw["responses"])
			d.Ops = append(d.Ops, op)
		}
	}
	return nil
}

func (d *Doc) body(m map[string]any) *Body {
	b := &Body{}
	content, _ := m["content"].(map[string]any)
	for _, t := range sortedKeys(content) {
		b.Types = append(b.Types, t)
	}
	// Prefer JSON when several are offered.
	for _, t := range b.Types {
		if b.Type == "" || isJSON(t) && !isJSON(b.Type) {
			b.Type = t
		}
	}
	if b.Type != "" {
		mt, _ := content[b.Type].(map[string]any)
		b.Schema = d.schema(mt["schema"])
	}
	return b
}

// success picks the response the operation answers when it works: 101, or
// the lowest 2xx.
func (d *Doc) success(v any) (string, *Body) {
	rs, _ := v.(map[string]any)
	var codes []string
	for k := range rs {
		if k == "101" || strings.HasPrefix(k, "2") {
			codes = append(codes, k)
		}
	}
	sort.Strings(codes)
	if len(codes) == 0 {
		return "", nil
	}
	r, _ := d.deref(rs[codes[0]]).(map[string]any)
	if r == nil {
		return codes[0], &Body{}
	}
	return codes[0], d.body(r)
}

func isJSON(t string) bool { return t == "application/json" || strings.HasSuffix(t, "+json") }

// deref follows a $ref until it reaches a value.
func (d *Doc) deref(v any) any {
	for range 32 {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			return v
		}
		v = d.lookup(ref)
	}
	return nil
}

// lookup finds a local reference, '#/components/schemas/Name', in this
// document or the one it shares components with.
func (d *Doc) lookup(ref string) any {
	parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
	for doc := d; doc != nil; doc = doc.Shared {
		var cur any = doc.Root
		for _, p := range parts {
			m, ok := cur.(map[string]any)
			if !ok {
				cur = nil
				break
			}
			cur = m[strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")]
		}
		if cur != nil {
			return cur
		}
	}
	return nil
}

// plain turns a YAML node into maps with string keys (response codes are
// integers in YAML), slices and scalars.
func plain(n *yaml.Node) any {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil
		}
		return plain(n.Content[0])
	case yaml.MappingNode:
		m := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			m[n.Content[i].Value] = plain(n.Content[i+1])
		}
		return m
	case yaml.SequenceNode:
		s := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			s = append(s, plain(c))
		}
		return s
	case yaml.AliasNode:
		return plain(n.Alias)
	case yaml.ScalarNode:
		var v any
		if err := n.Decode(&v); err != nil {
			return n.Value
		}
		return v
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Component resolves a schema component by name, or nil.
func (d *Doc) Component(name string) *Schema {
	if d.lookup("#/components/schemas/"+name) == nil {
		return nil
	}
	return d.schema(map[string]any{"$ref": "#/components/schemas/" + name})
}

// PathParams are the operation's path parameters, in path order.
func (o *Op) PathParams() []string {
	var ps []string
	for _, s := range Segments(o.Path) {
		if IsParam(s) {
			ps = append(ps, strings.Trim(s, "{}"))
		}
	}
	return ps
}

// Query are its query parameters.
func (o *Op) Query() []Param {
	var q []Param
	for _, p := range o.Params {
		if p.In == "query" {
			q = append(q, p)
		}
	}
	return q
}

// Segments splits a path template.
func Segments(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
}

// IsParam says whether a segment is a {param}.
func IsParam(s string) bool { return strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") }

// String names the operation the way reports do.
func (o *Op) String() string { return strings.ToUpper(o.Method) + " " + o.Path }
