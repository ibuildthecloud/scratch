package specfs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"dbx9p/discobox"
	"dbx9p/p9"
	"dbx9p/spec9p"
	"dbx9p/tree"
)

// Extras are the files of dir the tree doesn't hold: ctl, json and sync,
// the files of the node's operations (logs, query files, streams, write
// files), its write-only fields, a files mirror, and the hand-written
// views.
func (rt *Runtime) Extras(dir string) []tree.Extra {
	l := rt.parse(dir)
	var xs []tree.Extra
	add := func(name string, perm uint32, open func(ctx context.Context, mode uint8) (p9.Handle, error)) {
		xs = append(xs, tree.Extra{Name: name, Perm: perm, Open: open})
	}
	add("ctl", 0o666, func(context.Context, uint8) (p9.Handle, error) { return &ctlFile{rt: rt, l: l}, nil })
	add("sync", 0o444, func(context.Context, uint8) (p9.Handle, error) {
		return &snapshot{b: []byte(rt.syncText(l))}, nil
	})
	if l.srv == nil {
		return xs
	}
	if len(l.segs) == 2 {
		add("json", 0o444, func(context.Context, uint8) (p9.Handle, error) {
			l.srv.mu.Lock()
			b, _ := json.Marshal(map[string]any{"name": l.srv.name, "address": l.srv.addr, "id": l.srv.id, "primary": l.srv.primary})
			l.srv.mu.Unlock()
			return &snapshot{b: append(b, '\n')}, nil
		})
	}
	if l.tn == nil {
		return xs
	}
	if o := l.owner(); o != nil {
		perm := uint32(0o444)
		if len(l.rest) == 0 && l.tn.patch != nil {
			perm = 0o666
		}
		add("json", perm, func(ctx context.Context, mode uint8) (p9.Handle, error) { return rt.openJSON(l, o, mode) })
	}
	if len(l.rest) > 0 {
		return xs
	}
	n := l.tn
	for name, r := range n.files {
		r := r
		perm := uint32(0o444)
		switch r.Form {
		case spec9p.FQuery, spec9p.FLog:
			perm = 0o666
		case spec9p.FWrite:
			perm = 0o222
		case spec9p.FStream:
			if r.Annot != nil && r.Annot.Stream == "execstream" {
				perm = 0o666
			}
		}
		add(name, perm, func(ctx context.Context, mode uint8) (p9.Handle, error) { return rt.openFile(l, r, mode) })
	}
	for name := range n.writeOnly {
		name := name
		add(name, 0o222, func(context.Context, uint8) (p9.Handle, error) {
			return &writeOnly{rt: rt, l: l, name: name}, nil
		})
	}
	for name, c := range n.static {
		if c.mirror == nil {
			continue
		}
		cl := &loc{path: join(l.path, name), segs: append(append([]string{}, l.segs...), name), srv: l.srv, r: l.r, tn: c, params: l.params}
		xs = append(xs, tree.Extra{Name: name, Perm: 0o777, Mount: func(parent p9.File) (p9.File, error) {
			return rt.mirrorRoot(cl, parent)
		}})
		if c.mirror["tar-out"] != nil || c.mirror["tar-in"] != nil {
			add("archive", 0o666, func(context.Context, uint8) (p9.Handle, error) { return rt.openArchive(cl) })
		}
	}
	// sources/SLUG/files: the files API rooted where the source is in the
	// box (its directory, from the sandbox's config), through the
	// sandbox's own files/ routes and guard.
	if len(l.segs) >= 2 && l.segs[len(l.segs)-2] == "sources" {
		if dir := rt.t.Get(l.path, "directory"); dir != "" {
			if sb := l.up(); sb != nil {
				if sb = sb.up(); sb != nil && sb.tn != nil {
					if c := sb.tn.static["files"]; c != nil && c.mirror != nil {
						fl := &loc{path: join(sb.path, "files"), segs: append(append([]string{}, sb.segs...), "files"), srv: sb.srv, r: sb.r, tn: c, params: sb.params}
						key := join(l.path, "files")
						xs = append(xs, tree.Extra{Name: "files", Perm: 0o777, Mount: func(parent p9.File) (p9.File, error) {
							return rt.mirrorAt(fl, key, dir, parent)
						}})
					}
				}
			}
		}
	}
	if c := n.static["sandboxes"]; c != nil && c.liveColl != nil {
		add("index", 0o444, func(ctx context.Context, _ uint8) (p9.Handle, error) { return rt.openIndex(l.path + "/sandboxes") })
	}
	return xs
}

