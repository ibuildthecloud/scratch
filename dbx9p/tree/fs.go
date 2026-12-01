package tree

import (
	"context"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"

	"dbx9p/p9"
)

// Sub is one open of an events file: its own queue, so two readers see the
// same lines and a slow one holds up nobody.
type Sub struct {
	prefix string
	mu     sync.Mutex
	q      []string
	lost   int
	wake   chan struct{}
	part   string // the rest of a line a short read left
}

func (s *Sub) push(line string, max int, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.q) >= max {
		// Past max the reader is told how many it lost, and should read
		// the tree again.
		s.lost += len(s.q) + 1
		s.q = []string{"lost - n=" + strconv.Itoa(s.lost) + " seq=" + strconv.FormatUint(seq, 10) + "\n"}
		return
	}
	s.q = append(s.q, line)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Sub) read(ctx context.Context, count uint32) ([]byte, error) {
	for {
		s.mu.Lock()
		var out []byte
		if s.part != "" {
			k := min(len(s.part), int(count))
			out, s.part = []byte(s.part[:k]), s.part[k:]
			s.mu.Unlock()
			return out, nil
		}
		for len(s.q) > 0 {
			line := s.q[0]
			if len(out)+len(line) > int(count) {
				if len(out) == 0 {
					// A line longer than the read comes back over
					// several reads.
					s.q = s.q[1:]
					out, s.part = []byte(line[:count]), line[count:]
				}
				break
			}
			out = append(out, line...)
			s.q = s.q[1:]
		}
		s.mu.Unlock()
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-s.wake:
		case <-ctx.Done():
			return nil, p9.ErrInterrupt
		}
	}
}

// FS serves the tree over 9P.
type FS struct {
	t   *Tree
	uid string
}

// NewFS serves t, its files owned by the user running this.
func NewFS(t *Tree) *FS {
	uid := "none"
	if u, err := user.Current(); err == nil {
		uid = u.Username
	}
	return &FS{t: t, uid: uid}
}

func (fs *FS) Attach(context.Context, string, string) (p9.File, error) {
	return &file{fs: fs, n: fs.t.root}, nil
}

type file struct {
	fs *FS
	n  *Node
}

func (f *file) Qid() p9.Qid {
	f.fs.t.mu.Lock()
	defer f.fs.t.mu.Unlock()
	return f.qid()
}

func (f *file) qid() p9.Qid {
	if f.n.kind == kDir {
		return p9.Qid{Type: p9.QTDIR, Version: f.n.vers, Path: f.n.qpath}
	}
	return p9.Qid{Type: p9.QTFILE, Version: f.n.vers, Path: f.n.qpath}
}

func (f *file) Stat() p9.Dir {
	f.fs.t.mu.Lock()
	defer f.fs.t.mu.Unlock()
	return f.stat()
}

func (f *file) stat() p9.Dir {
	n := f.n
	d := p9.Dir{Qid: f.qid(), Name: n.name, UID: f.fs.uid, GID: f.fs.uid, MUID: f.fs.uid,
		Mtime: uint32(n.mtime), Atime: uint32(n.mtime)}
	switch n.kind {
	case kDir:
		d.Mode = p9.DMDIR | 0o555
	case kField:
		d.Mode, d.Length = 0o444, uint64(len(n.value))
		if n.value != "" && !strings.HasSuffix(n.value, "\n") {
			d.Length++
		}
		if h := f.fs.t.hook; h != nil && n.parent != nil && h.Writable(n.parent.Path(), n.name) {
			d.Mode = 0o666
		}
	case kGen, kEvents, kStream:
		d.Mode = 0o444
	case kCtl:
		d.Mode = 0o200
	}
	return d
}

func (f *file) Walk(name string) (p9.File, error) {
	t := f.fs.t
	t.mu.Lock()
	n := f.current()
	if n == nil {
		t.mu.Unlock()
		return nil, p9.ErrNotFound
	}
	if n.kind != kDir {
		t.mu.Unlock()
		return nil, p9.ErrNotDir
	}
	if name == ".." {
		t.mu.Unlock()
		if n.parent == nil {
			return f, nil
		}
		return &file{fs: f.fs, n: n.parent}, nil
	}
	h := t.hook
	dir := n.Path()
	t.mu.Unlock()
	if h != nil {
		h.Lookup(context.Background(), dir, name)
	}
	t.mu.Lock()
	if n = f.current(); n == nil {
		t.mu.Unlock()
		return nil, p9.ErrNotFound
	}
	c := n.children[name]
	if c == nil && name == "events" {
		c = eventsOf(n)
	}
	t.mu.Unlock()
	if c != nil {
		return &file{fs: f.fs, n: c}, nil
	}
	if h != nil {
		for _, x := range h.Extras(dir) {
			if x.Name != name {
				continue
			}
			if x.Mount != nil {
				return x.Mount(&file{fs: f.fs, n: n})
			}
			return f.fs.extra(&file{fs: f.fs, n: n}, dir, x), nil
		}
	}
	return nil, p9.ErrNotFound
}

// current is the node f names: its own, or, when that has been dropped
// (a cache evicted, then filled again), the node now at its path. Called
// with mu.
func (f *file) current() *Node {
	if !f.n.gone {
		return f.n
	}
	p := f.n.Path()
	n := f.fs.t.root
	for _, name := range split(p) {
		if n = n.children[name]; n == nil {
			return nil
		}
	}
	if n.kind != f.n.kind {
		return nil
	}
	f.n = n
	return n
}

