package specfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"dbx9p/discobox"
	"dbx9p/p9"
	"dbx9p/spec9p"
)

// fetch fills u from its source: its listing, its GET, or (an entry with no
// GET) its collection's listing.
func (rt *Runtime) fetch(ctx context.Context, u *unit) error {
	l := rt.parse(u.path)
	if l.tn == nil || len(l.rest) > 0 {
		return fmt.Errorf("%s: nothing fetches it", u.path)
	}
	n := l.tn
	switch {
	case n.list != nil:
		return rt.fetchList(ctx, l, u)
	case n.get != nil:
		return rt.fetchGet(ctx, l, u)
	case n.seg == "" && n.parent != nil && n.parent.list != nil:
		pl := l.up()
		if err := rt.ensure(ctx, rt.unit(pl.path), 0); err != nil {
			return err
		}
		if !rt.t.Exists(u.path) {
			return p9.ErrNotFound
		}
		return nil
	}
	return fmt.Errorf("%s: nothing fetches it", u.path)
}

// get sends a GET and decodes its JSON answer.
func (rt *Runtime) get(ctx context.Context, path string) ([]byte, any, error) {
	b, _, err := rt.c.Bytes(ctx, discobox.Request{Method: http.MethodGet, Path: path})
	if err != nil {
		return nil, nil, apiErr(err)
	}
	v, err := decode(b)
	return b, v, err
}

func decode(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// apiErr is a request's error as a file operation's: a 404 is a file that
// does not exist.
func apiErr(err error) error {
	var p *discobox.Problem
	if errors.As(err, &p) && p.Status == http.StatusNotFound {
		return fmt.Errorf("%w: %s", p9.ErrNotFound, p.Error())
	}
	return err
}

func (rt *Runtime) fetchGet(ctx context.Context, l *loc, u *unit) error {
	r := l.tn.get
	b, v, err := rt.get(ctx, l.apiPath(r))
	if err != nil {
		return err
	}
	rt.applyNode(l.path, l.tn, v, r.Layout, true, true)
	u.mu.Lock()
	u.raw, u.fetched, u.via = b, time.Now(), r.Op.ID
	u.mu.Unlock()
	rt.portsFilled(l.path, l.tn, v)
	return nil
}

func (rt *Runtime) fetchList(ctx context.Context, l *loc, u *unit) error {
	n := l.tn
	r := n.list
	b, _, err := rt.c.Bytes(ctx, discobox.Request{Method: http.MethodGet, Path: l.apiPath(r), Query: listQuery(r)})
	if err != nil {
		return apiErr(err)
	}
	// Each element's JSON is kept as it came, for its json file and for
	// laying out its directories when they are first read.
	var items []json.RawMessage
	fields := map[string]string{}
	if n.listProp == "" {
		if err := json.Unmarshal(b, &items); err != nil {
			return err
		}
	} else {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		if err := json.Unmarshal(m[n.listProp], &items); err != nil && m[n.listProp] != nil {
			return err
		}
		for k, raw := range m {
			if k == n.listProp {
				continue
			}
			if x, err := decode(raw); err == nil && isScalar(x) {
				fields[fileName(k)] = scalar(x)
			}
		}
	}
	if len(fields) > 0 {
		rt.t.Update(l.path, fields)
	} else {
		rt.t.Mkdir(l.path)
	}
	layout, whole := r.Layout, true
	if g := n.item.get; g != nil {
		if n.item.itemFromList {
			layout = g.Layout
		} else {
			// The listing has some of the item's fields: it adds them,
			// and the item's GET fills the rest.
			whole = false
		}
	}
	now := time.Now()
	seen := map[string]bool{}
	for _, raw := range items {
		el, err := decode(raw)
		if err != nil {
			continue
		}
		name := escape(keyOf(el, n.key))
		if seen[name] {
			continue
		}
		ep := l.path + "/" + name
		if n.liveColl != nil && !rt.t.Exists(ep) {
			// The stream says which entries there are; a listing only
			// fills those it has sent.
			continue
		}
		seen[name] = true
		rt.applyNode(ep, n.item, el, layout, whole, true)
		if whole {
			eu := rt.unit(ep)
			eu.mu.Lock()
			eu.raw, eu.fetched, eu.via = bytes.Clone(raw), now, r.Op.ID
			eu.mu.Unlock()
			rt.portsFilled(ep, n.item, el)
		}
	}
	if n.liveColl == nil {
		for _, name := range rt.t.Children(l.path) {
			if !seen[name] && n.static[name] == nil {
				rt.t.Remove(l.path + "/" + name)
				rt.forget(l.path + "/" + name)
			}
		}
	}
	if len(b) > 256<<10 {
		// A big listing's entries keep their own JSON; its own json is
		// fetched again when it is opened.
		b = nil
	}
	u.mu.Lock()
	u.raw, u.fetched, u.via = b, now, r.Op.ID
	u.mu.Unlock()
	return nil
}

// listQuery is the standing filter a listing is fetched with (x-9p
// query), if it has one.
func listQuery(r *spec9p.Route) url.Values {
	if r.Annot == nil || len(r.Annot.Query) == 0 {
		return nil
	}
	q := url.Values{}
	for k, v := range r.Annot.Query {
		q.Set(k, v)
	}
	return q
}

// keyOf names a listing's element: its key field, or a key template of
// {field}, {a.b} and {(f).x} (the field x of the object named by f's
// value).
func keyOf(el any, key string) string {
	m, _ := el.(map[string]any)
	if !strings.Contains(key, "{") {
		return scalar(m[key])
	}
	var b strings.Builder
	for key != "" {
		i := strings.Index(key, "{")
		if i < 0 {
			b.WriteString(key)
			break
		}
		b.WriteString(key[:i])
		j := strings.Index(key[i:], "}")
		if j < 0 {
			break
		}
		ref := key[i+1 : i+j]
		key = key[i+j+1:]
		var cur any = m
		for _, part := range strings.Split(ref, ".") {
			cm, _ := cur.(map[string]any)
			if strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")") {
				part = scalar(m[strings.Trim(part, "()")])
			}
			cur = cm[part]
		}
		b.WriteString(scalar(cur))
	}
	return b.String()
}