type snapshot struct{ b []byte }

func (s *snapshot) Read(_ context.Context, off uint64, count uint32) ([]byte, error) {
	if off >= uint64(len(s.b)) {
		return nil, nil
	}
	return s.b[off:min(off+uint64(count), uint64(len(s.b)))], nil
}
func (s *snapshot) Write(context.Context, uint64, []byte) (int, error) { return 0, p9.ErrPerm }
func (s *snapshot) Close() error                                       { return nil }

// openJSON opens a node's json: its value as last fetched (fetched now if
// that is older than Lazy). Written, it is a whole PATCH.
func (rt *Runtime) openJSON(l, o *loc, mode uint8) (p9.Handle, error) {
	write := mode&3 == p9.OWRITE || mode&3 == p9.ORDWR
	if write {
		if l.tn.patch == nil || len(l.rest) > 0 {
			return nil, p9.ErrPerm
		}
		return &jsonWriter{rt: rt, l: l}, nil
	}
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	if o.tn.liveInto != nil {
		return &snapshot{b: rt.liveJSON(l)}, nil
	}
	if rt.wakes(o) {
		if err := rt.guard(ctx, o, rt.fetchRoute(o)); err != nil {
			return nil, err
		}
	}
	u := rt.unit(o.path)
	if err := rt.softErr(u, rt.ensureOwner(ctx, o, u)); err != nil {
		return nil, err
	}
	raw, err := rt.rawOf(ctx, o, u)
	if err != nil {
		return nil, err
	}
	rest := l.segs[len(o.segs):]
	if len(rest) == 0 {
		return &snapshot{b: append(bytes.TrimSpace(raw), '\n')}, nil
	}
	v, err := decode(raw)
	if err != nil {
		return nil, err
	}
	x, ok := navigate(v, layoutOf(o.tn), rest)
	if !ok {
		return &snapshot{b: []byte("null\n")}, nil
	}
	b, _ := json.Marshal(x)
	return &snapshot{b: append(b, '\n')}, nil
}

// liveJSON is a live directory's data as JSON, from the tree.
func (rt *Runtime) liveJSON(l *loc) []byte {
	var walk func(p string) map[string]any
	walk = func(p string) map[string]any {
		m := map[string]any{}
		for k, v := range rt.t.Fields(p) {
			m[k] = strings.TrimSuffix(v, "\n")
		}
		for _, c := range rt.t.Children(p) {
			m[c] = walk(p + "/" + c)
		}
		return m
	}
	b, _ := json.Marshal(walk(l.path))
	return append(b, '\n')
}

type jsonWriter struct {
	rt  *Runtime
	l   *loc
	buf []byte
}

func (w *jsonWriter) Read(context.Context, uint64, uint32) ([]byte, error) { return nil, nil }
func (w *jsonWriter) Write(_ context.Context, off uint64, data []byte) (int, error) {
	if off == 0 {
		w.buf = nil
	}
	w.buf = append(w.buf, data...)
	return len(data), nil
}
func (w *jsonWriter) Close() error {
	if len(bytes.TrimSpace(w.buf)) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(w.rt.ctx, w.rt.o.Timeout)
	defer cancel()
	_, err := w.rt.ctl(ctx, w.l, "patch "+string(bytes.TrimSpace(w.buf)))
	return err
}

