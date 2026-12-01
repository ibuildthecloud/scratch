package spec9p

import (
	"fmt"
	"slices"
	"strings"
)

// Kind is what a schema is, as far as files are concerned.
type Kind int

const (
	Any    Kind = iota // free-form JSON: a file holding JSON
	Scalar             // string, number, integer, boolean: a file
	Object             // a directory of fields
	Array              // lines (of scalars), or a directory of elements
	Map                // additionalProperties: one entry per key
	Union              // oneOf/anyOf: the fields of every variant
	Binary             // bytes: a file holding them
)

func (k Kind) String() string {
	return [...]string{"any", "scalar", "object", "array", "map", "union", "binary"}[k]
}

// Schema is a resolved schema: $ref followed, allOf merged, nullable folded
// into Nullable.
type Schema struct {
	Kind      Kind
	Ref       string // the component it came from, when it came from one
	Type      string // scalar type: string, integer, number, boolean
	Format    string
	Enum      []string
	Nullable  bool
	ReadOnly  bool
	WriteOnly bool
	Desc      string
	Props     []*Prop   // Object (and Union: every variant's, merged)
	Items     *Schema   // Array
	Values    *Schema   // Map; also an Object's additionalProperties
	Variants  []*Schema // Union
	Discrim   string    // Union: discriminator property
	Recursive bool      // refers back to itself; files stop here and use json
	X         map[string]any
}

// Prop is an object's property.
type Prop struct {
	Name     string
	Required bool
	Schema   *Schema
}

// SchemaOrNil is the property's schema, or nil for no property.
func (p *Prop) SchemaOrNil() *Schema {
	if p == nil {
		return nil
	}
	return p.Schema
}

// PropsOrNil are the schema's properties, none for no schema.
func (s *Schema) PropsOrNil() []*Prop {
	if s == nil {
		return nil
	}
	return s.Props
}

