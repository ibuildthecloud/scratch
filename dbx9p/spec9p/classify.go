package spec9p

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Class is how an operation is mapped.
type Class string

const (
	Convention Class = "convention" // the REST conventions decide it alone
	Annotated  Class = "annotated"  // it needs an x-9p annotation
	Excluded   Class = "excluded"   // it is deliberately not in the tree
	Alias      Class = "alias"      // another document's operation, reached through that one
	Unknown    Class = "UNCLASSIFIED"
)

// Form is what an operation becomes in the tree.
type Form string

const (
	FDir    Form = "dir"    // a listing: a directory, one entry per element
	FNode   Form = "node"   // an item or singleton: one file per field, plus json
	FLog    Form = "log"    // a paged, time-ordered listing: a file of JSON lines
	FFile   Form = "file"   // non-JSON content: a read-only file
	FQuery  Form = "query"  // write arguments, read the answer, on one open
	FStream Form = "stream" // a long-lived response: a file read as it arrives
	FNew    Form = "new"    // create: ctl new k=v… on the collection
	FVerb   Form = "verb"   // ctl VERB k=v… on a node
	FFields Form = "fields" // the node's field files become writable
	FPut    Form = "put"    // replace: ctl put k=v… (and new KEY k=v… on the collection)
	FDelete Form = "delete" // ctl delete on the item
	FFlag   Form = "flag"   // a boolean set by PUT and cleared by DELETE
	FWrite  Form = "write"  // a write-only file; each write is one request
	FTree   Form = "tree"   // one role in a path-addressed mirror
	FLive   Form = "live"   // an event stream that keeps a collection current
	FNone   Form = ""
)

// Route is an operation's classification: where it is in the tree and how.
type Route struct {
	Op     *Op
	Class  Class
	Form   Form
	Rule   string // the convention that decided, or why one could not
	Dir    string // the node's directory, from the server's root: projects/{projectId}/…
	File   string // the file or directory name within Dir, when it is one
	Verb   string // the ctl verb, when it is one
	Args   []string
	Key    string // a listing's entry key field
	Layout []*Entry
	Annot  *Annot
	Need   string // why the conventions cannot decide alone
	Notes  []string
	Target *Op // Alias: the operation it is reached through
}

// Where is the route's place, as one string.
func (r *Route) Where() string {
	dir := r.Dir
	switch r.Form {
	case FVerb, FNew, FPut, FDelete:
		return join(dir, "ctl") + " " + r.Verb
	case FTree:
		return join(dir, "…") + " (" + r.Verb + ")"
	case FFlag:
		if r.Verb != "" {
			return join(dir, "ctl") + " " + r.Verb + " on|off"
		}
		return join(dir, r.File) + " (true|false)"
	case FDir, FNode:
		if r.File != "" {
			return join(dir, r.File) + "/"
		}
		return dir + "/"
	}
	if r.File != "" {
		return join(dir, r.File)
	}
	return dir + "/"
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "/" + b
}

// Reserved are the names every directory may have of its own.
var Reserved = []string{"ctl", "events", "json", "sync"}

// PagingParams mark a listing that is a log: read by time or cursor, never
// whole.
var PagingParams = []string{"limit", "after", "since", "until", "cursor", "before"}

// Classifier classifies a set of documents. The first is the server's;
// the others are reached through it.
type Classifier struct {
	Server  *Doc
	Others  []*Doc
	Overlay *Overlay
	// byPath is the server's operations by tree path and method.
	byPath map[string]map[string]*Op
	routes map[*Op]*Route
}

// New prepares a classifier.
func New(server *Doc, overlay *Overlay, others ...*Doc) *Classifier {
	if overlay == nil {
		overlay = &Overlay{Ops: map[string]*Annot{}}
	}
	c := &Classifier{Server: server, Others: others, Overlay: overlay, byPath: map[string]map[string]*Op{}, routes: map[*Op]*Route{}}
	for _, op := range server.Ops {
		p := TreePath(op)
		if c.byPath[p] == nil {
			c.byPath[p] = map[string]*Op{}
		}
		c.byPath[p][op.Method] = op
	}
	return c
}