// writeOnly is a PATCH field the node doesn't have to read (setTags): each
// write is one PATCH of it.
type writeOnly struct {
	rt   *Runtime
	l    *loc
	name string
}

func (w *writeOnly) Read(context.Context, uint64, uint32) ([]byte, error) { return nil, p9.ErrPerm }
func (w *writeOnly) Write(ctx context.Context, _ uint64, data []byte) (int, error) {
	r := w.l.tn.patch
	p := r.Op.Body.SchemaOrNil().Prop(w.name)
	v, err := fileValue(p.Schema, string(trimNL(data)))
	if err != nil {
		return 0, fmt.Errorf("%s: %v", w.name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, w.rt.o.Timeout)
	defer cancel()
	if _, err := w.rt.send(ctx, &request{method: strings.ToUpper(r.Op.Method), path: w.l.apiPath(r), body: map[string]any{w.name: v}}); err != nil {
		return 0, err
	}
	w.rt.after(w.l, &verb{})
	return len(data), nil
}
func (w *writeOnly) Close() error { return nil }

// --- guards

// guard checks, fresh, the conditions an operation with an effect needs
// before it runs: the guard of each item above it (a sandbox's
// live/displayState=running) and its own (an exec's status=running).
func (rt *Runtime) guard(ctx context.Context, l *loc, r *spec9p.Route) error {
	if !effect(r, "wakes", "relaunches") {
		return nil
	}
	type clause struct {
		at   *loc
		expr string
	}
	var cs []clause
	base := l
	if len(l.rest) > 0 {
		base = rt.parse(l.base())
	}
	for a := base; a != nil && a.tn != nil; a = a.up() {
		if g := a.tn.get; g != nil && g != r && g.Annot != nil && g.Annot.Guard != "" {
			cs = append([]clause{{a, g.Annot.Guard}}, cs...)
		}
	}
	if r.Annot != nil && r.Annot.Guard != "" {
		at := base
		if o := base.owner(); o != nil {
			at = o
		}
		cs = append(cs, clause{at, r.Annot.Guard})
	}
	for _, c := range cs {
		for _, cond := range strings.Split(c.expr, ";") {
			file, want, ok := strings.Cut(strings.TrimSpace(cond), "=")
			if !ok {
				continue
			}
			got, err := rt.fresh(ctx, c.at, file)
			if err != nil {
				return fmt.Errorf("can't check %s/%s: %w", c.at.path, file, err)
			}
			if !contains(strings.Split(want, ","), got) {
				hint := ""
				if c.at.tn.verbs["start"] != nil {
					hint = "; echo start >" + c.at.path + "/ctl starts it"
				}
				if got == "" {
					got = "unknown"
				}
				return fmt.Errorf("%s is %s, not %s: %s would start it%s", file, got, want, r.Op.ID, hint)
			}
		}
	}
	return nil
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// fresh reads a guard's file below the node at, fresh: from its live
// stream when a live stream fills it (and is up), else from a GET now.
func (rt *Runtime) fresh(ctx context.Context, at *loc, file string) (string, error) {
	p := join(at.path, file)
	dir, name := p[:strings.LastIndex(p, "/")], p[strings.LastIndex(p, "/")+1:]
	fl := rt.parse(dir)
	if fl.tn != nil && fl.tn.liveInto != nil {
		if !rt.liveUp(fl) {
			return "", errors.New("its event stream isn't live")
		}
		return strings.TrimSpace(rt.t.Get(dir, name)), nil
	}
	if o := fl.owner(); o != nil && !rt.wakes(o) {
		if err := rt.ensure(ctx, rt.unit(o.path), 0); err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(rt.t.Get(dir, name)), nil
}

// --- operation files

// openFile opens one of a node's operation files.
func (rt *Runtime) openFile(l *loc, r *spec9p.Route, mode uint8) (p9.Handle, error) {
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	rt.touch(l.path)
	write := mode&3 == p9.OWRITE || mode&3 == p9.ORDWR
	read := mode&3 != p9.OWRITE
	if read && effect(r, "wakes", "relaunches") {
		if err := rt.guard(ctx, l, r); err != nil {
			return nil, err
		}
	}
	a := r.Annot
	switch {
	case r.Form == spec9p.FStream && a != nil && a.Stream == "execstream":
		return rt.openAttach(l, r, write)
	case r.Form == spec9p.FStream || r.Form == spec9p.FLive:
		if write {
			return nil, p9.ErrPerm
		}
		return rt.openSSE(l, r)
	case r.Form == spec9p.FWrite:
		if read {
			return nil, p9.ErrPerm
		}
		return &writeFile{rt: rt, l: l, r: r}, nil
	case r.Form == spec9p.FQuery, r.Form == spec9p.FLog, r.Form == spec9p.FFile:
		if write && r.Form == spec9p.FFile {
			return nil, p9.ErrPerm
		}
		return &queryFile{rt: rt, l: l, r: r, release: rt.hold(l.path)}, nil
	}
	return nil, p9.ErrPerm
}

// queryFile is an open log, query or content file: arguments written
// first, on the same open, then the answer read, fetched at the first read
// and kept only for this open.
type queryFile struct {
	rt      *Runtime
	l       *loc
	r       *spec9p.Route
	mu      sync.Mutex
	args    []string
	tail    []byte // bytes written after the arguments' line (a body)
	answer  []byte
	done    bool
	err     error
	release func()
}

func (q *queryFile) Write(_ context.Context, off uint64, data []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.done {
		// Writing again starts another question.
		q.done, q.answer, q.args, q.tail = false, nil, nil, nil
	}
	s := string(data)
	if q.args == nil {
		line, rest, _ := strings.Cut(s, "\n")
		ws, err := words(line)
		if err != nil {
			return 0, err
		}
		q.args = append(ws, "")[:len(ws)]
		if q.args == nil {
			q.args = []string{}
		}
		q.tail = append(q.tail, rest...)
	} else {
		q.tail = append(q.tail, data...)
	}
	return len(data), nil
}

func (q *queryFile) Read(ctx context.Context, off uint64, count uint32) ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.done {
		q.done = true
		ctx, cancel := context.WithTimeout(ctx, 2*q.rt.o.Timeout)
		q.answer, q.err = q.rt.ask(ctx, q.l, q.r, q.args, q.tail)
		cancel()
	}
	if q.err != nil {
		return nil, q.err
	}
	if off >= uint64(len(q.answer)) {
		return nil, nil
	}
	return q.answer[off:min(off+uint64(count), uint64(len(q.answer)))], nil
}

func (q *queryFile) Close() error {
	q.release()
	return nil
}

// ask sends a query, log or content operation with the arguments written.
func (rt *Runtime) ask(ctx context.Context, l *loc, r *spec9p.Route, ws []string, tail []byte) ([]byte, error) {
	a, err := parseArgs(ws)
	if err != nil {
		return nil, err
	}
	req, err := build(l, r, a)
	if err != nil {
		return nil, err
	}
	if len(tail) > 0 && r.Op.Body != nil && r.Op.Body.Schema != nil && r.Op.Body.Schema.Kind == spec9p.Binary {
		req.raw, req.ctype, req.body = tail, r.Op.Body.Type, nil
	}
	if r.Form != spec9p.FLog {
		b, err := rt.send(ctx, req)
		if err != nil {
			return nil, apiErr(err)
		}
		if len(b) > 0 && b[len(b)-1] != '\n' && json.Valid(b) {
			b = append(b, '\n')
		}
		return b, nil
	}
	return rt.readLog(ctx, r, req)
}

// readLog reads a log: its records, newest last, one JSON object per line
// (or, for log: FIELD, that field of each, decoded, concatenated), the
// listing's other fields last as # NAME=JSON. With after and a limit, pages
// are followed while one comes back full.
func (rt *Runtime) readLog(ctx context.Context, r *spec9p.Route, req *request) ([]byte, error) {
	var out bytes.Buffer
	var tail []string
	field := ""
	if r.Annot != nil && r.Annot.Log != "" && r.Annot.Log != "lines" {
		field = r.Annot.Log
	}
	prop, _, _ := r.Op.Response.SchemaOrNil().Records()
	hasAfter := false
	for _, q := range r.Op.Query() {
		hasAfter = hasAfter || q.Name == "after"
	}
	limit, _ := strconv.Atoi(req.query.Get("limit"))
	for page := 0; page < 50; page++ {
		b, err := rt.send(ctx, req)
		if err != nil {
			return nil, apiErr(err)
		}
		v, err := decode(b)
		if err != nil {
			return nil, err
		}
		var recs []any
		if arr, ok := v.([]any); ok {
			recs = arr
		} else if m, ok := v.(map[string]any); ok {
			recs, _ = m[prop].([]any)
			tail = tail[:0]
			for k, x := range m {
				if k != prop {
					jb, _ := json.Marshal(x)
					tail = append(tail, "# "+k+"="+string(jb)+"\n")
				}
			}
		}
		for _, rec := range recs {
			if field != "" {
				m, _ := rec.(map[string]any)
				s := scalar(m[field])
				if fs := r.Op.Response.SchemaOrNil(); fs != nil {
					if _, item, ok := fs.Records(); ok {
						if p := item.Prop(field); p != nil && p.Schema.Format == "byte" {
							if d, err := base64.StdEncoding.DecodeString(s); err == nil {
								s = string(d)
							}
						}
					}
				}
				out.WriteString(s)
				continue
			}
			jb, _ := json.Marshal(rec)
			out.Write(jb)
			out.WriteByte('\n')
		}
		if !hasAfter || limit == 0 || len(recs) < limit || len(recs) == 0 {
			break
		}
		last, _ := recs[len(recs)-1].(map[string]any)
		id := scalar(last["id"])
		if id == "" {
			break
		}
		req.query.Set("after", id)
	}
	for _, t := range tail {
		out.WriteString(t)
	}
	return out.Bytes(), nil
}

// writeFile is a write-only file: each write is one request, its bytes the
// body field the annotation names.
type writeFile struct {
	rt *Runtime
	l  *loc
	r  *spec9p.Route
}

func (w *writeFile) Read(context.Context, uint64, uint32) ([]byte, error) { return nil, p9.ErrPerm }
func (w *writeFile) Write(ctx context.Context, _ uint64, data []byte) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, w.rt.o.Timeout)
	defer cancel()
	req := &request{method: strings.ToUpper(w.r.Op.Method), path: w.l.apiPath(w.r), body: writeBody(w.r.Annot.Write, string(data))}
	if _, err := w.rt.send(ctx, req); err != nil {
		return 0, err
	}
	return len(data), nil
}
func (w *writeFile) Close() error { return nil }