// fileName is a field's file name: a name every directory has of its own
// takes a _.
func fileName(name string) string {
	if slices.Contains(spec9p.Reserved, name) {
		return name + "_"
	}
	return name
}

// applyNode lays v out at path by its layout: scalars, lines, key=value
// lines and JSON as files, objects and collections of objects as
// directories. Only fields that changed become events. With whole, a field
// v lacks is emptied; otherwise left alone. tn is path's template, when it
// has one: a field a path also names is served by the path (a directory
// merges with it; a file is shadowed and stays in json).
//
// With lazy, a directory of data is laid out only once someone has looked
// in it (materialize); until then it is an empty directory, and what is in
// it makes no events. A static directory that a field fills (meta/) is
// always laid out.
func (rt *Runtime) applyNode(path string, tn *tnode, v any, es []*spec9p.Entry, whole, lazy bool) {
	m, _ := v.(map[string]any)
	fields := map[string]string{}
	for _, e := range es {
		if e.Name == "*" {
			continue
		}
		var ct *tnode
		if tn != nil {
			if c := tn.static[e.Name]; c != nil {
				if !e.Dir || c.mirror != nil || c.liveInto != nil {
					continue
				}
				ct = c
			}
			if _, ok := tn.files[e.Name]; ok {
				continue
			}
		}
		x, present := m[e.Name]
		if !whole && !present {
			continue
		}
		if !e.Dir {
			fields[fileName(e.Name)] = format(e, x)
			continue
		}
		sub := path + "/" + fileName(e.Name)
		if lazy && ct == nil && !rt.isMat(sub) {
			rt.t.Mkdir(sub)
			continue
		}
		rt.applyDir(sub, ct, e, x, whole, lazy)
	}
	if whole {
		rt.t.Replace(path, fields)
	} else {
		rt.t.Update(path, fields)
	}
}

func (rt *Runtime) applyDir(path string, tn *tnode, e *spec9p.Entry, v any, whole, lazy bool) {
	switch {
	case e.How == "object" || e.How == "union":
		rt.applyNode(path, tn, v, e.Children, whole, lazy)
	case strings.HasPrefix(e.How, "keyed by ") || e.How == "indexed" || e.How == "map":
		names := map[string]bool{}
		rt.t.Mkdir(path)
		for name, el := range elements(e, v) {
			names[name] = true
			ep := path + "/" + name
			if lazy && !rt.isMat(ep) {
				rt.t.Mkdir(ep)
				continue
			}
			rt.applyNode(ep, nil, el, e.Children, true, lazy)
		}
		rt.removeOthers(path, names)
	case e.How == "map of lines":
		mv, _ := v.(map[string]any)
		fields := map[string]string{}
		for k, el := range mv {
			fields[fileName(escape(k))] = format(&spec9p.Entry{How: "lines"}, el)
		}
		rt.t.Replace(path, fields)
	default:
		rt.applyNode(path, tn, v, e.Children, whole, lazy)
	}
}