// TreePath is the operation's path as the tree sees it. A server operation
// the server forwards to the sandbox agent (x-sandbox-agent) loses its
// agent/ segment, as gensandboxopenapi takes it off for sandbox.yaml, so
// that both documents name the same place. A sandbox document's /api prefix
// goes too.
func TreePath(op *Op) string {
	p := strings.TrimPrefix(op.Path, "/api/")
	p = strings.TrimPrefix(p, "/")
	if op.X["x-sandbox-agent"] == true {
		p = strings.Replace(p, "/sandboxes/{sandboxId}/agent/", "/sandboxes/{sandboxId}/", 1)
	}
	return p
}

func parent(p string) (string, string) {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "", p
	}
	return p[:i], p[i+1:]
}

// Annotation is the operation's x-9p: the document's own, else the
// overlay's.
func (c *Classifier) Annotation(op *Op) (*Annot, error) {
	if v, ok := op.X["x-9p"]; ok {
		return annotFrom(v)
	}
	return c.Overlay.Ops[op.ID], nil
}

// Classify classifies every operation of every document.
func (c *Classifier) Classify() ([]*Route, error) {
	var out []*Route
	for _, d := range append([]*Doc{c.Server}, c.Others...) {
		for _, op := range d.Ops {
			r, err := c.route(op)
			if err != nil {
				return nil, err
			}
			c.routes[op] = r
			out = append(out, r)
		}
	}
	c.conflicts(out)
	return out, nil
}

func (c *Classifier) route(op *Op) (*Route, error) {
	a, err := c.Annotation(op)
	if err != nil {
		return nil, fmt.Errorf("%s: x-9p: %w", op.ID, err)
	}
	r := &Route{Op: op, Annot: a}
	if a != nil && a.Exclude != "" {
		r.Class, r.Rule = Excluded, a.Exclude
		r.Dir = TreePath(op)
		return r, nil
	}
	// An operation that takes its own Authorization header authenticates
	// as something other than the person: the pool agent, a worker. api
	// serve replaces that header with the person's token, so the server
	// would refuse it, and what it would say (a pool's report) is not a
	// person's to say.
	for _, p := range op.Params {
		if p.In == "header" && strings.EqualFold(p.Name, "Authorization") {
			r.Class, r.Dir = Excluded, TreePath(op)
			r.Rule = "machine-to-machine: authenticates with " + strings.TrimSuffix(cmpOr(p.Desc, "its own Authorization"), ".") + ", which api serve replaces with the person's token"
			if a != nil {
				r.Rule += "; " + a.Note
			}
			return r, nil
		}
	}
	if op.Doc != c.Server {
		if t := c.byPath[TreePath(op)][op.Method]; t != nil {
			r.Class, r.Target = Alias, t
			r.Dir = TreePath(op)
			r.Rule = "the server forwards " + t.ID + " to the agent; the tree reaches it there"
			return r, nil
		}
	}
	c.convention(r)
	if a != nil {
		c.annotate(r, a)
		r.Class = Annotated
		if r.Need != "" {
			r.Class = Unknown
		}
		return r, nil
	}
	if r.Need != "" || r.Form == FNone {
		r.Class = Unknown
		return r, nil
	}
	r.Class = Convention
	return r, nil
}

// convention applies the REST conventions. It sets Form, or Need when they
// cannot decide.
func (c *Classifier) convention(r *Route) {
	op := r.Op
	p := TreePath(op)
	dir, last := parent(p)
	resp := op.Response
	switch op.Method {
	case "get":
		c.get(r, p, dir, last, resp)
	case "post":
		c.post(r, p, dir, last)
	case "patch":
		c.patch(r, p, dir, last)
	case "put":
		c.put(r, p, dir, last)
	case "delete":
		c.del(r, p, dir, last)
	}
	c.entries(r, p)
}