// openSSE opens an event stream: each open is a connection, and a read
// gives what has arrived, as the server sent it.
func (rt *Runtime) openSSE(l *loc, r *spec9p.Route) (p9.Handle, error) {
	ctx, cancel := context.WithCancel(rt.ctx)
	resp, err := rt.c.Do(ctx, discobox.Request{Method: http.MethodGet, Path: l.apiPath(r), Stream: true,
		Header: http.Header{"Accept": {"text/event-stream"}}})
	if err != nil {
		cancel()
		return nil, apiErr(err)
	}
	return &byteStream{body: resp.Body, cancel: cancel, release: rt.hold(l.path)}, nil
}

// byteStream is an HTTP body read as it arrives.
type byteStream struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	release func()
	mu      sync.Mutex
}

func (s *byteStream) Read(ctx context.Context, _ uint64, count uint32) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := make([]byte, count)
	type res struct {
		n   int
		err error
	}
	ch := make(chan res, 1)
	go func() {
		n, err := s.body.Read(buf)
		ch <- res{n, err}
	}()
	select {
	case r := <-ch:
		if r.n > 0 {
			return buf[:r.n], nil
		}
		if r.err == io.EOF || r.err == nil {
			return nil, nil
		}
		return nil, r.err
	case <-ctx.Done():
		// A flush ends the read; the body stays open, and the pending
		// read's bytes are lost with it, so the stream ends too.
		s.cancel()
		<-ch
		return nil, p9.ErrInterrupt
	}
}