// elements are a collection of data by their file names: an array's
// elements named by their key field (else 0, 1, 2…), a map's by key.
func elements(e *spec9p.Entry, v any) map[string]any {
	out := map[string]any{}
	switch {
	case e.How == "map":
		mv, _ := v.(map[string]any)
		for k, el := range mv {
			out[fileName(escape(k))] = el
		}
	default:
		k := strings.TrimPrefix(e.How, "keyed by ")
		arr, _ := v.([]any)
		for i, el := range arr {
			name := strconv.Itoa(i)
			if e.How != "indexed" {
				if s := keyOf(el, k); s != "" {
					name = fileName(escape(s))
				}
			}
			out[name] = el
		}
	}
	return out
}

// isMat says whether the data directory at path has been laid out.
func (rt *Runtime) isMat(path string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.mat[path]
}

// materialize lays out the data directory l (config/git under a sandbox),
// and those above it, from its node's JSON, the first time someone looks
// in it. From then on each fetch of the node updates it, with events.
func (rt *Runtime) materialize(ctx context.Context, l *loc) error {
	if rt.isMat(l.path) {
		return nil
	}
	o := l.owner()
	if o == nil || o.tn.liveInto != nil {
		return nil
	}
	u := rt.unit(o.path)
	if err := rt.softErr(u, rt.ensureOwner(ctx, o, u)); err != nil {
		return err
	}
	raw, err := rt.rawOf(ctx, o, u)
	if err != nil || raw == nil {
		return err
	}
	v, err := decode(raw)
	if err != nil {
		return err
	}
	rest := l.segs[len(o.segs):]
	es := layoutOf(o.tn)
	tn := o.tn
	mark := func(p string) bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		if rt.mat[p] {
			return false
		}
		rt.mat[p] = true
		return true
	}
	for i := 0; i < len(rest); i++ {
		p := strings.Join(l.segs[:len(o.segs)+i+1], "/")
		var e *spec9p.Entry
		for _, x := range es {
			if fileName(x.Name) == rest[i] {
				e = x
				break
			}
		}
		if e == nil || !e.Dir {
			return nil
		}
		var ct *tnode
		if tn != nil {
			ct = tn.static[rest[i]]
		}
		m, _ := v.(map[string]any)
		v = m[e.Name]
		if ct == nil && mark(p) {
			rt.applyDir(p, nil, e, v, true, true)
		}
		tn = ct
		if e.How == "object" || e.How == "union" {
			es = e.Children
			continue
		}
		if e.How == "map of lines" || i+1 >= len(rest) {
			return nil
		}
		// A collection of data: the next name is one of its elements.
		i++
		el, ok := elements(e, v)[rest[i]]
		if !ok {
			return nil
		}
		if ep := p + "/" + rest[i]; mark(ep) {
			rt.applyNode(ep, nil, el, e.Children, true, true)
		}
		v, es, tn = el, e.Children, nil
	}
	return nil
}

// removeOthers removes the directories under path not in keep: entries a
// collection of data no longer has.
func (rt *Runtime) removeOthers(path string, keep map[string]bool) {
	for _, name := range rt.t.Children(path) {
		if !keep[name] {
			rt.t.Remove(path + "/" + name)
			rt.forget(path + "/" + name)
		}
	}
}

func isScalar(v any) bool {
	switch v.(type) {
	case string, json.Number, bool, float64, nil:
		return true
	}
	return false
}