func (c *Classifier) get(r *Route, p, dir, last string, resp *Body) {
	op := r.Op
	if resp == nil {
		r.Need = "no success response"
		return
	}
	if r.Op.Status == "101" {
		r.Dir, r.File = dir, last
		r.Form = FStream
		r.Need = "a websocket (101): its frames need a codec (stream)"
		return
	}
	required := requiredQuery(op)
	switch t := resp.Type; {
	case t == "text/event-stream":
		r.Dir, r.File, r.Form = dir, last, FStream
		r.Rule = "text/event-stream: a file read as the stream arrives, its SSE as text"
		if slices.Contains(Reserved, last) {
			r.Need = "an event stream named " + last + ", a name every directory has: needs name, and live if it keeps a collection current"
		}
		return
	case t != "" && !isJSON(t):
		r.Dir, r.File = dir, last
		if len(required) > 0 {
			r.Form = FQuery
			r.Rule = t + " with required " + strings.Join(required, ",") + ": a query file"
		} else {
			r.Form = FFile
			r.Rule = t + ": a read-only file"
		}
		return
	case t == "":
		r.Need = "a GET with no content"
		return
	}
	s := resp.Schema
	if len(required) > 0 {
		r.Dir, r.File, r.Form = dir, last, FQuery
		r.Rule = "GET with required query " + strings.Join(required, ",") + ": a query file (write them, read the answer)"
		r.Layout = Layout(s, 0)
		return
	}
	if paging := pagingQuery(op); len(paging) > 0 {
		if prop, item, ok := s.Records(); ok {
			r.Dir, r.File, r.Form = dir, last, FLog
			r.Rule = "a listing paged by " + strings.Join(paging, ",") + ": a log file, one JSON " + item.Name() + " per line (" + s.Name() + "." + prop + ")"
			for _, q := range s.Props {
				if q.Name != prop {
					r.Notes = append(r.Notes, "wrapper field "+q.Name+" is a last line, # "+q.Name+"=JSON")
				}
			}
			r.Layout = Layout(item, 0)
			return
		}
	}
	if prop, item, ok := s.ListOf(); ok {
		r.Dir, r.File, r.Form = dir, last, FDir
		param := c.itemParam(p)
		k, why, ok := KeyFor(item, param)
		if !ok {
			r.Need = "a listing of " + item.Name() + " with no id, name or key field"
		}
		r.Key = k
		r.Rule = "listing (" + s.Name() + "." + prop + "): a directory keyed by " + k + " (" + why + ")"
		if param == "" {
			r.Notes = append(r.Notes, "no item GET: entries hold what the listing says")
		}
		if opt := optionalQuery(op); len(opt) > 0 {
			r.Notes = append(r.Notes, "filters "+strings.Join(opt, ",")+" unused: the directory is the whole listing")
		}
		for _, q := range s.Props {
			if q.Name != prop {
				r.Notes = append(r.Notes, "listing field "+q.Name+" is a file of the directory")
			}
		}
		r.Layout = Layout(item, 1)
		return
	}
	r.Layout = Layout(s, 0)
	r.Form = FNode
	if IsParam(last) {
		r.Dir = p
		r.Rule = "item GET: one file per field (" + s.Name() + ")"
	} else {
		r.Dir, r.File = dir, last
		r.Rule = "singleton GET: a directory of " + s.Name() + "'s fields"
	}
	if s.Kind != Object && s.Kind != Union {
		r.Rule = "GET of " + s.Kind.String() + " " + s.Name() + ": a file"
		r.Form = FFile
		r.Layout = nil
	}
}

func (c *Classifier) post(r *Route, p, dir, last string) {
	op := r.Op
	if c.isCollection(p) {
		r.Form, r.Dir, r.Verb = FNew, p, "new"
		r.Args, _ = Args(bodySchema(op))
		r.Args = append(r.Args, queryArgs(op)...)
		r.Rule = "POST to a collection: ctl new; reading ctl back gives the new entry's name"
		return
	}
	if op.Body != nil && op.Body.Type != "" && !isJSON(op.Body.Type) {
		r.Form, r.Dir, r.File = FQuery, dir, last
		r.Need = "a POST of " + op.Body.Type + ": bytes in, so not a ctl line"
		return
	}
	if IsParam(last) {
		r.Need = "a POST to an item"
		return
	}
	r.Form, r.Dir, r.Verb = FVerb, dir, last
	r.Args, _ = Args(bodySchema(op))
	r.Args = append(r.Args, queryArgs(op)...)
	r.Rule = "POST …/" + last + ": ctl verb on its parent"
	if c.byPath[dir]["get"] == nil && !IsParam(lastSeg(dir)) && c.byPath[p]["get"] == nil {
		r.Notes = append(r.Notes, dir+" has no GET: a plain directory holding ctl")
	}
}