func (s *byteStream) Write(context.Context, uint64, []byte) (int, error) { return 0, p9.ErrPerm }
func (s *byteStream) Close() error {
	s.cancel()
	err := s.body.Close()
	s.release()
	return err
}

// --- attach: the execstream codec

// openAttach attaches to a terminal exec for one open: a websocket of its
// own (?replay=true, so reads begin with the screen dump). Opened for
// writing too, writes are input frames on the same attach; opened only for
// reading it never sends input. The guards (the sandbox running, the exec
// running, read fresh) have been checked, and an ended attach is never
// reopened: the read ends.
func (rt *Runtime) openAttach(l *loc, r *spec9p.Route, write bool) (p9.Handle, error) {
	path := l.apiPath(r) + "?replay=true"
	a := discobox.NewAttach(rt.ctx, func(ctx context.Context) (*websocket.Conn, error) {
		return rt.c.Dial(ctx, path)
	})
	release := rt.hold(l.path)
	rt.mu.Lock()
	if rt.attaches[l.path] == nil {
		rt.attaches[l.path] = map[*discobox.Attach]bool{}
	}
	rt.attaches[l.path][a] = true
	rt.mu.Unlock()
	stop := rt.watchScreen(l.path)
	a.OnClose = func() {
		rt.mu.Lock()
		delete(rt.attaches[l.path], a)
		if len(rt.attaches[l.path]) == 0 {
			delete(rt.attaches, l.path)
		}
		rt.mu.Unlock()
		stop()
		release()
	}
	return &attachFile{a: a, write: write}, nil
}