// Prop finds a property.
func (s *Schema) Prop(name string) *Prop {
	if s == nil {
		return nil
	}
	for _, p := range s.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// schema resolves raw. Recursion is cut at a component already being
// resolved on the way down.
func (d *Doc) schema(raw any) *Schema {
	if raw == nil {
		return nil
	}
	return d.resolve(raw, map[string]bool{})
}

func (d *Doc) resolve(raw any, seen map[string]bool) *Schema {
	m, _ := raw.(map[string]any)
	if m == nil {
		return &Schema{Kind: Any}
	}
	if ref, ok := m["$ref"].(string); ok {
		name := ref[strings.LastIndex(ref, "/")+1:]
		if seen[ref] {
			return &Schema{Kind: Any, Ref: name, Recursive: true}
		}
		seen[ref] = true
		defer delete(seen, ref)
		target := d.lookup(ref)
		if target == nil {
			return &Schema{Kind: Any, Ref: name, Desc: "unresolved " + ref}
		}
		s := d.resolve(target, seen)
		if s.Ref == "" {
			s.Ref = name
		}
		// Sibling keywords beside $ref (3.1) refine it.
		if desc, ok := m["description"].(string); ok {
			s.Desc = desc
		}
		if n, ok := m["nullable"].(bool); ok && n {
			s.Nullable = true
		}
		return s
	}
	s := &Schema{X: map[string]any{}}
	s.Desc, _ = m["description"].(string)
	s.Format, _ = m["format"].(string)
	s.Nullable, _ = m["nullable"].(bool)
	s.ReadOnly, _ = m["readOnly"].(bool)
	s.WriteOnly, _ = m["writeOnly"].(bool)
	for k, v := range m {
		if strings.HasPrefix(k, "x-") {
			s.X[k] = v
		}
	}
	for _, e := range asList(m["enum"]) {
		s.Enum = append(s.Enum, fmt.Sprint(e))
	}
	typ := typeOf(m["type"], &s.Nullable)

	if all := asList(m["allOf"]); len(all) > 0 {
		merged := &Schema{Kind: Object}
		for _, part := range all {
			p := d.resolve(part, seen)
			mergeInto(merged, p)
		}
		for _, p := range d.objectProps(m, seen) {
			addProp(merged, p)
		}
		merged.Desc = s.Desc
		merged.Nullable = s.Nullable
		merged.X = s.X
		return merged
	}
	variants := asList(m["oneOf"])
	if len(variants) == 0 {
		variants = asList(m["anyOf"])
	}
	if len(variants) > 0 {
		// A oneOf of a type and null is that type, nullable.
		var real []any
		for _, v := range variants {
			if vm, ok := v.(map[string]any); ok && vm["type"] == "null" {
				s.Nullable = true
				continue
			}
			real = append(real, v)
		}
		if len(real) == 1 {
			r := d.resolve(real[0], seen)
			r.Nullable = r.Nullable || s.Nullable
			return r
		}
		s.Kind = Union
		if disc, ok := m["discriminator"].(map[string]any); ok {
			s.Discrim, _ = disc["propertyName"].(string)
		}
		for _, v := range real {
			vs := d.resolve(v, seen)
			s.Variants = append(s.Variants, vs)
			for _, p := range vs.Props {
				if s.Prop(p.Name) == nil {
					// A field of one variant is required of none.
					s.Props = append(s.Props, &Prop{Name: p.Name, Schema: p.Schema})
				}
			}
		}
		for _, p := range d.objectProps(m, seen) {
			addProp(s, p)
		}
		return s
	}

	switch {
	case typ == "object" || typ == "" && (m["properties"] != nil || m["additionalProperties"] != nil):
		s.Props = d.objectProps(m, seen)
		if ap, ok := m["additionalProperties"]; ok {
			if b, isBool := ap.(bool); !isBool || b {
				if isBool {
					s.Values = &Schema{Kind: Any}
				} else {
					s.Values = d.resolve(ap, seen)
				}
			}
		}
		if len(s.Props) == 0 && s.Values != nil {
			s.Kind = Map
		} else if len(s.Props) == 0 && m["additionalProperties"] != false {
			s.Kind = Any // {type: object} with nothing more: free JSON
		} else {
			s.Kind = Object
		}
	case typ == "array":
		s.Kind = Array
		s.Items = d.resolve(m["items"], seen)
	case typ == "string" && s.Format == "binary":
		s.Kind = Binary
		s.Type = typ
	case typ == "string" || typ == "integer" || typ == "number" || typ == "boolean":
		s.Kind = Scalar
		s.Type = typ
	default:
		s.Kind = Any
	}
	return s
}

func (d *Doc) objectProps(m map[string]any, seen map[string]bool) []*Prop {
	props, _ := m["properties"].(map[string]any)
	req := map[string]bool{}
	for _, r := range asList(m["required"]) {
		req[fmt.Sprint(r)] = true
	}
	var out []*Prop
	for _, name := range sortedKeys(props) {
		if name == "$schema" {
			// Huma's link to the body's JSON Schema: not data.
			continue
		}
		out = append(out, &Prop{Name: name, Required: req[name], Schema: d.resolve(props[name], seen)})
	}
	return out
}

func mergeInto(dst, src *Schema) {
	for _, p := range src.Props {
		addProp(dst, p)
	}
	if dst.Values == nil {
		dst.Values = src.Values
	}
	if dst.Ref == "" {
		dst.Ref = src.Ref
	}
}

func addProp(s *Schema, p *Prop) {
	if q := s.Prop(p.Name); q != nil {
		q.Required = q.Required || p.Required
		return
	}
	s.Props = append(s.Props, p)
}

// typeOf reads type, which 3.1 lets be a list such as [string, "null"].
func typeOf(v any, nullable *bool) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var out string
		for _, e := range t {
			if e == "null" {
				*nullable = true
			} else if s, ok := e.(string); ok {
				out = s
			}
		}
		return out
	}
	return ""
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// Name is how a report names a schema: its component, or its kind.
func (s *Schema) Name() string {
	if s == nil {
		return "-"
	}
	if s.Ref != "" {
		return s.Ref
	}
	switch s.Kind {
	case Scalar:
		return s.Type
	case Array:
		return "[]" + s.Items.Name()
	case Map:
		return "map[" + s.Values.Name() + "]"
	}
	return s.Kind.String()
}