// scalar is a scalar's text: a string as it is, a number as written, true
// or false; absent or null is "".
func scalar(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// format is a field's file content by its layout.
func format(e *spec9p.Entry, v any) string {
	if v == nil {
		return ""
	}
	switch e.How {
	case "file", "bytes":
		if isScalar(v) {
			return scalar(v)
		}
	case "lines":
		if arr, ok := v.([]any); ok {
			var b strings.Builder
			for _, x := range arr {
				b.WriteString(oneLine(scalar(x)))
				b.WriteByte('\n')
			}
			return b.String()
		}
	case "kv":
		if m, ok := v.(map[string]any); ok {
			var b strings.Builder
			for _, k := range slices.Sorted(maps.Keys(m)) {
				b.WriteString(k + "=" + oneLine(scalar(m[k])) + "\n")
			}
			return b.String()
		}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func oneLine(s string) string { return strings.ReplaceAll(s, "\n", " ") }

// navigate finds the value at rest below a node whose value is v and
// layout es: the json of a directory inside a node's data.
func navigate(v any, es []*spec9p.Entry, rest []string) (any, bool) {
	for len(rest) > 0 {
		m, _ := v.(map[string]any)
		var e *spec9p.Entry
		for _, x := range es {
			if fileName(x.Name) == rest[0] {
				e = x
				break
			}
		}
		if e == nil || !e.Dir {
			return nil, false
		}
		v, rest = m[e.Name], rest[1:]
		es = e.Children
		switch {
		case strings.HasPrefix(e.How, "keyed by ") || e.How == "indexed":
			if len(rest) == 0 {
				return v, true
			}
			arr, _ := v.([]any)
			k := strings.TrimPrefix(e.How, "keyed by ")
			var found any
			for i, el := range arr {
				name := strconv.Itoa(i)
				if e.How != "indexed" {
					if s := keyOf(el, k); s != "" {
						name = fileName(escape(s))
					}
				}
				if name == rest[0] {
					found = el
					break
				}
			}
			if found == nil {
				return nil, false
			}
			v, rest = found, rest[1:]
		case e.How == "map" || e.How == "map of lines":
			if len(rest) == 0 {
				return v, true
			}
			mv, _ := v.(map[string]any)
			var ok bool
			for k, x := range mv {
				if fileName(escape(k)) == rest[0] {
					v, ok = x, true
					break
				}
			}
			if !ok {
				return nil, false
			}
			rest = rest[1:]
		}
	}
	return v, true
}

// layoutOf is the layout of what fills the template node n.
func layoutOf(n *tnode) []*spec9p.Entry {
	switch {
	case n.liveInto != nil:
		return n.liveInto.Layout
	case n.get != nil:
		return n.get.Layout
	case n.seg == "" && n.parent != nil && n.parent.list != nil:
		return n.parent.list.Layout
	}
	return nil
}

// preshape gives a node that is fetched only when one of its files is
// opened (its GET would wake a sandbox) its files, empty, so that listing
// it shows them.
func (rt *Runtime) preshape(o *loc) {
	u := rt.peekUnit(o.path)
	if u != nil {
		u.mu.Lock()
		done := !u.fetched.IsZero()
		u.mu.Unlock()
		if done {
			return
		}
	}
	if rt.t.Exists(o.path) && len(rt.t.Fields(o.path)) > 0 {
		return
	}
	rt.applyNode(o.path, o.tn, map[string]any{}, layoutOf(o.tn), true, true)
}

// rawOf is a unit's JSON as last fetched, fetched now if what filled it
// (a listing) didn't keep it.
func (rt *Runtime) rawOf(ctx context.Context, o *loc, u *unit) ([]byte, error) {
	u.mu.Lock()
	raw := u.raw
	u.mu.Unlock()
	if raw != nil {
		return raw, nil
	}
	switch {
	case o.tn.get != nil:
		if err := rt.ensure(ctx, u, 0); err != nil {
			return nil, err
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.raw, nil
	case o.tn.list != nil:
		b, _, err := rt.c.Bytes(ctx, discobox.Request{Method: http.MethodGet, Path: o.apiPath(o.tn.list), Query: listQuery(o.tn.list)})
		return b, apiErr(err)
	}
	return nil, nil
}

// ensureOwner fills o, the node a read needs, if it is older than its
// reuse time. An entry its collection's listing fills is refreshed by
// listing the collection again, one request however many entries are
// read, unless that listing is slow; then by its own GET.
func (rt *Runtime) ensureOwner(ctx context.Context, o *loc, u *unit) error {
	n := o.tn
	if n.seg == "" && n.parent != nil && n.parent.list != nil && n.itemFromList && !effect(n.parent.list, "slow", "wakes") {
		u.mu.Lock()
		fresh := !u.fetched.IsZero() && time.Since(u.fetched) < rt.o.Lazy
		u.mu.Unlock()
		if fresh {
			return nil
		}
		if pl := o.up(); pl != nil {
			if err := rt.ensure(ctx, rt.unit(pl.path), rt.o.Lazy); err != nil {
				return err
			}
			u.mu.Lock()
			fresh = !u.fetched.IsZero() && time.Since(u.fetched) < rt.o.Lazy
			u.mu.Unlock()
			if fresh || n.get == nil {
				return nil
			}
		}
	}
	return rt.ensure(ctx, u, rt.maxAgeAt(o))
}
