package tree

import (
	"context"
	"hash/fnv"
	"sync"
	"time"

	"dbx9p/p9"
)

// Hook lets something outside the tree fill it as it is used, and serve
// files the tree doesn't hold. A tree without one serves only what has been
// put in it. Every method is called without the tree's lock, so it may
// call the tree, except Writable, which a stat calls with the lock held.
type Hook interface {
	// Lookup is called before a walk from directory dir to name: it can
	// fill dir so that name is there.
	Lookup(ctx context.Context, dir, name string)
	// List is called before directory dir is read. Its error fails the
	// open.
	List(ctx context.Context, dir string) error
	// OpenField is called before a field of dir is opened. Its error fails
	// the open.
	OpenField(ctx context.Context, dir, name string) error
	// Extras are directory dir's files that the tree doesn't hold. A name
	// the tree holds hides an extra of that name.
	Extras(dir string) []Extra
	// Writable says whether dir's field name takes writes. It is called
	// with the tree's lock held and must not call the tree.
	Writable(dir, name string) bool
	// WriteField writes value to dir's field name; its error is the
	// write's.
	WriteField(ctx context.Context, dir, name string, value []byte) error
}

// Extra is a file a Hook serves in a directory.
type Extra struct {
	Name string
	// Perm is the permission bits (0444, 0222, 0666).
	Perm uint32
	// Open opens the file. Its error is the open's.
	Open func(ctx context.Context, mode uint8) (p9.Handle, error)
	// Mount, instead of Open, makes the extra a directory served by
	// another p9.File: walking into it gives what Mount returns, whose ".."
	// should be parent.
	Mount func(parent p9.File) (p9.File, error)
}

// xfile is an Extra as a fid sees it.
type xfile struct {
	fs     *FS
	parent *file
	x      Extra
	qpath  uint64
	mtime  time.Time
}

func (fs *FS) extra(parent *file, dir string, x Extra) *xfile {
	h := fnv.New64a()
	h.Write([]byte(dir + "/" + x.Name))
	// The tree's own qid paths count up from 1; these have the top bit.
	return &xfile{fs: fs, parent: parent, x: x, qpath: h.Sum64() | 1<<63, mtime: time.Now()}
}

func (x *xfile) Qid() p9.Qid {
	if x.x.Mount != nil {
		return p9.Qid{Type: p9.QTDIR, Path: x.qpath}
	}
	return p9.Qid{Type: p9.QTFILE, Path: x.qpath}
}

func (x *xfile) Stat() p9.Dir {
	d := p9.Dir{Qid: x.Qid(), Name: x.x.Name, Mode: x.x.Perm, UID: x.fs.uid, GID: x.fs.uid, MUID: x.fs.uid,
		Mtime: uint32(x.mtime.Unix()), Atime: uint32(x.mtime.Unix())}
	if x.x.Mount != nil {
		d.Mode |= p9.DMDIR
	}
	return d
}

func (x *xfile) Walk(name string) (p9.File, error) {
	if x.x.Mount != nil {
		m, err := x.x.Mount(x.parent)
		if err != nil {
			return nil, err
		}
		return m.Walk(name)
	}
	return nil, p9.ErrNotDir
}

func (x *xfile) Open(mode uint8) (p9.Handle, error) {
	if x.x.Mount != nil {
		m, err := x.x.Mount(x.parent)
		if err != nil {
			return nil, err
		}
		return m.Open(mode)
	}
	if x.x.Open == nil {
		return nil, p9.ErrPerm
	}
	write := mode&3 == p9.OWRITE || mode&3 == p9.ORDWR
	read := mode&3 != p9.OWRITE
	if write && x.x.Perm&0o222 == 0 || read && x.x.Perm&0o444 == 0 {
		return nil, p9.ErrPerm
	}
	return x.x.Open(context.Background(), mode)
}

// fieldWriter is a writable field opened for writing: the bytes written go
// to the hook, a complete value (ending in a newline) on the write that
// completes it, so its refusal is that write's error; what is left at close
// goes then.
type fieldWriter struct {
	t     *Tree
	h     Hook
	dir   string
	name  string
	snap  []byte
	mu    sync.Mutex
	buf   []byte
	dirty bool
}

func (w *fieldWriter) Read(_ context.Context, off uint64, count uint32) ([]byte, error) {
	if off >= uint64(len(w.snap)) {
		return nil, nil
	}
	return w.snap[off:min(off+uint64(count), uint64(len(w.snap)))], nil
}

func (w *fieldWriter) Write(ctx context.Context, off uint64, data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if off == 0 {
		w.buf = nil
	}
	w.buf = append(w.buf, data...)
	w.dirty = true
	if len(w.buf) > 0 && w.buf[len(w.buf)-1] == '\n' {
		w.dirty = false
		if err := w.h.WriteField(ctx, w.dir, w.name, w.buf); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}

func (w *fieldWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dirty {
		w.dirty = false
		return w.h.WriteField(context.Background(), w.dir, w.name, w.buf)
	}
	return nil
}
