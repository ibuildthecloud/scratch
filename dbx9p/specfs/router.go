// Package specfs serves a discobox server's API as a file tree, from its
// OpenAPI document: spec9p classifies every operation, and the router here
// indexes those routes by tree path template, so that a walk, a read or a
// write on the tree finds the operation that serves it. SPEC9P.md is the
// design.
package specfs

import (
	"slices"
	"strings"

	"dbx9p/spec9p"
)

// tnode is one directory template of the tree: a static name, or an item
// ({param}) of a collection.
type tnode struct {
	seg    string // static name; "" for an item
	param  string // an item's parameter: {sandboxId} is sandboxId
	parent *tnode
	static map[string]*tnode
	item   *tnode

	list     *spec9p.Route // GET listing this collection
	listProp string        // the listing's array field, "" for a bare array
	key      string        // what names the listing's entries
	get      *spec9p.Route // GET of this item or singleton
	patch    *spec9p.Route // PATCH (or merging PUT): writable fields
	// writeOnly are the PATCH's fields the GET doesn't have (setTags).
	writeOnly map[string]bool
	verbs     map[string]*verb
	files     map[string]*spec9p.Route // log, file, query, stream and write files
	flags     map[string]*flag         // boolean fields set by PUT, cleared by DELETE
	live      []*spec9p.Route          // event streams on this node that keep a collection current
	liveColl  *spec9p.Route            // this collection is kept current by that stream
	liveInto  *spec9p.Route            // this directory holds that stream's data
	mirror    map[string]*spec9p.Route // this directory is a files mirror: role → route
	from      string                   // hand-written listing
	// ports is the item GET whose x-9p ports names where its data lists
	// the listening ports: this is that item's hand-written ports/.
	ports *spec9p.Route
	// itemFromList says a listing's element has every field the item's
	// GET has, so a listing fills an item as well as its GET does.
	itemFromList bool
}

// verb is a ctl verb.
type verb struct {
	name  string
	route *spec9p.Route
	// put is the item PUT a "new KEY …" on a collection sends.
	put bool
	// fill names the one body field the verb fills (tag: setTags).
	fill string
	// flag is a PUT (on) and DELETE (off) pair: "VERB on|off".
	flag *flag
}

type flag struct {
	put, del *spec9p.Route
}

func newT(parent *tnode, seg string) *tnode {
	return &tnode{seg: seg, parent: parent, static: map[string]*tnode{}, verbs: map[string]*verb{},
		files: map[string]*spec9p.Route{}, flags: map[string]*flag{}, writeOnly: map[string]bool{}}
}

// router is one server's routes by tree path template.
type router struct {
	root   *tnode
	routes []*spec9p.Route
}

// node finds or makes the template at tpl (projects/{projectId}/…).
func (r *router) node(tpl string) *tnode {
	n := r.root
	for _, s := range spec9p.Segments(tpl) {
		if spec9p.IsParam(s) {
			if n.item == nil {
				n.item = newT(n, "")
			}
			if n.item.param == "" {
				n.item.param = strings.Trim(s, "{}")
			}
			n = n.item
			continue
		}
		c := n.static[s]
		if c == nil {
			c = newT(n, s)
			n.static[s] = c
		}
		n = c
	}
	return n
}

func join(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "/" + b
}