type attachFile struct {
	a     *discobox.Attach
	write bool
}

func (f *attachFile) Read(ctx context.Context, _ uint64, count uint32) ([]byte, error) {
	return f.a.Read(ctx, count)
}

func (f *attachFile) Write(_ context.Context, _ uint64, data []byte) (int, error) {
	if !f.write {
		return 0, p9.ErrPerm
	}
	if err := f.a.Input(data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (f *attachFile) Close() error { return f.a.Close() }

// screenWatch reads an exec's screen while an attach is open on it.
type screenWatch struct {
	n      int
	cancel context.CancelFunc
}

func (rt *Runtime) watchScreen(exec string) func() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	w := rt.screens[exec]
	if w == nil {
		ctx, cancel := context.WithCancel(rt.ctx)
		w = &screenWatch{cancel: cancel}
		rt.screens[exec] = w
		go func() {
			t := time.NewTicker(rt.o.ScreenPoll)
			defer t.Stop()
			for {
				rt.fetchScreen(exec)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	w.n++
	var once sync.Once
	return func() {
		once.Do(func() {
			rt.mu.Lock()
			defer rt.mu.Unlock()
			if w.n--; w.n == 0 {
				w.cancel()
				delete(rt.screens, exec)
			}
		})
	}
}

// fetchScreen reads the exec's screen (cols, rows): an attach isn't told
// when another client resizes the terminal. Reading it neither attaches
// nor resizes.
func (rt *Runtime) fetchScreen(exec string) {
	l := rt.parse(exec + "/screen")
	if l.tn == nil || l.tn.get == nil || len(l.rest) > 0 || rt.wakes(l) {
		return
	}
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	_ = rt.ensure(ctx, rt.unit(l.path), 0)
}

// --- hand-written views

// openIndex is a project's sandboxes as TSV, newest first, ready for a
// uitree list's items: id, live/name, the title (meta/name, else
// displayName, else the name), live/displayState, live/program/state,
// live/parentSandboxId, createdAt. The listing it needs for titles is
// fetched when older than its poll interval.
func (rt *Runtime) openIndex(coll string) (p9.Handle, error) {
	l := rt.parse(coll)
	release := rt.hold(coll)
	defer release()
	if l.tn != nil && l.tn.list != nil {
		ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
		u := rt.unit(coll)
		_ = rt.ensure(ctx, u, rt.maxAge(l.tn.list))
		cancel()
	}
	rt.waitLive(rt.ctx, l)
	type row struct {
		id, created string
		cols        []string
	}
	var rows []row
	clean := strings.NewReplacer("\t", " ", "\n", " ")
	for _, id := range rt.t.Children(coll) {
		p := coll + "/" + id
		f, live := rt.t.Fields(p), rt.t.Fields(p+"/live")
		meta := rt.t.Fields(p + "/meta")
		prog := rt.t.Fields(p + "/live/program")
		name := live["name"]
		title := meta["name"]
		if title == "" {
			title = f["displayName"]
		}
		if title == "" {
			title = name
		}
		created := utc(f["createdAt"])
		if created == "" {
			created = utc(live["at"])
		}
		rows = append(rows, row{id, created, []string{id, name, title, live["displayState"], prog["state"], live["parentSandboxId"], created}})
	}
	sortRows := func(a, b row) int {
		if a.created != b.created {
			return strings.Compare(b.created, a.created)
		}
		return strings.Compare(a.id, b.id)
	}
	slices.SortFunc(rows, sortRows)
	var b strings.Builder
	for _, r := range rows {
		for i, c := range r.cols {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(clean.Replace(c))
		}
		b.WriteByte('\n')
	}
	return &snapshot{b: []byte(b.String())}, nil
}

// utc writes a time in UTC, so times from the listing and the stream sort
// as text.
func utc(s string) string {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return strings.TrimSpace(s)
	}
	return t.UTC().Format(time.RFC3339)
}

// fillFrom fills a hand-written listing: a sandbox's sources/, the slugs
// its config names (config.source.slug and each
// config.sourceCodeReferences[*].slug), each with where it is in the box
// (`directory`: its destination.directory, else its key), `primary` and
// `purpose`. A source's files are under sources/SLUG/files (Extras).
func (rt *Runtime) fillFrom(ctx context.Context, l *loc) error {
	if l.tn.ports != nil {
		return rt.fillPorts(ctx, l)
	}
	item := l.up()
	if item == nil {
		return nil
	}
	o := item.owner()
	if o == nil {
		return nil
	}
	u := rt.unit(o.path)
	if err := rt.softErr(u, rt.ensureOwner(ctx, o, u)); err != nil {
		return err
	}
	raw, err := rt.rawOf(ctx, o, u)
	if err != nil {
		return err
	}
	v, _ := decode(raw)
	m, _ := v.(map[string]any)
	cfg, _ := m["config"].(map[string]any)
	slugs := map[string]bool{}
	fields := map[string]map[string]string{}
	add := func(src map[string]any, key string, primary bool) {
		s := scalar(src["slug"])
		if s == "" {
			return
		}
		dir := key
		if d, ok := src["destination"].(map[string]any); ok && scalar(d["directory"]) != "" {
			dir = scalar(d["directory"])
		}
		p := "false"
		if primary {
			p = "true"
		}
		slugs[escape(s)] = true
		fields[escape(s)] = map[string]string{"slug": s, "directory": dir, "primary": p, "purpose": scalar(src["purpose"])}
	}
	if src, ok := cfg["source"].(map[string]any); ok {
		add(src, "", true)
	}
	if refs, ok := cfg["sourceCodeReferences"].(map[string]any); ok {
		for k, r := range refs {
			if rm, ok := r.(map[string]any); ok {
				add(rm, k, false)
			}
		}
	}
	for _, s := range sortedNames(slugs) {
		rt.t.Update(l.path+"/"+s, fields[s])
	}
	rt.removeOthers(l.path, slugs)
	return nil
}
