package specfs

import (
	"bytes"
	"context"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"dbx9p/discobox"
	"dbx9p/p9"
	"dbx9p/spec9p"
)

// The files mirror (x-9p tree): a sandbox's own files as a directory tree,
// rooted where the API roots a relative path, the sandbox user's home. A
// walk is a stat, reading a directory a list, reading a file a read
// through to the API at the read's offset and count (contents are never
// kept), writing a file a PUT of the whole file at close (with ifVersion
// from the open's stat), create a mkdir or an empty write, remove a remove
// (the only place the tree takes rm), and wstat a move or a metadata
// change. Listings and stats are reused for Lazy, then fetched again;
// nothing here is watched or polled. Reads are guarded, as they start a
// stopped sandbox; writes are explicit, and aren't.

// fstat is SandboxFileStat.
type fstat struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	Mode       int64  `json:"mode"`
	ModifiedAt string `json:"modifiedAt"`
	AccessedAt string `json:"accessedAt"`
	Version    string `json:"version"`
}

type mirror struct {
	rt     *Runtime
	l      *loc   // the sandbox's files/: its routes and guard
	key    string // where it's mounted, for the cache and eviction
	base   string // what its root is in the box: "~" (the home) or a directory
	mu     sync.Mutex
	lists  map[string]*mlist // by relative directory
	stats  map[string]*mstat
	parent p9.File
}

type mlist struct {
	at      time.Time
	entries []fstat
}

type mstat struct {
	at time.Time
	st fstat
}

func (rt *Runtime) mirrorRoot(l *loc, parent p9.File) (p9.File, error) {
	return rt.mirrorAt(l, l.path, "~", parent)
}

// mirrorAt is the files API as a tree rooted at base in the box ("~", the
// home, or an absolute directory: a source's), mounted at key, through the
// sandbox's files/ routes at l.
func (rt *Runtime) mirrorAt(l *loc, key, base string, parent p9.File) (p9.File, error) {
	rt.mu.Lock()
	m := rt.mirrors[key]
	if m == nil || m.base != base {
		m = &mirror{rt: rt, l: l, key: key, base: base, lists: map[string]*mlist{}, stats: map[string]*mstat{}}
		rt.mirrors[key] = m
	}
	m.parent = parent
	rt.mu.Unlock()
	rt.touch(key)
	// Walking to files/ calls nothing: the home is a directory. Reading it,
	// or walking further, is what lists or stats (and is guarded).
	return &mfile{m: m, rel: "", st: fstat{Name: "files", Type: "directory", Mode: 0o755}}, nil
}

// apiPath is a relative path as the API takes it: below the home.
func apiPathOf(rel string) string {
	if rel == "" {
		return "~"
	}
	return "~/" + rel
}

// apiPath is rel, a path below the mirror's root, as the API takes it.
func (m *mirror) apiPath(rel string) string {
	if m.base == "" || m.base == "~" {
		return apiPathOf(rel)
	}
	if rel == "" {
		return m.base
	}
	return path.Join(m.base, rel)
}

func (m *mirror) route(role string) *spec9p.Route { return m.l.tn.mirror[role] }

func (m *mirror) guard(ctx context.Context, role string) error {
	r := m.route(role)
	if r == nil {
		return p9.ErrPerm
	}
	return m.rt.guard(ctx, m.l, r)
}

func (m *mirror) call(ctx context.Context, role string, q url.Values, body any) ([]byte, error) {
	r := m.route(role)
	if r == nil {
		return nil, p9.ErrPerm
	}
	req := discobox.Request{Method: strings.ToUpper(r.Op.Method), Path: m.l.apiPath(r), Query: q}
	if body != nil {
		if raw, ok := body.([]byte); ok {
			req.Body, req.ContentType = bytes.NewReader(raw), "application/octet-stream"
		} else {
			b, _ := json.Marshal(body)
			req.Body, req.ContentType = bytes.NewReader(b), "application/json"
		}
	}
	b, _, err := m.rt.c.Bytes(ctx, req)
	return b, apiErr(err)
}