// newRouter indexes the classified routes of a server's document.
func newRouter(routes []*spec9p.Route) *router {
	r := &router{root: newT(nil, "")}
	for _, rt := range routes {
		if rt.Class != spec9p.Convention && rt.Class != spec9p.Annotated {
			continue
		}
		r.routes = append(r.routes, rt)
		a := rt.Annot
		switch rt.Form {
		case spec9p.FDir:
			n := r.node(join(rt.Dir, rt.File))
			n.list = rt
			n.key = rt.Key
			if prop, _, ok := rt.Op.Response.SchemaOrNil().ListOf(); ok {
				n.listProp = prop
			}
			if n.item == nil {
				n.item = newT(n, "")
			}
		case spec9p.FNode:
			n := r.node(join(rt.Dir, rt.File))
			n.get = rt
			if a != nil && a.Ports != "" {
				p := newT(n, "ports")
				p.from, p.ports = "ports", rt
				p.item = newT(p, "")
				p.item.param = "port"
				n.static["ports"] = p
			}
		case spec9p.FLog, spec9p.FFile, spec9p.FStream, spec9p.FQuery, spec9p.FWrite:
			n := r.node(rt.Dir)
			n.files[rt.File] = rt
			if rt.Form == spec9p.FQuery || rt.Form == spec9p.FWrite {
				// Every write is also a ctl verb (convention 14).
				n.verbs[rt.File] = &verb{name: rt.File, route: rt}
			}
		case spec9p.FLive:
			n := r.node(rt.Dir)
			n.live = append(n.live, rt)
			if rt.File != "" {
				n.files[rt.File] = rt
			}
			coll := r.node(join(rt.Dir, a.Live.Collection))
			coll.liveColl = rt
			if coll.item == nil {
				coll.item = newT(coll, "")
			}
			into := coll.item
			for _, seg := range spec9p.Segments(a.Live.Into) {
				c := into.static[seg]
				if c == nil {
					c = newT(into, seg)
					into.static[seg] = c
				}
				into = c
			}
			into.liveInto = rt
		case spec9p.FNew:
			r.node(rt.Dir).verbs["new"] = &verb{name: "new", route: rt}
		case spec9p.FVerb:
			r.node(rt.Dir).verbs[rt.Verb] = &verb{name: rt.Verb, route: rt}
		case spec9p.FDelete:
			r.node(rt.Dir).verbs["delete"] = &verb{name: "delete", route: rt}
		case spec9p.FPut:
			n := r.node(rt.Dir)
			n.verbs["put"] = &verb{name: "put", route: rt}
			if n.seg == "" && n.parent != nil && n.parent.verbs["new"] == nil {
				// Created by PUT: "new KEY k=v…" on the collection.
				n.parent.verbs["new"] = &verb{name: "new", route: rt, put: true}
			}
		case spec9p.FFields:
			n := r.node(rt.Dir)
			n.patch = rt
			n.verbs["patch"] = &verb{name: "patch", route: rt}
			if a != nil {
				for v, field := range a.Verbs {
					n.verbs[v] = &verb{name: v, route: rt, fill: field}
				}
			}
		case spec9p.FFlag:
			n := r.node(rt.Dir)
			name := rt.File
			if name == "" {
				name = rt.Verb
			}
			f := n.flags[name]
			if f == nil {
				f = &flag{}
				n.flags[name] = f
			}
			if rt.Op.Method == "put" {
				f.put = rt
			} else {
				f.del = rt
			}
			// A flag that is a field is written there; either way it is
			// also a ctl verb, "NAME on|off".
			n.verbs[name] = &verb{name: name, flag: f}
		case spec9p.FTree:
			n := r.node(rt.Dir)
			if n.mirror == nil {
				n.mirror = map[string]*spec9p.Route{}
			}
			n.mirror[a.Tree.Role] = rt
		}
		if a != nil && a.From != "" {
			// The {param} above this operation's node is listed by hand.
			n := r.node(rt.Dir)
			for n != nil && n.seg != "" {
				n = n.parent
			}
			if n != nil && n.parent != nil {
				n.parent.from = a.From
			}
		}
	}
	r.settle(r.root)
	return r
}

// settle works out what a template can only know once every route is in:
// which PATCH fields are write-only, and whether a listing fills its items.
func (r *router) settle(n *tnode) {
	if n.patch != nil {
		target := schemaOf(n)
		for _, p := range n.patch.Op.Body.SchemaOrNil().PropsOrNil() {
			if target.Prop(p.Name) == nil {
				n.writeOnly[p.Name] = true
			}
		}
	}
	if n.list != nil && n.item != nil {
		_, elem, _ := n.list.Op.Response.SchemaOrNil().ListOf()
		g := n.item.get
		n.item.itemFromList = g == nil || elem != nil && g.Op.Response.SchemaOrNil() != nil &&
			elem.Ref != "" && elem.Ref == g.Op.Response.Schema.Ref
	}
	for _, c := range n.static {
		r.settle(c)
	}
	if n.item != nil {
		r.settle(n.item)
	}
}

// schemaOf is what a node's data is: its GET's answer, or its listing's
// element, or, for a directory with no GET of its own (meta/), its field of
// the parent's.
func schemaOf(n *tnode) *spec9p.Schema {
	if n == nil {
		return nil
	}
	if n.get != nil {
		return n.get.Op.Response.SchemaOrNil()
	}
	if n.seg == "" && n.parent != nil && n.parent.list != nil {
		_, elem, _ := n.parent.list.Op.Response.SchemaOrNil().ListOf()
		return elem
	}
	if n.seg != "" && n.parent != nil {
		if p := schemaOf(n.parent).Prop(n.seg); p != nil {
			return p.Schema
		}
	}
	return nil
}

// match finds the template of a path below a server: the deepest node the
// path's names reach, the values of the parameters on the way, and the
// names left over, which are a directory inside that node's data
// (config/git under a sandbox).
func (r *router) match(segs []string) (n *tnode, params map[string]string, rest []string) {
	n = r.root
	params = map[string]string{}
	for i, s := range segs {
		if c := n.static[s]; c != nil {
			n = c
			continue
		}
		if n.item != nil {
			if n.item.param != "" {
				params[n.item.param] = unescape(s)
			}
			n = n.item
			continue
		}
		return n, params, segs[i:]
	}
	return n, params, nil
}

// isCollection says whether n's entries are items.
func (n *tnode) isCollection() bool { return n.item != nil }

// effect says whether a route has an effect among which.
func effect(rt *spec9p.Route, which ...string) bool {
	if rt == nil || rt.Annot == nil {
		return false
	}
	for _, e := range rt.Annot.Effect {
		if slices.Contains(which, e) {
			return true
		}
	}
	return false
}

// escape makes a key a file name: a slash can't be in one, so it and the
// escape character are %-escaped, and so are the names . and .. and "".
func escape(s string) string {
	switch s {
	case "":
		return "%"
	case ".", "..":
		return strings.ReplaceAll(s, ".", "%2E")
	}
	if !strings.ContainsAny(s, "%/") {
		return s
	}
	return strings.NewReplacer("%", "%25", "/", "%2F").Replace(s)
}

func unescape(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	if s == "%" {
		return ""
	}
	return strings.NewReplacer("%2F", "/", "%2E", ".", "%25", "%").Replace(s)
}