func (c *Classifier) patch(r *Route, p, dir, last string) {
	r.Form = FFields
	r.Args, _ = Args(bodySchema(r.Op))
	if IsParam(last) || c.byPath[p]["get"] != nil {
		r.Dir = p
		r.Rule = "PATCH: the request's fields are writable files of the node"
	} else {
		// PATCH …/meta, with no GET of its own: the parent item's meta.
		r.Dir = p
		ps := c.itemSchema(dir)
		if f := ps.Prop(last); f != nil && (f.Schema.Kind == Object) {
			r.Rule = "PATCH …/" + last + ": the parent's " + last + "/ field files become writable"
		} else {
			r.Rule = "PATCH …/" + last + " (no GET): a directory of write-only fields"
		}
	}
	target := c.itemSchema(p)
	if target == nil {
		target = c.itemSchema(dir).Prop(last).SchemaOrNil()
	}
	var inPlace, writeOnly []string
	for _, f := range bodySchema(r.Op).PropsOrNil() {
		if target.Prop(f.Name) != nil {
			inPlace = append(inPlace, f.Name)
		} else {
			writeOnly = append(writeOnly, f.Name)
		}
	}
	if len(inPlace) > 0 {
		r.Notes = append(r.Notes, "writable in place: "+strings.Join(inPlace, " "))
	}
	if len(writeOnly) > 0 {
		r.Notes = append(r.Notes, "write-only (no field of that name to read): "+strings.Join(writeOnly, " "))
	}
	r.Notes = append(r.Notes, "a write to a field file sends {field: value}; the json file takes a whole patch")
}

func (c *Classifier) put(r *Route, p, dir, last string) {
	op := r.Op
	if op.Body != nil && op.Body.Type != "" && !isJSON(op.Body.Type) {
		r.Form, r.Dir, r.File = FWrite, dir, last
		r.Need = "a PUT of " + op.Body.Type + ": bytes in"
		return
	}
	if op.Body == nil || op.Body.Schema == nil {
		// PUT …/default with no body: a flag on its parent.
		r.Form, r.Dir, r.File = FFlag, dir, last
		del := c.byPath[p]["delete"] != nil
		field := c.flagField(dir, last)
		switch {
		case field != "" && del:
			r.Rule = "PUT/DELETE …/" + last + ": the parent's " + field + " file is writable (true PUTs, false DELETEs)"
		case field != "":
			r.Rule = "PUT …/" + last + " (no DELETE): writing true to " + field + " PUTs; false is refused"
		case del:
			r.Rule = "PUT/DELETE …/" + last + ": ctl " + last + " on|off"
		default:
			r.Rule = "PUT …/" + last + " with no body: ctl " + last
		}
		if field != "" {
			r.File = field
		} else {
			r.File, r.Verb = "", last
		}
		return
	}
	r.Form, r.Verb = FPut, "put"
	r.Args, _ = Args(bodySchema(op))
	r.Dir = p
	if IsParam(last) {
		if c.byPath[dir]["post"] == nil {
			r.Rule = "PUT on an item (create or replace): ctl put on the item, and ctl new KEY on " + lastSeg(dir) + "/"
		} else {
			r.Rule = "PUT on an item: ctl put k=v… sends them as the PUT's body"
		}
	} else {
		r.Rule = "PUT on a singleton: ctl put k=v… sends them as the PUT's body"
	}
}

