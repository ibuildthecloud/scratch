package specfs

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"

	"dbx9p/p9"
	"dbx9p/tree"
)

// pc is a 9P client for tests: each call its own tag, so a read can block
// (an events file, an attach) while others go on.
type pc struct {
	t    *testing.T
	c    net.Conn
	wmu  sync.Mutex
	mu   sync.Mutex
	tag  uint16
	fid  uint32
	wait map[uint16]chan *p9.Fcall
}

func dial9(t *testing.T, tr *tree.Tree) *pc {
	a, b := net.Pipe()
	go p9.ServeConn(context.Background(), b, tree.NewFS(tr))
	c := &pc{t: t, c: a, wait: map[uint16]chan *p9.Fcall{}, fid: 1}
	t.Cleanup(func() { _ = a.Close() })
	go func() {
		for {
			r, err := p9.ReadRcall(a)
			if err != nil {
				c.mu.Lock()
				for _, ch := range c.wait {
					close(ch)
				}
				c.wait = map[uint16]chan *p9.Fcall{}
				c.mu.Unlock()
				return
			}
			c.mu.Lock()
			ch := c.wait[r.Tag]
			delete(c.wait, r.Tag)
			c.mu.Unlock()
			if ch != nil {
				ch <- r
			}
		}
	}()
	c.rpc(&p9.Fcall{Type: p9.Tversion, Tag: p9.NOTAG, Msize: 65536, Version: "9P2000"})
	c.rpc(&p9.Fcall{Type: p9.Tattach, Fid: 0, Afid: p9.NOFID, Uname: "u"})
	return c
}

func (c *pc) start(f *p9.Fcall) chan *p9.Fcall {
	ch := make(chan *p9.Fcall, 1)
	c.mu.Lock()
	if f.Type != p9.Tversion {
		c.tag++
		f.Tag = c.tag
	}
	c.wait[f.Tag] = ch
	c.mu.Unlock()
	c.wmu.Lock()
	_, err := c.c.Write(f.TBytes())
	c.wmu.Unlock()
	if err != nil {
		c.t.Fatal(err)
	}
	return ch
}

func (c *pc) rpc(f *p9.Fcall) *p9.Fcall {
	r := <-c.start(f)
	if r == nil {
		c.t.Fatal("connection closed")
	}
	return r
}

func (c *pc) newFid() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fid++
	return c.fid
}

func rerr(r *p9.Fcall) error {
	if r.Type == p9.Rerror {
		return errors.New(r.Ename)
	}
	return nil
}

// walk walks a new fid to path from the root.
func (c *pc) walk(path string) (uint32, error) {
	var names []string
	if path != "" {
		names = strings.Split(path, "/")
	}
	fid := c.newFid()
	// One name per walk, as a client that wants each error does.
	cur := uint32(0)
	if len(names) == 0 {
		r := c.rpc(&p9.Fcall{Type: p9.Twalk, Fid: 0, Newfid: fid})
		return fid, rerr(r)
	}
	for i, n := range names {
		r := c.rpc(&p9.Fcall{Type: p9.Twalk, Fid: cur, Newfid: fid, Wname: []string{n}})
		if err := rerr(r); err != nil {
			if i > 0 {
				c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: fid})
			}
			return 0, err
		}
		cur = fid
	}
	return fid, nil
}

func (c *pc) open(path string, mode uint8) (uint32, error) {
	fid, err := c.walk(path)
	if err != nil {
		return 0, err
	}
	if err := rerr(c.rpc(&p9.Fcall{Type: p9.Topen, Fid: fid, Mode: mode})); err != nil {
		c.clunk(fid)
		return 0, err
	}
	return fid, nil
}

func (c *pc) clunk(fid uint32) { c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: fid}) }

func (c *pc) read(fid uint32, off uint64, n uint32) ([]byte, error) {
	r := c.rpc(&p9.Fcall{Type: p9.Tread, Fid: fid, Offset: off, Count: n})
	return r.Data, rerr(r)
}

func (c *pc) readAll(fid uint32) (string, error) {
	var out []byte
	for {
		b, err := c.read(fid, uint64(len(out)), 8192)
		if err != nil {
			return string(out), err
		}
		if len(b) == 0 {
			return string(out), nil
		}
		out = append(out, b...)
	}
}

func (c *pc) write(fid uint32, off uint64, s string) error {
	return rerr(c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: fid, Offset: off, Data: []byte(s)}))
}

// cat reads a whole file.
func (c *pc) cat(path string) (string, error) {
	fid, err := c.open(path, p9.OREAD)
	if err != nil {
		return "", err
	}
	defer c.clunk(fid)
	return c.readAll(fid)
}

func (c *pc) mustCat(path string) string {
	c.t.Helper()
	s, err := c.cat(path)
	if err != nil {
		c.t.Fatalf("cat %s: %v", path, err)
	}
	return s
}

// echo writes s to path in one write, as `echo s >path` does.
func (c *pc) echo(path, s string) error {
	fid, err := c.open(path, p9.OWRITE|p9.OTRUNC)
	if err != nil {
		return err
	}
	werr := c.write(fid, 0, s)
	c.clunk(fid)
	return werr
}

// ls lists a directory's names.
func (c *pc) ls(path string) ([]string, error) {
	fid, err := c.open(path, p9.OREAD)
	if err != nil {
		return nil, err
	}
	defer c.clunk(fid)
	var names []string
	var off uint64
	for {
		b, err := c.read(fid, off, 8192)
		if err != nil {
			return nil, err
		}
		if len(b) == 0 {
			return names, nil
		}
		off += uint64(len(b))
		for len(b) > 2 {
			n := int(b[0]) | int(b[1])<<8
			d, err := p9.UnmarshalDir(b[:n+2])
			if err != nil {
				return nil, err
			}
			names = append(names, d.Name)
			b = b[n+2:]
		}
	}
}

func (c *pc) stat(path string) (p9.Dir, error) {
	fid, err := c.walk(path)
	if err != nil {
		return p9.Dir{}, err
	}
	defer c.clunk(fid)
	r := c.rpc(&p9.Fcall{Type: p9.Tstat, Fid: fid})
	if err := rerr(r); err != nil {
		return p9.Dir{}, err
	}
	return p9.UnmarshalDir(r.Stat)
}