// ListOf says whether a response is a listing, and of what: a top-level
// array, or an object whose one array property holds the items (other
// properties, such as observedAt, are the listing's own fields).
func (s *Schema) ListOf() (prop string, item *Schema, ok bool) {
	if s == nil {
		return "", nil, false
	}
	if s.Kind == Array && s.Items != nil && s.Items.Kind == Object {
		return "", s.Items, true
	}
	if s.Kind != Object {
		return "", nil, false
	}
	var arrays []*Prop
	for _, p := range s.Props {
		if p.Schema.Kind == Array && p.Schema.Items != nil && (p.Schema.Items.Kind == Object || p.Schema.Items.Kind == Union) {
			arrays = append(arrays, p)
		}
	}
	if len(arrays) != 1 {
		return "", nil, false
	}
	// Only a wrapper: the array, and a few scalars about the listing.
	for _, p := range s.Props {
		if p != arrays[0] && p.Schema.Kind != Scalar {
			return "", nil, false
		}
	}
	return arrays[0].Name, arrays[0].Schema.Items, true
}

// Records finds the records of a paged listing: like ListOf, but the
// wrapper may hold other arrays (audit's unavailablePools); the records are
// the required array of objects, or the only one whose elements have a key.
func (s *Schema) Records() (prop string, item *Schema, ok bool) {
	if prop, item, ok := s.ListOf(); ok {
		return prop, item, ok
	}
	if s == nil || s.Kind != Object {
		return "", nil, false
	}
	var cands []*Prop
	for _, p := range s.Props {
		if p.Schema.Kind == Array && p.Schema.Items != nil && p.Schema.Items.Kind == Object {
			cands = append(cands, p)
		}
	}
	for _, pick := range []func(*Prop) bool{
		func(p *Prop) bool { return p.Required },
		func(p *Prop) bool { _, _, ok := KeyFor(p.Schema.Items, ""); return ok },
	} {
		var hit []*Prop
		for _, p := range cands {
			if pick(p) {
				hit = append(hit, p)
			}
		}
		if len(hit) == 1 {
			return hit[0].Name, hit[0].Schema.Items, true
		}
	}
	return "", nil, false
}

// FieldKeys are the names that can identify an element, most likely
// first.
var FieldKeys = []string{"id", "name", "slug", "key", "digest"}

// KeyFor picks the field an element is named by: from the item path's
// parameter (sandboxId: id; gatewayName: name; slug: slug), else the first
// of FieldKeys the element has. ok is false when nothing fits.
func KeyFor(item *Schema, param string) (string, string, bool) {
	if item == nil {
		return "", "", false
	}
	if param != "" {
		if item.Prop(param) != nil {
			return param, "the parameter's own field", true
		}
		for _, suf := range []string{"Id", "ID", "Name", "Key"} {
			if base, ok := strings.CutSuffix(param, suf); ok {
				f := strings.ToLower(suf)
				if f == "key" || f == "name" || f == "id" {
					if item.Prop(f) != nil {
						return f, "{" + param + "} names its " + f, true
					}
				}
				if item.Prop(base) != nil {
					return base, "{" + param + "}", true
				}
			}
		}
	}
	for _, k := range FieldKeys {
		if p := item.Prop(k); p != nil && p.Schema.Kind == Scalar {
			return k, "first of " + strings.Join(FieldKeys, ","), true
		}
	}
	return "", "", false
}

// Entry is one file or directory a schema lays out.
type Entry struct {
	Name     string
	Dir      bool
	How      string // file, lines, kv, json, bytes; dir: object, keyed, indexed, union, map
	Writable bool
	Ref      string // an array's or map's element schema, when a component
	Children []*Entry
}

// MaxDepth is how deep objects become directories; below it a field is a
// json file.
const MaxDepth = 4

// Layout lays an object out as files:
//   - a scalar is a file holding its value (an absent or null one is empty)
//   - an array of scalars is lines
//   - a map of scalars is key=value lines (as dbx9p's tags)
//   - an object is a directory of its fields
//   - an array of objects is a directory of elements, named by their key
//     field when they have one, else 0, 1, 2…
//   - a map of objects is a directory with one entry per key
//   - free-form JSON, a recursive schema, or anything deeper than MaxDepth
//     is a file holding JSON
//
// A directory made from a schema always also has a json file, the whole
// value.
func Layout(s *Schema, depth int) []*Entry {
	if s == nil {
		return nil
	}
	var out []*Entry
	for _, p := range s.Props {
		out = append(out, layoutField(p.Name, p.Schema, depth))
	}
	if s.Kind == Object && s.Values != nil {
		out = append(out, &Entry{Name: "*", How: "extra keys: " + layoutField("*", s.Values, depth).How})
	}
	return out
}