func (f *file) Open(mode uint8) (p9.Handle, error) {
	t := f.fs.t
	write := mode&3 == p9.OWRITE || mode&3 == p9.ORDWR
	read := mode&3 != p9.OWRITE
	// The hook fills a directory before it is read, and a field before it
	// is opened, without the lock.
	t.mu.Lock()
	h := t.hook
	n := f.current()
	if n == nil {
		t.mu.Unlock()
		return nil, p9.ErrNotFound
	}
	var dir, name string
	if n.parent != nil {
		dir, name = n.parent.Path(), n.name
	}
	k := n.kind
	t.mu.Unlock()
	if h != nil {
		switch k {
		case kDir:
			if write {
				return nil, p9.ErrIsDir
			}
			if err := h.List(context.Background(), n.Path()); err != nil {
				return nil, err
			}
		case kField:
			if write && !h.Writable(dir, name) {
				return nil, p9.ErrPerm
			}
			if read {
				if err := h.OpenField(context.Background(), dir, name); err != nil {
					return nil, err
				}
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if n = f.current(); n == nil {
		return nil, p9.ErrNotFound
	}
	switch n.kind {
	case kDir:
		if write {
			return nil, p9.ErrIsDir
		}
		names := make([]string, 0, len(n.children)+1)
		for name := range n.children {
			names = append(names, name)
		}
		names = append(names, "events")
		slices.Sort(names)
		ents := make([]p9.Dir, 0, len(names))
		for _, name := range names {
			c := n.children[name]
			if c == nil {
				c = eventsOf(n)
			}
			ents = append(ents, (&file{fs: f.fs, n: c}).stat())
		}
		if h != nil {
			p := n.Path()
			t.mu.Unlock()
			xs := h.Extras(p)
			t.mu.Lock()
			for _, x := range xs {
				if n.children[x.Name] == nil {
					ents = append(ents, f.fs.extra(f, p, x).Stat())
				}
			}
		}
		return p9.NewDirReader(ents), nil
	case kField, kGen:
		if write && n.kind == kField && h != nil {
			v := n.value
			if v != "" && !strings.HasSuffix(v, "\n") {
				v += "\n"
			}
			if mode&p9.OTRUNC != 0 {
				v = ""
			}
			return &fieldWriter{t: t, h: h, dir: n.parent.Path(), name: n.name, snap: []byte(v)}, nil
		}
		if write {
			return nil, p9.ErrPerm
		}
		// The content is taken at open, so a read in pieces never mixes
		// two versions.
		v := n.value
		if n.kind == kGen {
			g := n.gen
			t.mu.Unlock()
			v = g()
			t.mu.Lock()
		} else if v != "" && !strings.HasSuffix(v, "\n") {
			v += "\n"
		}
		return &snapshot{b: []byte(v)}, nil
	case kEvents:
		if write {
			return nil, p9.ErrPerm
		}
		s := &Sub{prefix: n.parent.Path(), wake: make(chan struct{}, 1)}
		s.q = []string{"resync " + quotePath(s.prefix) + " seq=" + strconv.FormatUint(t.seq, 10) + "\n"}
		t.subs[s] = struct{}{}
		return &events{t: t, s: s}, nil
	case kCtl:
		if read {
			return nil, p9.ErrPerm
		}
		return &ctl{h: n.ctl}, nil
	case kStream:
		if write {
			return nil, p9.ErrPerm
		}
		open := n.open
		t.mu.Unlock()
		s, err := open()
		t.mu.Lock()
		if err != nil {
			return nil, err
		}
		return &stream{s: s}, nil
	}
	return nil, p9.ErrPerm
}

func quotePath(p string) string {
	if p == "" {
		return "-"
	}
	return Quote(p)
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

type events struct {
	t *Tree
	s *Sub
}

func (e *events) Read(ctx context.Context, _ uint64, count uint32) ([]byte, error) {
	return e.s.read(ctx, count)
}
func (e *events) Write(context.Context, uint64, []byte) (int, error) { return 0, p9.ErrPerm }
func (e *events) Close() error {
	e.t.mu.Lock()
	delete(e.t.subs, e.s)
	e.t.mu.Unlock()
	return nil
}

// stream is an open stream file: reads are the Stream's, writes refused.
type stream struct{ s Stream }

func (s *stream) Read(ctx context.Context, _ uint64, count uint32) ([]byte, error) {
	return s.s.Read(ctx, count)
}
func (s *stream) Write(context.Context, uint64, []byte) (int, error) { return 0, p9.ErrPerm }
func (s *stream) Close() error                                       { return s.s.Close() }

// ctl applies each complete line as its write arrives, so a refused line's
// error goes back to the writer (an error at close is lost on Linux). A line
// split across writes is held until its newline, or applied at close.
type ctl struct {
	h    Ctl
	mu   sync.Mutex
	part string
}

func (c *ctl) Read(context.Context, uint64, uint32) ([]byte, error) { return nil, p9.ErrPerm }

func (c *ctl) Write(ctx context.Context, _ uint64, data []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	buf := c.part + string(data)
	lines := strings.Split(buf, "\n")
	c.part = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		if err := c.apply(ctx, line); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}

func (c *ctl) apply(ctx context.Context, line string) error {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	return c.h(ctx, line)
}

func (c *ctl) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.part != "" {
		// Clunk's context: nothing to cancel it but the call itself.
		_ = c.apply(context.Background(), c.part)
		c.part = ""
	}
	return nil
}