func (c *Classifier) del(r *Route, p, dir, last string) {
	if IsParam(last) {
		r.Form, r.Dir, r.Verb = FDelete, p, "delete"
		r.Rule = "DELETE on an item: ctl delete (never Tremove)"
		return
	}
	if c.byPath[p]["put"] != nil {
		r.Form, r.Dir = FFlag, dir
		if field := c.flagField(dir, last); field != "" {
			r.File = field
			r.Rule = "DELETE …/" + last + " beside its PUT: writing false to " + field
		} else {
			r.Verb = last
			r.Rule = "DELETE …/" + last + " beside its PUT: ctl " + last + " off"
		}
		return
	}
	r.Form, r.Dir, r.Verb = FVerb, dir, "delete-"+last
	r.Rule = "DELETE …/" + last + ": ctl delete-" + last
}

// entries notes where each {param} on the way to the operation gets its
// entries from, when no listing gives them.
func (c *Classifier) entries(r *Route, p string) {
	segs := Segments(p)
	for i, s := range segs {
		if !IsParam(s) || i == 0 {
			continue
		}
		coll := strings.Join(segs[:i], "/")
		if g := c.byPath[coll]["get"]; g != nil {
			if _, _, ok := g.Response.SchemaOrNil().ListOf(); ok {
				continue
			}
		}
		up, name := parent(coll)
		if f := c.itemSchema(up).Prop(name); f != nil {
			if r.Annot == nil || r.Annot.From == "" {
				r.Notes = append(r.Notes, name+"/"+s+" entries come from the parent's "+name+" field")
			}
			continue
		}
		if r.Annot == nil || r.Annot.From == "" {
			r.Notes = append(r.Notes, name+"/"+s+": no listing; entries exist when walked to by name")
		}
	}
}

func (b *Body) SchemaOrNil() *Schema {
	if b == nil {
		return nil
	}
	return b.Schema
}

// isCollection says whether p is a listing, or has items below it.
func (c *Classifier) isCollection(p string) bool {
	if g := c.byPath[p]["get"]; g != nil {
		if _, _, ok := g.Response.SchemaOrNil().ListOf(); ok {
			return true
		}
	}
	return c.itemParam(p) != ""
}

// itemParam is the parameter of the item path below p, p/{param}.
func (c *Classifier) itemParam(p string) string {
	for q := range c.byPath {
		if d, l := parent(q); d == p && IsParam(l) {
			return strings.Trim(l, "{}")
		}
	}
	return ""
}

// itemSchema is what a GET of p answers, or the element of its parent's
// listing when p is an item with no GET.
func (c *Classifier) itemSchema(p string) *Schema {
	if g := c.byPath[p]["get"]; g != nil && g.Response != nil {
		return g.Response.Schema
	}
	if d, l := parent(p); IsParam(l) {
		if g := c.byPath[d]["get"]; g != nil {
			if _, item, ok := g.Response.SchemaOrNil().ListOf(); ok {
				return item
			}
		}
	}
	return nil
}

func (c *Classifier) flagField(dir, name string) string {
	s := c.itemSchema(dir)
	for _, f := range []string{name, "is" + strings.ToUpper(name[:1]) + name[1:]} {
		if p := s.Prop(f); p != nil && p.Schema.Kind == Scalar && p.Schema.Type == "boolean" {
			return f
		}
	}
	return ""
}

func lastSeg(p string) string { _, l := parent(p); return l }

func bodySchema(op *Op) *Schema {
	if op.Body == nil {
		return nil
	}
	return op.Body.Schema
}

func requiredQuery(op *Op) []string {
	var out []string
	for _, q := range op.Query() {
		if q.Required {
			out = append(out, q.Name)
		}
	}
	return out
}

func optionalQuery(op *Op) []string {
	var out []string
	for _, q := range op.Query() {
		if !q.Required {
			out = append(out, q.Name)
		}
	}
	return out
}

func pagingQuery(op *Op) []string {
	var out []string
	for _, q := range op.Query() {
		if slices.Contains(PagingParams, q.Name) {
			out = append(out, q.Name)
		}
	}
	return out
}

func queryArgs(op *Op) []string {
	var out []string
	for _, q := range op.Query() {
		t := "v"
		if q.Schema != nil && q.Schema.Type != "" {
			t = q.Schema.Type
		}
		req := ""
		if q.Required {
			req = "!"
		}
		out = append(out, q.Name+req+"="+t)
	}
	return out
}

