package specfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"dbx9p/discobox"
	"dbx9p/p9"
	"dbx9p/spec9p"
)

// words splits a ctl line as rc and uitree's ctl quote: words separated by
// blanks, '…' quoting, ” a quote inside it.
func words(line string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in, have := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case in && c == '\'':
			if i+1 < len(line) && line[i+1] == '\'' {
				cur.WriteByte('\'')
				i++
			} else {
				in = false
			}
		case in:
			cur.WriteByte(c)
		case c == '\'':
			in, have = true, true
		case c == ' ' || c == '\t' || c == '\n':
			if have || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteByte(c)
		}
	}
	if in {
		return nil, errors.New("unterminated quote")
	}
	if have || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out, nil
}

// args is a verb's arguments: k=v words, or one JSON object.
type args struct {
	kv   [][2]string
	json map[string]any
	bare []string // words without =
}

func parseArgs(ws []string) (*args, error) {
	a := &args{}
	if len(ws) > 0 && strings.HasPrefix(ws[0], "{") {
		v, err := decode([]byte(strings.Join(ws, " ")))
		if err != nil {
			return nil, fmt.Errorf("bad JSON: %v", err)
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("want a JSON object")
		}
		a.json = m
		return a, nil
	}
	for _, w := range ws {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			a.bare = append(a.bare, w)
			continue
		}
		a.kv = append(a.kv, [2]string{k, v})
	}
	return a, nil
}

// typed reads s as a value of schema sc.
func typed(sc *spec9p.Schema, s string) (any, error) {
	if sc == nil {
		return s, nil
	}
	switch sc.Kind {
	case spec9p.Scalar:
		switch sc.Type {
		case "integer":
			if _, err := strconv.ParseInt(s, 10, 64); err != nil {
				return nil, fmt.Errorf("%q is not an integer", s)
			}
			return json.Number(s), nil
		case "number":
			if _, err := strconv.ParseFloat(s, 64); err != nil {
				return nil, fmt.Errorf("%q is not a number", s)
			}
			return json.Number(s), nil
		case "boolean":
			b, err := strconv.ParseBool(s)
			if err != nil {
				return nil, fmt.Errorf("%q is not true or false", s)
			}
			return b, nil
		}
		if len(sc.Enum) > 0 && !slices.Contains(sc.Enum, s) {
			return nil, fmt.Errorf("%q is not one of %s", s, strings.Join(sc.Enum, " "))
		}
		return s, nil
	case spec9p.Binary:
		return s, nil
	}
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") || strings.HasPrefix(s, "\"") {
		return decode([]byte(s))
	}
	return s, nil
}

// request is what a verb sends.
type request struct {
	method string
	path   string
	query  url.Values
	body   any // nil: no body
	raw    []byte
	ctype  string
}

// build makes the request an operation takes from a verb's arguments: each
// k=v is a query parameter of the operation, or a field of its body
// (name.KEY for a map, parent.child for a nested object, name=a name=b for
// an array); the whole body can be one JSON object instead. A missing
// required argument, an unknown one or a bad value is refused here, before
// anything is sent.
func build(l *loc, r *spec9p.Route, a *args) (*request, error) {
	op := r.Op
	req := &request{method: strings.ToUpper(op.Method), path: l.apiPath(r), query: url.Values{}}
	var bs *spec9p.Schema
	jsonBody := op.Body != nil && op.Body.Type != "" && (op.Body.Type == "application/json" || strings.HasSuffix(op.Body.Type, "+json"))
	if jsonBody {
		bs = op.Body.Schema
	}
	usage := func(msg string) error { return fmt.Errorf("%s; usage: %s", msg, usageOf(r)) }
	queries := map[string]spec9p.Param{}
	for _, q := range op.Query() {
		queries[q.Name] = q
	}
	body := map[string]any{}
	if a.json != nil {
		body = a.json
	}
	for _, w := range a.bare {
		return nil, usage(fmt.Sprintf("%q is not name=value", w))
	}
	for _, kv := range a.kv {
		k, v := kv[0], kv[1]
		if q, ok := queries[k]; ok {
			if _, err := typed(q.Schema, v); err != nil {
				return nil, usage(k + ": " + err.Error())
			}
			req.query.Add(k, v)
			continue
		}
		if bs == nil {
			return nil, usage("unknown argument " + k)
		}
		if err := setArg(body, bs, strings.Split(k, "."), v); err != nil {
			return nil, usage(k + ": " + err.Error())
		}
	}
	for _, q := range op.Query() {
		if q.Required && req.query.Get(q.Name) == "" {
			return nil, usage("missing " + q.Name)
		}
	}
	if bs != nil {
		for _, p := range bs.Props {
			if p.Required && !p.Schema.ReadOnly {
				if _, ok := body[p.Name]; !ok {
					return nil, usage("missing " + p.Name)
				}
			}
		}
		req.body = body
	} else if jsonBody {
		req.body = body
	}
	return req, nil
}

