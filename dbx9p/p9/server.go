package p9

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strings"
	"sync"
)

// FS is a file tree a connection attaches to.
type FS interface {
	Attach(ctx context.Context, uname, aname string) (File, error)
}

// File is a file or directory as a fid sees it before it is opened.
type File interface {
	Qid() Qid
	Stat() Dir
	// Walk is the child called name; ".." is the parent, the root's own.
	Walk(name string) (File, error)
	Open(mode uint8) (Handle, error)
}

// Creator is a directory that can make files in it (Tcreate). The new file
// is returned opened with mode.
type Creator interface {
	Create(ctx context.Context, name string, perm uint32, mode uint8) (File, Handle, error)
}

// Remover is a file that can be removed (Tremove). A file that isn't one
// refuses it.
type Remover interface {
	Remove(ctx context.Context) error
}

// Wstater is a file that takes a wstat. Fields a client leaves alone are
// all ones (~0) or empty, as 9P says. A file that isn't one takes every
// wstat as done.
type Wstater interface {
	Wstat(ctx context.Context, d Dir) error
}

// Handle is an opened file. Read and Write may block until ctx ends, which a
// Tflush or the connection closing does.
type Handle interface {
	Read(ctx context.Context, offset uint64, count uint32) ([]byte, error)
	Write(ctx context.Context, offset uint64, data []byte) (int, error)
	Close() error
}

// Error strings, as Plan 9 spells them, so a client's own checks match.
var (
	ErrNotFound  = errors.New("file does not exist")
	ErrPerm      = errors.New("permission denied")
	ErrIsDir     = errors.New("is a directory")
	ErrNotDir    = errors.New("not a directory")
	ErrBadFid    = errors.New("unknown fid")
	ErrFidInUse  = errors.New("fid already in use")
	ErrNotOpen   = errors.New("file not open")
	ErrOpen      = errors.New("file already open")
	ErrInterrupt = errors.New("interrupted")
)

const maxMsize = 128*1024 + IOHDRSZ

// Serve answers 9P on every connection l accepts until l is closed.
func Serve(ctx context.Context, l net.Listener, fs FS) error {
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go ServeConn(ctx, c, fs)
	}
}

type fid struct {
	file   File
	handle Handle
	mode   uint8
}

type pending struct {
	cancel  context.CancelFunc
	flushed bool
	done    chan struct{}
}

type conn struct {
	rw    io.ReadWriteCloser
	fs    FS
	ctx   context.Context
	msize uint32

	wmu sync.Mutex // one message on the wire at a time
	w   *bufio.Writer

	mu      sync.Mutex
	fids    map[uint32]*fid
	pending map[uint16]*pending
}

// ServeConn answers 9P on one connection until it ends.
func ServeConn(ctx context.Context, rw io.ReadWriteCloser, fs FS) {
	ctx, cancel := context.WithCancel(ctx)
	c := &conn{rw: rw, fs: fs, ctx: ctx, msize: maxMsize, w: bufio.NewWriter(rw),
		fids: map[uint32]*fid{}, pending: map[uint16]*pending{}}
	defer func() {
		cancel()
		_ = rw.Close()
		c.mu.Lock()
		for _, f := range c.fids {
			if f.handle != nil {
				_ = f.handle.Close()
			}
		}
		c.fids = nil
		c.mu.Unlock()
	}()
	go func() { <-ctx.Done(); _ = rw.Close() }()
	r := bufio.NewReader(rw)
	for {
		t, err := ReadFcall(r, c.msize)
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				log.Printf("9p: %v", err)
			}
			return
		}
		switch t.Type {
		case Tversion:
			// A version ends every outstanding request and fid; requests in
			// flight are canceled and their answers dropped.
			c.mu.Lock()
			for _, p := range c.pending {
				p.flushed = true
				p.cancel()
			}
			for _, f := range c.fids {
				if f.handle != nil {
					_ = f.handle.Close()
				}
			}
			c.fids = map[uint32]*fid{}
			c.mu.Unlock()
			c.msize = min(max(t.Msize, 256), maxMsize)
			v := "unknown"
			if strings.HasPrefix(t.Version, "9P2000") {
				v = "9P2000"
			}
			c.send(&Fcall{Type: Rversion, Tag: t.Tag, Msize: c.msize, Version: v})
		case Tflush:
			c.mu.Lock()
			p := c.pending[t.Oldtag]
			if p != nil {
				p.flushed = true
				p.cancel()
			}
			c.mu.Unlock()
			// Rflush goes after the flushed request is finished, so its
			// answer can never follow the Rflush.
			go func() {
				if p != nil {
					<-p.done
				}
				c.send(&Fcall{Type: Rflush, Tag: t.Tag})
			}()
		default:
			rctx, rcancel := context.WithCancel(ctx)
			p := &pending{cancel: rcancel, done: make(chan struct{})}
			c.mu.Lock()
			c.pending[t.Tag] = p
			c.mu.Unlock()
			go func() {
				r := c.handle(rctx, t)
				r.Tag = t.Tag
				c.mu.Lock()
				flushed := p.flushed
				delete(c.pending, t.Tag)
				if !flushed {
					// Sent under mu, so a Tflush that finds nothing pending
					// can only answer after this.
					c.send(r)
				}
				c.mu.Unlock()
				rcancel()
				close(p.done)
			}()
		}
	}
}

func (c *conn) send(r *Fcall) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = c.w.Write(r.Bytes())
	_ = c.w.Flush()
}

func rerror(err error) *Fcall { return &Fcall{Type: Rerror, Ename: err.Error()} }