// annotate applies an annotation over what the conventions said.
func (c *Classifier) annotate(r *Route, a *Annot) {
	r.Need = ""
	if a.Name != "" {
		switch r.Form {
		case FVerb:
			r.Verb = a.Name
		default:
			r.File = a.Name
		}
	}
	if a.Key != "" {
		r.Key = a.Key
		r.Rule = strings.Replace(r.Rule, "keyed by  ()", "keyed by "+a.Key, 1)
	}
	if a.Log != "" {
		r.Form = FLog
		r.Notes = slices.DeleteFunc(r.Notes, func(n string) bool {
			return strings.HasPrefix(n, "no item GET") || strings.HasPrefix(n, "listing field") || strings.HasPrefix(n, "filters ")
		})
		if a.Log == "lines" {
			r.Rule = "log file: one JSON element per line"
		} else {
			r.Rule = "log file: the elements' " + a.Log + " concatenated, as bytes"
		}
	}
	if a.Stream != "" {
		r.Form = FStream
		r.Rule = "stream, codec " + a.Stream
	}
	if a.Live != nil {
		if a.Live.Data != "" {
			d := c.Server.Component(a.Live.Data)
			if d == nil {
				r.Need = "live.data names no schema: " + a.Live.Data
			} else {
				r.Layout = Layout(d, 1)
			}
		}
		r.Form = FLive
		r.Rule = "keeps " + a.Live.Collection + " current"
		if a.Stream != "" {
			r.Rule += "; also a stream file, codec " + a.Stream
		}
	}
	if a.RPC {
		r.Form = FQuery
		_, last := parent(TreePath(r.Op))
		if r.File == "" {
			r.File = last
		}
		if r.Dir == "" {
			r.Dir, _ = parent(TreePath(r.Op))
		}
		r.Rule = "query file: write the arguments, read the answer"
	}
	if a.Write != "" {
		r.Form = FWrite
		_, last := parent(TreePath(r.Op))
		if r.File == "" || a.Name == "" {
			r.File = cmpOr(a.Name, last)
		}
		r.Rule = "write-only file: each write is one request, its bytes the " + a.Write + " field"
	}
	if a.Tree != nil {
		r.Form = FTree
		segs := Segments(TreePath(r.Op))
		base := strings.Join(segs[:indexOf(segs, a.Tree.Root)+1], "/")
		r.Dir, r.File, r.Verb = base, "", a.Tree.Role
		r.Rule = "tree " + a.Tree.Root + "/: " + a.Tree.Role
	}
	if a.Merge {
		r.Form, r.Verb, r.Dir = FFields, "", TreePath(r.Op)
		r.Rule = "PUT that merges (applies only the fields given): the request's fields are writable files of the node, as a PATCH"
		r.Notes = append(r.Notes, "a write to a field file sends {field: value}; the json file takes a whole body")
	}
	if len(a.Verbs) > 0 {
		var vs []string
		for _, v := range sortedKeys(a.Verbs) {
			vs = append(vs, "ctl "+v+" → "+a.Verbs[v])
		}
		r.Notes = append(r.Notes, "verbs: "+strings.Join(vs, ", "))
		if r.Rule != "" {
			r.Rule += "; plus " + strings.Join(vs, ", ")
		}
	}
	if len(a.Query) > 0 {
		var qs []string
		for _, k := range sortedKeys(a.Query) {
			if !slices.ContainsFunc(r.Op.Query(), func(q Param) bool { return q.Name == k }) {
				r.Need = "query names no query parameter: " + k
			}
			qs = append(qs, k+"="+a.Query[k])
		}
		r.Notes = slices.DeleteFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "filters ") })
		r.Notes = append(r.Notes, "always listed with "+strings.Join(qs, "&")+": the directory is only those")
	}
	if a.From != "" {
		r.Notes = append(r.Notes, "entries from: "+a.From)
	}
	if a.Ports != "" {
		r.Notes = append(r.Notes, "ports/: the ports at "+a.Ports+", forwarded on request over the tunnel at this path + /agent/tcp/attach (hand-written)")
	}
	if a.Note != "" {
		r.Notes = append(r.Notes, a.Note)
	}
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return len(s) - 1
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// conflicts finds two things wanting one name in one directory: a field
// file and a directory, or anything and a reserved name. The later one
// needs a name annotation; until it has one it is unclassified.
func (c *Classifier) conflicts(rs []*Route) {
	type claim struct {
		dir  bool
		what string
	}
	names := map[string]claim{}
	add := func(path string, dir bool, what string, r *Route) {
		if old, ok := names[path]; ok && old.dir != dir {
			r.Notes = append(r.Notes, "name clash: "+path+" is also "+old.what)
			if r.Class == Convention {
				r.Class = Unknown
				r.Need = "name clash at " + path + " with " + old.what + ": needs name"
			}
			return
		}
		names[path] = claim{dir, what}
	}
	// Directories the paths make: a field with one of their names is
	// shadowed (the path's operations serve that name; the field stays in
	// json), as Project's sandboxes field is by projects/{p}/sandboxes/.
	pathDirs := map[string]bool{}
	for _, r := range rs {
		if r.Class == Excluded || r.Class == Alias {
			continue
		}
		segs := Segments(TreePath(r.Op))
		for i := 1; i < len(segs); i++ {
			pathDirs[strings.Join(segs[:i], "/")] = true
		}
		if r.Form == FDir || r.Form == FNode && r.File != "" {
			pathDirs[join(r.Dir, r.File)] = true
		}
	}
	// Elements of a collection the tree lists elsewhere: a field holding
	// them (Project's harnessConfigs) is left to json; the collection is
	// where they are.
	collections := map[string]string{}
	for _, r := range rs {
		if r.Form == FDir && r.Class != Excluded && r.Class != Alias {
			if g := r.Op.Response.SchemaOrNil(); g != nil {
				if _, item, ok := g.ListOf(); ok && item.Ref != "" {
					collections[item.Ref] = join(r.Dir, r.File)
				}
			}
		}
	}
	for _, r := range rs {
		if (r.Form != FNode && r.Form != FDir) || r.Class == Excluded || r.Class == Alias {
			continue
		}
		base := join(r.Dir, r.File)
		var keep []*Entry
		for _, e := range r.Layout {
			if c, ok := collections[e.Ref]; ok && e.Ref != "" && !pathDirs[join(base, e.Name)] {
				r.Notes = append(r.Notes, "field "+e.Name+" holds "+e.Ref+"s, which are listed at "+c+"/: left to json")
				continue
			}
			if r.Form == FDir {
				keep = append(keep, e)
				continue
			}
			if pathDirs[join(base, e.Name)] {
				if e.Dir {
					r.Notes = append(r.Notes, "field "+e.Name+" merges with the path's "+e.Name+"/ (the path's operations list it)")
				} else {
					r.Notes = append(r.Notes, "field "+e.Name+" is shadowed by the path's "+e.Name+"/ (it stays in json)")
				}
				continue
			}
			keep = append(keep, e)
		}
		r.Layout = keep
	}
	sorted := slices.Clone(rs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Op.Method == "get" && sorted[j].Op.Method != "get" })
	for _, r := range sorted {
		if r.Class == Excluded || r.Class == Alias {
			continue
		}
		switch r.Form {
		case FNode:
			base := r.Dir
			if r.File != "" {
				base = join(r.Dir, r.File)
			}
			add(base, true, r.Op.ID, r)
			for _, e := range r.Layout {
				if slices.Contains(Reserved, e.Name) {
					r.Notes = append(r.Notes, "field "+e.Name+" is a reserved name: served as "+e.Name+"_")
					continue
				}
				add(join(base, e.Name), e.Dir, r.Op.ID+" field", r)
			}
		case FDir:
			add(join(r.Dir, r.File), true, r.Op.ID, r)
		case FFile, FLog, FStream, FQuery, FWrite:
			if slices.Contains(Reserved, r.File) && r.Class == Convention {
				r.Class = Unknown
				r.Need = r.File + " is a name every directory has: needs name"
			}
			add(join(r.Dir, r.File), false, r.Op.ID, r)
		}
	}
}