// setArg sets the body field a k=v names.
func setArg(body map[string]any, sc *spec9p.Schema, path []string, v string) error {
	p := sc.Prop(path[0])
	if p == nil {
		return errors.New("unknown argument")
	}
	s := p.Schema
	switch {
	case len(path) == 1 && s.Kind == spec9p.Array && s.Items != nil && s.Items.Kind == spec9p.Scalar:
		x, err := typed(s.Items, v)
		if err != nil {
			return err
		}
		arr, _ := body[p.Name].([]any)
		body[p.Name] = append(arr, x)
	case len(path) == 2 && s.Kind == spec9p.Map && s.Values != nil && s.Values.Kind == spec9p.Scalar:
		x, err := typed(s.Values, v)
		if err != nil {
			return err
		}
		m, _ := body[p.Name].(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		m[path[1]] = x
		body[p.Name] = m
	case len(path) > 1 && s.Kind == spec9p.Object:
		m, _ := body[p.Name].(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		if err := setArg(m, s, path[1:], v); err != nil {
			return err
		}
		body[p.Name] = m
	case len(path) == 1:
		x, err := typed(s, v)
		if err != nil {
			return err
		}
		body[p.Name] = x
	default:
		return errors.New("unknown argument")
	}
	return nil
}

// usageOf is a verb's arguments, as reading ctl lists them.
func usageOf(r *spec9p.Route) string {
	args := slices.Clone(r.Args)
	if r.Form == spec9p.FFields {
		args = nil
		for _, p := range r.Op.Body.SchemaOrNil().PropsOrNil() {
			args = append(args, p.Name+"=…")
		}
	}
	return strings.TrimSpace(strings.Join(args, " "))
}

// send sends a verb's request and returns its answer.
func (rt *Runtime) send(ctx context.Context, req *request) ([]byte, error) {
	r := discobox.Request{Method: req.method, Path: req.path, Query: req.query}
	switch {
	case req.raw != nil:
		r.Body, r.ContentType = bytes.NewReader(req.raw), req.ctype
	case req.body != nil:
		b, err := json.Marshal(req.body)
		if err != nil {
			return nil, err
		}
		r.Body, r.ContentType = bytes.NewReader(b), "application/json"
	}
	b, _, err := rt.c.Bytes(ctx, r)
	return b, err
}

// verbsAt are the ctl verbs of the node l names.
func (rt *Runtime) verbsAt(l *loc) map[string]*verb {
	vs := map[string]*verb{}
	if l.tn != nil && len(l.rest) == 0 {
		maps.Copy(vs, l.tn.verbs)
	}
	return vs
}

// ctlUsage is what reading a fresh ctl gives: each verb with its
// arguments.
func (rt *Runtime) ctlUsage(l *loc) string {
	var lines []string
	for name, v := range rt.verbsAt(l) {
		switch {
		case v.flag != nil:
			lines = append(lines, name+" on|off")
		case v.fill != "":
			if v.fill == "removeTags" || strings.HasPrefix(v.fill, "remove") {
				lines = append(lines, name+" KEY…")
			} else {
				lines = append(lines, name+" KEY=VALUE…")
			}
		case v.put:
			lines = append(lines, strings.TrimSpace(name+" KEY "+usageOf(v.route)))
		default:
			lines = append(lines, strings.TrimSpace(name+" "+usageOf(v.route)))
		}
	}
	if rt.execAttach(l) {
		lines = append(lines, "resize COLS ROWS")
	}
	if isPorts(l) {
		lines = append(lines, "forward", "unforward")
	}
	lines = append(lines, "refresh")
	slices.Sort(lines)
	return strings.Join(lines, "\n") + "\n"
}

// isPorts says whether l is a sandbox's ports/.
func isPorts(l *loc) bool { return l.tn != nil && len(l.rest) == 0 && l.tn.ports != nil }

// execAttach says whether l is an exec whose attach takes resizes.
func (rt *Runtime) execAttach(l *loc) bool {
	if l.tn == nil || len(l.rest) > 0 {
		return false
	}
	r := l.tn.files["attach"]
	return r != nil && r.Annot != nil && r.Annot.Stream == "execstream"
}

// ctl runs one ctl line on the node at l and returns its answer.
func (rt *Runtime) ctl(ctx context.Context, l *loc, line string) (string, error) {
	ws, err := words(line)
	if err != nil || len(ws) == 0 {
		return "", err
	}
	name, rest := ws[0], ws[1:]
	switch {
	case name == "refresh" && len(rest) == 0:
		return "", rt.refresh(ctx, l)
	case name == "resize" && rt.execAttach(l):
		return "", rt.resize(l, rest)
	case name == "forward" && isPorts(l):
		if len(rest) != 0 {
			return "", errors.New("usage: forward")
		}
		return rt.forward(l)
	case name == "unforward" && isPorts(l):
		if len(rest) != 0 {
			return "", errors.New("usage: unforward")
		}
		rt.unforward(l)
		return "", nil
	}
	v := rt.verbsAt(l)[name]
	if v == nil {
		return "", fmt.Errorf("unknown ctl verb %q; reading ctl lists them", name)
	}
	var req *request
	switch {
	case v.flag != nil:
		if len(rest) != 1 || rest[0] != "on" && rest[0] != "off" {
			return "", fmt.Errorf("usage: %s on|off", name)
		}
		return "", rt.setFlag(ctx, l, v.flag, rest[0] == "on")
	case v.fill != "":
		req, err = fillRequest(l, v, rest)
	case v.put:
		if len(rest) == 0 {
			return "", fmt.Errorf("usage: new KEY %s", usageOf(v.route))
		}
		il := &loc{path: join(l.path, escape(rest[0])), segs: append(slices.Clone(l.segs), escape(rest[0])), srv: l.srv, r: l.r, tn: l.tn.item, params: maps.Clone(l.params)}
		il.params[l.tn.item.param] = rest[0]
		a, perr := parseArgs(rest[1:])
		if perr != nil {
			return "", perr
		}
		req, err = build(il, v.route, a)
	default:
		a, perr := parseArgs(rest)
		if perr != nil {
			return "", perr
		}
		if v.route.Form == spec9p.FWrite && a.json == nil && len(a.kv) == 0 {
			// input TEXT…: the words are what is written.
			req = &request{method: "POST", path: l.apiPath(v.route), body: writeBody(v.route.Annot.Write, strings.Join(a.bare, " "))}
		} else {
			req, err = build(l, v.route, a)
		}
	}
	if err != nil {
		return "", err
	}
	if v.route != nil && effect(v.route, "wakes") && v.route.Form == spec9p.FQuery {
		if err := rt.guard(ctx, l, v.route); err != nil {
			return "", err
		}
	}
	b, err := rt.send(ctx, req)
	if err != nil {
		return "", err
	}
	rt.after(l, v)
	return rt.answer(l, v, b), nil
}

// answer is what reading ctl back gives after a verb: for new, the new
// entry's name and then its JSON; else the answer's JSON, if it has one.
func (rt *Runtime) answer(l *loc, v *verb, b []byte) string {
	b = bytes.TrimSpace(b)
	if v.name == "new" && l.tn != nil {
		if val, err := decode(b); err == nil {
			key := l.tn.key
			if key == "" {
				key = "id"
			}
			if k := keyOf(val, key); k != "" {
				return escape(k) + "\n" + string(b)
			}
		}
	}
	return string(b)
}

// after fetches again what a verb changed: the collection after new or
// delete, else the node, in the background. Its events say what changed.
func (rt *Runtime) after(l *loc, v *verb) {
	target := l
	if v.name == "delete" && l.up() != nil {
		target = l.up()
	}
	go func() {
		ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
		defer cancel()
		if v.name == "delete" && l.tn != nil && l.tn.seg == "" && (l.tn.parent == nil || l.tn.parent.liveColl == nil) {
			if l.tn.parent != nil && l.tn.parent.list == nil {
				rt.t.Remove(l.path)
				rt.forget(l.path)
			}
		}
		if o := target.owner(); o != nil && o.tn.liveInto == nil && !rt.wakes(o) {
			if u := rt.peekUnit(o.path); u != nil || v.name == "new" {
				_ = rt.ensure(ctx, rt.unit(o.path), 0)
			}
		}
	}()
}

// fillRequest is a verb that fills one body field: tag k=v… sets setTags,
// untag k… lists removeTags.
func fillRequest(l *loc, v *verb, ws []string) (*request, error) {
	p := v.route.Op.Body.SchemaOrNil().Prop(v.fill)
	if p == nil {
		return nil, fmt.Errorf("%s: the operation has no %s", v.name, v.fill)
	}
	if len(ws) == 0 {
		return nil, fmt.Errorf("usage: %s %s", v.name, map[bool]string{true: "KEY=VALUE…", false: "KEY…"}[p.Schema.Kind == spec9p.Map])
	}
	var val any
	switch p.Schema.Kind {
	case spec9p.Map:
		m := map[string]any{}
		for _, w := range ws {
			k, x, ok := strings.Cut(w, "=")
			if !ok {
				return nil, fmt.Errorf("usage: %s KEY=VALUE…", v.name)
			}
			m[k] = x
		}
		val = m
	case spec9p.Array:
		var arr []any
		for _, w := range ws {
			arr = append(arr, w)
		}
		val = arr
	default:
		val = strings.Join(ws, " ")
	}
	return &request{method: strings.ToUpper(v.route.Op.Method), path: l.apiPath(v.route), body: map[string]any{v.fill: val}}, nil
}

// writeBody is the body a write-only file sends: its bytes as the field
// the annotation names, "input[].text" being {"input": [{"text": …}]}.
func writeBody(spec, text string) any {
	var build func(parts []string) any
	build = func(parts []string) any {
		if len(parts) == 0 {
			return text
		}
		p := parts[0]
		if name, ok := strings.CutSuffix(p, "[]"); ok {
			return map[string]any{name: []any{build(parts[1:])}}
		}
		return map[string]any{p: build(parts[1:])}
	}
	return build(strings.Split(spec, "."))
}

// setFlag PUTs (on) or DELETEs (off) a flag.
func (rt *Runtime) setFlag(ctx context.Context, l *loc, f *flag, on bool) error {
	r := f.put
	if !on {
		r = f.del
	}
	if r == nil {
		return errors.New("it can't be set that way: the API has no operation for it")
	}
	if _, err := rt.send(ctx, &request{method: strings.ToUpper(r.Op.Method), path: l.apiPath(r)}); err != nil {
		return err
	}
	rt.after(l, &verb{})
	return nil
}

// WriteField writes a writable field: a PATCH of that one field, or a flag
// (true PUTs, false DELETEs).
func (rt *Runtime) WriteField(ctx context.Context, dir, name string, value []byte) error {
	l := rt.parse(dir)
	if l.tn == nil || len(l.rest) > 0 {
		return p9.ErrPerm
	}
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	s := string(trimNL(value))
	if f := l.tn.flags[name]; f != nil {
		on, err := strconv.ParseBool(strings.TrimSpace(s))
		if err != nil {
			return fmt.Errorf("%s: write true or false", name)
		}
		return rt.setFlag(ctx, l, f, on)
	}
	r := l.tn.patch
	if r == nil {
		return p9.ErrPerm
	}
	field := name
	if r.Op.Body.SchemaOrNil().Prop(field) == nil {
		field = strings.TrimSuffix(name, "_")
	}
	p := r.Op.Body.SchemaOrNil().Prop(field)
	if p == nil {
		return p9.ErrPerm
	}
	v, err := fileValue(p.Schema, s)
	if err != nil {
		return fmt.Errorf("%s: %v", name, err)
	}
	if _, err := rt.send(ctx, &request{method: strings.ToUpper(r.Op.Method), path: l.apiPath(r), body: map[string]any{field: v}}); err != nil {
		return err
	}
	rt.after(l, &verb{})
	return nil
}

// fileValue reads what was written to a field's file as its schema's
// value: lines for an array, key=value lines for a map, JSON for anything
// else that isn't a scalar.
func fileValue(sc *spec9p.Schema, s string) (any, error) {
	switch {
	case sc.Kind == spec9p.Array && sc.Items != nil && sc.Items.Kind == spec9p.Scalar && !strings.HasPrefix(s, "["):
		arr := []any{}
		for _, line := range strings.Split(s, "\n") {
			if line == "" {
				continue
			}
			x, err := typed(sc.Items, line)
			if err != nil {
				return nil, err
			}
			arr = append(arr, x)
		}
		return arr, nil
	case sc.Kind == spec9p.Map && sc.Values != nil && sc.Values.Kind == spec9p.Scalar && !strings.HasPrefix(s, "{"):
		m := map[string]any{}
		for _, line := range strings.Split(s, "\n") {
			if line == "" {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				return nil, fmt.Errorf("%q is not key=value", line)
			}
			x, err := typed(sc.Values, v)
			if err != nil {
				return nil, err
			}
			m[k] = x
		}
		return m, nil
	case sc.Kind == spec9p.Scalar && sc.Type == "string" && s == "":
		return "", nil
	}
	return typed(sc, s)
}

// refresh fetches l's node again, and everything below it that has been
// fetched, except what has an effect, or is slow (fetched only when its own
// directory is read).
func (rt *Runtime) refresh(ctx context.Context, l *loc) error {
	if l.path == "" || l.path == "servers" {
		poke(rt.kick)
	}
	var errs []error
	if o := l.owner(); o != nil && o.tn.liveInto == nil && !rt.wakes(o) {
		if err := rt.ensure(ctx, rt.unit(o.path), 0); err != nil {
			errs = append(errs, err)
		}
	}
	rt.mu.Lock()
	var below []string
	for p := range rt.units {
		if l.path == "" || strings.HasPrefix(p, l.path+"/") {
			below = append(below, p)
		}
	}
	rt.mu.Unlock()
	slices.Sort(below)
	for _, p := range below {
		u := rt.peekUnit(p)
		if u == nil {
			continue
		}
		u.mu.Lock()
		fetched := !u.fetched.IsZero()
		u.mu.Unlock()
		pl := rt.parse(p)
		if !fetched || pl.tn == nil || len(pl.rest) > 0 {
			continue
		}
		r := rt.fetchRoute(pl)
		if r == nil || r.Annot != nil && len(r.Annot.Effect) > 0 {
			continue
		}
		if err := rt.ensure(ctx, u, 0); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// --- the ctl file

// ctlFile is one open of a ctl: each complete line is run as it is
// written, so a refused line fails that write; reading gives the verbs, or,
// after a write on this open, the last line's answer or error.
type ctlFile struct {
	rt   *Runtime
	l    *loc
	mu   sync.Mutex
	part string
	last string
	used bool
	snap []byte
	// wrote is how much has been written on this open, and base where
	// its answer starts: a client reading with the open's own offset (rc's
	// `{echo verb >[1=0]; cat} <>ctl`) reads from where its write left
	// off, so its first read after a write, at that offset, starts the
	// answer there; one reading at 0 (pread) gets it at 0.
	wrote, base uint64
}

func (c *ctlFile) Read(_ context.Context, off uint64, count uint32) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap == nil && c.used && off == c.wrote {
		c.base = c.wrote
	}
	if off >= c.base {
		off -= c.base
	}
	if off == 0 || c.snap == nil {
		if c.used {
			c.snap = []byte(c.last)
			if len(c.snap) > 0 && c.snap[len(c.snap)-1] != '\n' {
				c.snap = append(c.snap, '\n')
			}
		} else {
			c.snap = []byte(c.rt.ctlUsage(c.l))
		}
	}
	if off >= uint64(len(c.snap)) {
		return nil, nil
	}
	return c.snap[off:min(off+uint64(count), uint64(len(c.snap)))], nil
}

func (c *ctlFile) Write(ctx context.Context, _ uint64, data []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wrote += uint64(len(data))
	c.base = 0
	lines := strings.Split(c.part+string(data), "\n")
	c.part = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		if err := c.apply(ctx, line); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}

func (c *ctlFile) apply(ctx context.Context, line string) error {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	c.used, c.snap = true, nil
	ctx, cancel := context.WithTimeout(ctx, c.rt.o.Timeout)
	defer cancel()
	out, err := c.rt.ctl(ctx, c.l, line)
	if err != nil {
		c.last = "error: " + err.Error()
		return err
	}
	c.last = out
	return nil
}

func (c *ctlFile) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.TrimSpace(c.part) != "" {
		_ = c.apply(context.Background(), c.part)
		c.part = ""
	}
	return nil
}

// resize sends a resize on every attach open on the exec at l.
func (rt *Runtime) resize(l *loc, ws []string) error {
	if len(ws) != 2 {
		return errors.New("usage: resize COLS ROWS")
	}
	cols, err1 := strconv.ParseUint(ws[0], 10, 16)
	rows, err2 := strconv.ParseUint(ws[1], 10, 16)
	if err1 != nil || err2 != nil || cols == 0 || rows == 0 {
		return fmt.Errorf("resize %s %s: want two numbers from 1 to 65535", ws[0], ws[1])
	}
	rt.mu.Lock()
	var open []*discobox.Attach
	for a := range rt.attaches[l.path] {
		open = append(open, a)
	}
	rt.mu.Unlock()
	if len(open) == 0 {
		return errors.New("resize: not attached (open attach first)")
	}
	var errs []error
	for _, a := range open {
		errs = append(errs, a.Resize(uint16(cols), uint16(rows)))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	go rt.fetchScreen(l.path)
	return nil
}