func layoutField(name string, s *Schema, depth int) *Entry {
	e := &Entry{Name: name}
	if s.Recursive || depth >= MaxDepth {
		e.How = "json"
		return e
	}
	switch s.Kind {
	case Scalar:
		e.How = "file"
	case Binary:
		e.How = "bytes"
	case Any:
		e.How = "json"
	case Array:
		switch s.Items.Kind {
		case Scalar:
			e.How = "lines"
		case Object, Union:
			e.Dir = true
			e.Ref = s.Items.Ref
			if k, _, ok := KeyFor(s.Items, ""); ok {
				e.How = "keyed by " + k
			} else {
				e.How = "indexed"
			}
			e.Children = Layout(s.Items, depth+1)
		default:
			e.How = "json"
		}
	case Map:
		switch s.Values.Kind {
		case Scalar:
			e.How = "kv"
		case Object, Union:
			e.Dir = true
			e.Ref = s.Values.Ref
			e.How = "map"
			e.Children = Layout(s.Values, depth+1)
		case Array:
			if s.Values.Items != nil && s.Values.Items.Kind == Scalar {
				e.Dir = true
				e.How = "map of lines"
			} else {
				e.How = "json"
			}
		default:
			e.How = "json"
		}
	case Object, Union:
		e.Dir = true
		e.How = "object"
		if s.Kind == Union {
			e.How = "union"
		}
		e.Children = Layout(s, depth+1)
	}
	return e
}

// Summary describes a layout in one line: its files, and its directories
// with how they are named.
func Summary(es []*Entry) string {
	var files, dirs []string
	for _, e := range es {
		switch {
		case e.Dir:
			dirs = append(dirs, e.Name+"/("+e.How+")")
		case e.How == "file":
			files = append(files, e.Name)
		default:
			files = append(files, e.Name+"("+e.How+")")
		}
	}
	slices.Sort(files)
	slices.Sort(dirs)
	out := strings.Join(files, " ")
	if len(dirs) > 0 {
		if out != "" {
			out += " "
		}
		out += strings.Join(dirs, " ")
	}
	return out
}

// Print writes a layout as an indented tree.
func Print(es []*Entry, indent string, w func(string)) {
	for _, e := range es {
		name := e.Name
		if e.Dir {
			name += "/"
		}
		w(fmt.Sprintf("%s%-28s %s", indent, name, e.How))
		Print(e.Children, indent+"  ", w)
	}
}

// Args lays a request body out as ctl arguments: a scalar field is
// name=value; an array of scalars repeats name=; a map of scalars is
// name.KEY=value; a nested object's scalars are parent.child=value; what is
// deeper or free-form takes name=JSON. The whole body can always be given
// as one JSON object instead.
func Args(s *Schema) (args []string, jsonOnly []string) {
	if s == nil {
		return nil, nil
	}
	var walk func(prefix string, s *Schema, depth int)
	walk = func(prefix string, s *Schema, depth int) {
		for _, p := range s.Props {
			name := prefix + p.Name
			req := ""
			if p.Required {
				req = "!"
			}
			switch k := p.Schema.Kind; {
			case k == Scalar:
				v := p.Schema.Type
				if len(p.Schema.Enum) > 0 {
					v = strings.Join(p.Schema.Enum, "|")
				}
				args = append(args, name+req+"="+v)
			case k == Array && p.Schema.Items.Kind == Scalar:
				args = append(args, name+req+"=…")
			case k == Map && p.Schema.Values.Kind == Scalar:
				args = append(args, name+".KEY"+req+"=v")
			case k == Object && depth < 2 && !p.Schema.Recursive:
				walk(name+".", p.Schema, depth+1)
			default:
				args = append(args, name+req+"=JSON")
				jsonOnly = append(jsonOnly, name)
			}
		}
	}
	switch s.Kind {
	case Object, Union:
		walk("", s, 0)
	case Binary:
		args = append(args, "<bytes>")
	default:
		args = append(args, "JSON")
	}
	return args, jsonOnly
}