func (c *conn) fid(n uint32) (*fid, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.fids[n]
	if f == nil {
		return nil, ErrBadFid
	}
	return f, nil
}

func (c *conn) handle(ctx context.Context, t *Fcall) *Fcall {
	switch t.Type {
	case Tauth:
		return rerror(errors.New("no authentication required"))
	case Tattach:
		root, err := c.fs.Attach(ctx, t.Uname, t.Aname)
		if err != nil {
			return rerror(err)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.fids[t.Fid] != nil {
			return rerror(ErrFidInUse)
		}
		c.fids[t.Fid] = &fid{file: root}
		return &Fcall{Type: Rattach, Qid: root.Qid()}
	case Twalk:
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		if f.handle != nil {
			return rerror(ErrOpen)
		}
		cur := f.file
		var qids []Qid
		for i, name := range t.Wname {
			next, err := cur.Walk(name)
			if err != nil {
				if i == 0 {
					return rerror(err)
				}
				// A partial walk answers with how far it got and makes no
				// new fid.
				return &Fcall{Type: Rwalk, Wqid: qids}
			}
			cur = next
			qids = append(qids, cur.Qid())
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if t.Newfid != t.Fid && c.fids[t.Newfid] != nil {
			return rerror(ErrFidInUse)
		}
		c.fids[t.Newfid] = &fid{file: cur}
		return &Fcall{Type: Rwalk, Wqid: qids}
	case Topen:
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		if f.handle != nil {
			return rerror(ErrOpen)
		}
		h, err := f.file.Open(t.Mode)
		if err != nil {
			return rerror(err)
		}
		f.handle, f.mode = h, t.Mode
		return &Fcall{Type: Ropen, Qid: f.file.Qid(), Iounit: c.msize - IOHDRSZ}
	case Tcreate:
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		if f.handle != nil {
			return rerror(ErrOpen)
		}
		cr, ok := f.file.(Creator)
		if !ok {
			return rerror(ErrPerm)
		}
		nf, h, err := cr.Create(ctx, t.Name, t.Perm, t.Mode)
		if err != nil {
			return rerror(err)
		}
		c.mu.Lock()
		f.file, f.handle, f.mode = nf, h, t.Mode
		c.mu.Unlock()
		return &Fcall{Type: Rcreate, Qid: nf.Qid(), Iounit: c.msize - IOHDRSZ}
	case Tread:
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		if f.handle == nil {
			return rerror(ErrNotOpen)
		}
		data, err := f.handle.Read(ctx, t.Offset, min(t.Count, c.msize-IOHDRSZ))
		if err != nil {
			return rerror(err)
		}
		return &Fcall{Type: Rread, Data: data}
	case Twrite:
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		if f.handle == nil {
			return rerror(ErrNotOpen)
		}
		n, err := f.handle.Write(ctx, t.Offset, t.Data)
		if err != nil {
			return rerror(err)
		}
		return &Fcall{Type: Rwrite, Count: uint32(n)}
	case Tclunk, Tremove:
		c.mu.Lock()
		f := c.fids[t.Fid]
		delete(c.fids, t.Fid)
		c.mu.Unlock()
		if f == nil {
			return rerror(ErrBadFid)
		}
		if f.handle != nil {
			_ = f.handle.Close()
		}
		if t.Type == Tremove {
			// The fid is clunked whether or not the remove works.
			rm, ok := f.file.(Remover)
			if !ok {
				return rerror(ErrPerm)
			}
			if err := rm.Remove(ctx); err != nil {
				return rerror(err)
			}
			return &Fcall{Type: Rremove}
		}
		return &Fcall{Type: Rclunk}
	case Tstat:
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		d := f.file.Stat()
		return &Fcall{Type: Rstat, Stat: d.Bytes()}
	case Twstat:
		// Nothing here can be renamed or chmodded, but Linux sends a wstat
		// for a truncating open and for touching times: take them all as
		// done, so `echo x > ctl` works there.
		f, err := c.fid(t.Fid)
		if err != nil {
			return rerror(err)
		}
		if ws, ok := f.file.(Wstater); ok {
			d, err := UnmarshalDir(t.Stat)
			if err != nil {
				return rerror(err)
			}
			if err := ws.Wstat(ctx, d); err != nil {
				return rerror(err)
			}
		}
		return &Fcall{Type: Rwstat}
	}
	return rerror(errors.New("unsupported 9P message"))
}

// DirReader serves a directory's reads from a list of entries taken when it
// was opened: each read returns whole entries from the offset the last one
// ended at, as 9P requires.
type DirReader struct {
	mu   sync.Mutex
	ents [][]byte
	next int
	off  uint64
}

// NewDirReader returns a reader over ents.
func NewDirReader(ents []Dir) *DirReader {
	r := &DirReader{}
	for i := range ents {
		r.ents = append(r.ents, ents[i].Bytes())
	}
	return r
}

func (r *DirReader) Read(_ context.Context, offset uint64, count uint32) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if offset == 0 {
		r.next, r.off = 0, 0
	} else if offset != r.off {
		return nil, errors.New("bad directory offset")
	}
	var out []byte
	for r.next < len(r.ents) && len(out)+len(r.ents[r.next]) <= int(count) {
		out = append(out, r.ents[r.next]...)
		r.next++
	}
	r.off += uint64(len(out))
	return out, nil
}

func (r *DirReader) Write(context.Context, uint64, []byte) (int, error) { return 0, ErrIsDir }
func (r *DirReader) Close() error                                       { return nil }