func (m *mirror) stat(ctx context.Context, rel string) (fstat, error) {
	m.mu.Lock()
	if s := m.stats[rel]; s != nil && time.Since(s.at) < m.rt.o.Lazy {
		m.mu.Unlock()
		return s.st, nil
	}
	dir, name := path.Split(rel)
	dir = strings.TrimSuffix(dir, "/")
	if ls := m.lists[dir]; rel != "" && ls != nil && time.Since(ls.at) < m.rt.o.Lazy {
		m.mu.Unlock()
		for _, e := range ls.entries {
			if e.Name == name {
				return e, nil
			}
		}
		return fstat{}, p9.ErrNotFound
	}
	m.mu.Unlock()
	if err := m.guard(ctx, "stat"); err != nil {
		return fstat{}, err
	}
	b, err := m.call(ctx, "stat", url.Values{"path": {m.apiPath(rel)}}, nil)
	if err != nil {
		return fstat{}, err
	}
	var st fstat
	if err := json.Unmarshal(b, &st); err != nil {
		return fstat{}, err
	}
	m.mu.Lock()
	m.stats[rel] = &mstat{time.Now(), st}
	m.mu.Unlock()
	return st, nil
}

func (m *mirror) list(ctx context.Context, rel string) ([]fstat, error) {
	m.mu.Lock()
	if ls := m.lists[rel]; ls != nil && time.Since(ls.at) < m.rt.o.Lazy {
		m.mu.Unlock()
		return ls.entries, nil
	}
	m.mu.Unlock()
	if err := m.guard(ctx, "list"); err != nil {
		return nil, err
	}
	b, err := m.call(ctx, "list", url.Values{"path": {m.apiPath(rel)}}, nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Entries []fstat `json:"entries"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.lists[rel] = &mlist{time.Now(), out.Entries}
	m.mu.Unlock()
	return out.Entries, nil
}

// prune forgets listings and stats past their reuse time.
func (m *mirror) prune(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.lists {
		if now.Sub(v.at) > m.rt.o.Lazy {
			delete(m.lists, k)
		}
	}
	for k, v := range m.stats {
		if now.Sub(v.at) > m.rt.o.Lazy {
			delete(m.stats, k)
		}
	}
}

// changed forgets what was kept about rel and its directory.
func (m *mirror) changed(rel string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir, _ := path.Split(rel)
	delete(m.lists, strings.TrimSuffix(dir, "/"))
	delete(m.lists, rel)
	delete(m.stats, rel)
}

// mfile is a file or directory of the mirror.
type mfile struct {
	m   *mirror
	rel string
	st  fstat
}

func (f *mfile) isDir() bool { return f.st.Type == "directory" }

func (f *mfile) Qid() p9.Qid {
	h := fnv.New64a()
	h.Write([]byte(f.m.key + "\x00" + f.rel))
	v := fnv.New32a()
	v.Write([]byte(f.st.Version))
	q := p9.Qid{Path: h.Sum64() | 1<<62, Version: v.Sum32()}
	if f.isDir() {
		q.Type = p9.QTDIR
	}
	return q
}

func (f *mfile) Stat() p9.Dir {
	name := f.st.Name
	if f.rel == "" {
		name = "files"
	}
	uid := "none"
	d := p9.Dir{Qid: f.Qid(), Name: name, Mode: uint32(f.st.Mode) & 0o777, UID: uid, GID: uid, MUID: uid}
	if t, err := time.Parse(time.RFC3339Nano, f.st.ModifiedAt); err == nil {
		d.Mtime = uint32(t.Unix())
	}
	d.Atime = d.Mtime
	if t, err := time.Parse(time.RFC3339Nano, f.st.AccessedAt); err == nil {
		d.Atime = uint32(t.Unix())
	}
	if f.isDir() {
		d.Mode |= p9.DMDIR
	} else {
		d.Length = uint64(max(f.st.Size, 0))
	}
	return d
}

func (f *mfile) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(f.m.rt.ctx, f.m.rt.o.Timeout)
}

func (f *mfile) Walk(name string) (p9.File, error) {
	if name == ".." {
		if f.rel == "" {
			return f.m.parent, nil
		}
		dir, _ := path.Split(f.rel)
		dir = strings.TrimSuffix(dir, "/")
		ctx, cancel := f.ctx()
		defer cancel()
		st, err := f.m.stat(ctx, dir)
		if err != nil {
			return nil, err
		}
		return &mfile{m: f.m, rel: dir, st: st}, nil
	}
	if !f.isDir() {
		return nil, p9.ErrNotDir
	}
	rel := path.Join(f.rel, name)
	ctx, cancel := f.ctx()
	defer cancel()
	st, err := f.m.stat(ctx, rel)
	if err != nil {
		return nil, err
	}
	f.m.rt.touch(f.m.key)
	return &mfile{m: f.m, rel: rel, st: st}, nil
}

func (f *mfile) Open(mode uint8) (p9.Handle, error) {
	ctx, cancel := f.ctx()
	defer cancel()
	write := mode&3 == p9.OWRITE || mode&3 == p9.ORDWR
	if f.isDir() {
		if write {
			return nil, p9.ErrIsDir
		}
		es, err := f.m.list(ctx, f.rel)
		if err != nil {
			return nil, err
		}
		var ds []p9.Dir
		for _, e := range es {
			ds = append(ds, (&mfile{m: f.m, rel: path.Join(f.rel, e.Name), st: e}).Stat())
		}
		return p9.NewDirReader(ds), nil
	}
	if !write {
		if err := f.m.guard(ctx, "read"); err != nil {
			return nil, err
		}
		return &mread{f: f}, nil
	}
	w := &mwrite{f: f, version: f.st.Version}
	if mode&p9.OTRUNC == 0 && f.st.Size > 0 {
		// Writing into an existing file: its content, once, for this
		// open only.
		if err := f.m.guard(ctx, "read"); err != nil {
			return nil, err
		}
		b, err := f.m.call(ctx, "read", url.Values{"path": {f.m.apiPath(f.rel)}}, nil)
		if err != nil {
			return nil, err
		}
		w.buf = b
	} else {
		w.dirty = mode&p9.OTRUNC != 0
	}
	return w, nil
}

// Create makes a directory (mkdir) or an empty file (a write), and opens
// it.
func (f *mfile) Create(ctx context.Context, name string, perm uint32, mode uint8) (p9.File, p9.Handle, error) {
	if !f.isDir() {
		return nil, nil, p9.ErrNotDir
	}
	rel := path.Join(f.rel, name)
	var b []byte
	var err error
	if perm&p9.DMDIR != 0 {
		b, err = f.m.call(ctx, "mkdir", nil, map[string]any{"path": f.m.apiPath(rel), "mode": perm & 0o777})
	} else {
		q := url.Values{"path": {f.m.apiPath(rel)}, "mode": {strconv.Itoa(int(perm & 0o777))}}
		b, err = f.m.call(ctx, "write", q, []byte{})
	}
	if err != nil {
		return nil, nil, err
	}
	f.m.changed(rel)
	var st fstat
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, nil, err
	}
	nf := &mfile{m: f.m, rel: rel, st: st}
	if perm&p9.DMDIR != 0 {
		return nf, p9.NewDirReader(nil), nil
	}
	return nf, &mwrite{f: nf, version: st.Version}, nil
}

// Remove removes the file: rm here is rm in the sandbox.
func (f *mfile) Remove(ctx context.Context) error {
	if f.rel == "" {
		return p9.ErrPerm
	}
	_, err := f.m.call(ctx, "remove", nil, map[string]any{"path": f.m.apiPath(f.rel)})
	f.m.changed(f.rel)
	return err
}

// Wstat renames (a move within the directory), and sets the mode and the
// modification time; a length is a truncation, which an open with OTRUNC
// has done.
func (f *mfile) Wstat(ctx context.Context, d p9.Dir) error {
	if f.rel == "" {
		return nil
	}
	if d.Name != "" && d.Name != f.st.Name {
		dir, _ := path.Split(f.rel)
		to := path.Join(dir, d.Name)
		if _, err := f.m.call(ctx, "move", nil, map[string]any{"from": f.m.apiPath(f.rel), "to": f.m.apiPath(to)}); err != nil {
			return err
		}
		f.m.changed(f.rel)
		f.m.changed(to)
		f.rel, f.st.Name = to, d.Name
	}
	meta := map[string]any{}
	if d.Mode != ^uint32(0) && d.Mode&0o777 != uint32(f.st.Mode)&0o777 {
		meta["mode"] = d.Mode & 0o777
	}
	if d.Mtime != ^uint32(0) {
		meta["modifiedAt"] = time.Unix(int64(d.Mtime), 0).UTC().Format(time.RFC3339)
	}
	if len(meta) > 0 {
		meta["path"] = f.m.apiPath(f.rel)
		if _, err := f.m.call(ctx, "wstat", nil, meta); err != nil {
			return err
		}
		f.m.changed(f.rel)
	}
	return nil
}

// mread reads a file through to the API: each read is a request for that
// range, so nothing is kept between reads, or opens.
type mread struct{ f *mfile }

func (r *mread) Read(ctx context.Context, off uint64, count uint32) ([]byte, error) {
	q := url.Values{"path": {r.f.m.apiPath(r.f.rel)}, "offset": {strconv.FormatUint(off, 10)}, "length": {strconv.FormatUint(uint64(count), 10)}}
	ctx, cancel := context.WithTimeout(ctx, r.f.m.rt.o.Timeout)
	defer cancel()
	return r.f.m.call(ctx, "read", q, nil)
}
func (r *mread) Write(context.Context, uint64, []byte) (int, error) { return 0, p9.ErrPerm }
func (r *mread) Close() error                                       { return nil }

// mwrite is a file opened for writing: the bytes are kept for this open
// and sent as one write at close, refused if the file changed since the
// open (ifVersion).
type mwrite struct {
	f       *mfile
	version string
	mu      sync.Mutex
	buf     []byte
	dirty   bool
}

func (w *mwrite) Read(_ context.Context, off uint64, count uint32) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if off >= uint64(len(w.buf)) {
		return nil, nil
	}
	return append([]byte(nil), w.buf[off:min(off+uint64(count), uint64(len(w.buf)))]...), nil
}

func (w *mwrite) Write(_ context.Context, off uint64, data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	end := int(off) + len(data)
	if end > len(w.buf) {
		w.buf = append(w.buf, make([]byte, end-len(w.buf))...)
	}
	copy(w.buf[off:], data)
	w.dirty = true
	return len(data), nil
}

func (w *mwrite) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.dirty {
		return nil
	}
	ctx, cancel := w.f.ctx()
	defer cancel()
	q := url.Values{"path": {w.f.m.apiPath(w.f.rel)}}
	if w.version != "" {
		q.Set("ifVersion", w.version)
	}
	_, err := w.f.m.call(ctx, "write", q, append([]byte{}, w.buf...))
	w.f.m.changed(w.f.rel)
	return err
}

// openArchive is sandboxes/SID/archive, beside the mirror: write path=…
// (and preserve=…), then read a tar of it (tar-out); or write path=… on
// its own line and then a tar, which is sent at close (tar-in).
func (rt *Runtime) openArchive(fl *loc) (p9.Handle, error) {
	return &archive{rt: rt, fl: fl}, nil
}

type archive struct {
	rt   *Runtime
	fl   *loc
	mu   sync.Mutex
	args []string
	body []byte
	got  bool
	out  []byte
	err  error
}

func (a *archive) Write(_ context.Context, _ uint64, data []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.args == nil {
		line, rest, _ := strings.Cut(string(data), "\n")
		ws, err := words(line)
		if err != nil {
			return 0, err
		}
		a.args = append([]string{}, ws...)
		a.body = append(a.body, rest...)
		return len(data), nil
	}
	a.body = append(a.body, data...)
	return len(data), nil
}

func (a *archive) query() (url.Values, error) {
	q := url.Values{}
	for _, w := range a.args {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			return nil, errorf("archive: %q is not name=value", w)
		}
		if k == "path" && !strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "~") {
			v = apiPathOf(strings.TrimPrefix(v, "./"))
		}
		q.Set(k, v)
	}
	if q.Get("path") == "" {
		return nil, errorf("archive: write path=… first")
	}
	return q, nil
}

func (a *archive) Read(ctx context.Context, off uint64, count uint32) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.got {
		a.got = true
		m := &mirror{rt: a.rt, l: a.fl}
		q, err := a.query()
		if err == nil {
			err = m.guard(ctx, "tar-out")
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, 4*a.rt.o.Timeout)
			a.out, err = m.call(ctx, "tar-out", q, nil)
			cancel()
		}
		a.err = err
	}
	if a.err != nil {
		return nil, a.err
	}
	if off >= uint64(len(a.out)) {
		return nil, nil
	}
	return a.out[off:min(off+uint64(count), uint64(len(a.out)))], nil
}

func (a *archive) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.got || len(a.body) == 0 {
		return nil
	}
	q, err := a.query()
	if err != nil {
		return err
	}
	m := &mirror{rt: a.rt, l: a.fl}
	ctx, cancel := context.WithTimeout(a.rt.ctx, 4*a.rt.o.Timeout)
	defer cancel()
	r := m.route("tar-in")
	if r == nil {
		return p9.ErrPerm
	}
	_, _, err = a.rt.c.Bytes(ctx, discobox.Request{Method: http.MethodPut, Path: a.fl.apiPath(r), Query: q,
		Body: bytes.NewReader(a.body), ContentType: "application/x-tar"})
	return err
}
