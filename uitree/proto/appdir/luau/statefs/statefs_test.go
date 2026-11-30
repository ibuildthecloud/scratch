package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dbx9p/p9"
)

// pc is a 9P client for tests: each call its own tag, so a read can block
// (an events file) while others go on.
type pc struct {
	t    *testing.T
	c    net.Conn
	wmu  sync.Mutex
	mu   sync.Mutex
	tag  uint16
	fid  uint32
	wait map[uint16]chan *p9.Fcall
}

func dial(t *testing.T, fs *FS) *pc {
	a, b := net.Pipe()
	go p9.ServeConn(context.Background(), b, fs)
	c := &pc{t: t, c: a, wait: map[uint16]chan *p9.Fcall{}}
	t.Cleanup(func() { _ = a.Close() })
	go func() {
		for {
			r, err := p9.ReadRcall(a)
			c.mu.Lock()
			if err != nil {
				for _, ch := range c.wait {
					close(ch)
				}
				c.wait = map[uint16]chan *p9.Fcall{}
				c.mu.Unlock()
				return
			}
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
	select {
	case r := <-c.start(f):
		if r == nil {
			c.t.Fatal("connection closed")
		}
		return r
	case <-time.After(5 * time.Second):
		c.t.Fatalf("no answer to message type %d", f.Type)
		return nil
	}
}

func rerr(r *p9.Fcall) error {
	if r.Type == p9.Rerror {
		return errors.New(r.Ename)
	}
	return nil
}

// walk walks a new fid from the root to path.
func (c *pc) walk(path string) (uint32, error) {
	c.mu.Lock()
	c.fid++
	fid := c.fid
	c.mu.Unlock()
	var names []string
	if path != "" {
		names = strings.Split(path, "/")
	}
	r := c.rpc(&p9.Fcall{Type: p9.Twalk, Fid: 0, Newfid: fid, Wname: names})
	if err := rerr(r); err != nil {
		return 0, err
	}
	if len(r.Wqid) != len(names) {
		return 0, p9.ErrNotFound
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

// create creates name in dir, returning the open fid.
func (c *pc) create(dir, name string, perm uint32, mode uint8) (uint32, error) {
	fid, err := c.walk(dir)
	if err != nil {
		return 0, err
	}
	if err := rerr(c.rpc(&p9.Fcall{Type: p9.Tcreate, Fid: fid, Name: name, Perm: perm, Mode: mode})); err != nil {
		c.clunk(fid)
		return 0, err
	}
	return fid, nil
}

func (c *pc) write(fid uint32, off uint64, s string) {
	if err := rerr(c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: fid, Offset: off, Data: []byte(s)})); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *pc) clunk(fid uint32) {
	c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: fid})
}

func (c *pc) remove(path string) error {
	fid, err := c.walk(path)
	if err != nil {
		return err
	}
	return rerr(c.rpc(&p9.Fcall{Type: p9.Tremove, Fid: fid}))
}

// put writes a whole file, creating it if need be, as `echo s >path` does.
func (c *pc) put(path, s string) {
	c.t.Helper()
	fid, err := c.open(path, p9.OWRITE|p9.OTRUNC)
	if err != nil {
		dir, name := filepath.Split(path)
		if fid, err = c.create(strings.TrimSuffix(dir, "/"), name, 0o664, p9.OWRITE); err != nil {
			c.t.Fatalf("put %s: %v", path, err)
		}
	}
	c.write(fid, 0, s)
	c.clunk(fid)
}

func (c *pc) cat(path string) (string, error) {
	fid, err := c.open(path, p9.OREAD)
	if err != nil {
		return "", err
	}
	defer c.clunk(fid)
	var out []byte
	for {
		r := c.rpc(&p9.Fcall{Type: p9.Tread, Fid: fid, Offset: uint64(len(out)), Count: 8192})
		if err := rerr(r); err != nil {
			return "", err
		}
		if len(r.Data) == 0 {
			return string(out), nil
		}
		out = append(out, r.Data...)
	}
}

func (c *pc) mustCat(path string) string {
	c.t.Helper()
	s, err := c.cat(path)
	if err != nil {
		c.t.Fatalf("cat %s: %v", path, err)
	}
	return s
}

func (c *pc) stat(path string) p9.Dir {
	c.t.Helper()
	fid, err := c.walk(path)
	if err != nil {
		c.t.Fatalf("stat %s: %v", path, err)
	}
	defer c.clunk(fid)
	r := c.rpc(&p9.Fcall{Type: p9.Tstat, Fid: fid})
	d, err := p9.UnmarshalDir(r.Stat)
	if err != nil {
		c.t.Fatal(err)
	}
	return d
}

// ls lists a directory's names.
func (c *pc) ls(path string) []string {
	c.t.Helper()
	fid, err := c.open(path, p9.OREAD)
	if err != nil {
		c.t.Fatalf("ls %s: %v", path, err)
	}
	defer c.clunk(fid)
	var names []string
	var off uint64
	for {
		r := c.rpc(&p9.Fcall{Type: p9.Tread, Fid: fid, Offset: off, Count: 8192})
		if len(r.Data) == 0 {
			return names
		}
		off += uint64(len(r.Data))
		for b := r.Data; len(b) > 0; {
			n := int(b[0]) | int(b[1])<<8
			d, err := p9.UnmarshalDir(b[:n+2])
			if err != nil {
				c.t.Fatal(err)
			}
			names = append(names, d.Name)
			b = b[n+2:]
		}
	}
}

// evreader reads an events fid a line at a time.
type evreader struct {
	c   *pc
	fid uint32
	buf string
}

func (c *pc) events() *evreader {
	fid, err := c.open("events", p9.OREAD)
	if err != nil {
		c.t.Fatal(err)
	}
	return &evreader{c: c, fid: fid}
}

func (e *evreader) line() string {
	e.c.t.Helper()
	for !strings.Contains(e.buf, "\n") {
		r := e.c.rpc(&p9.Fcall{Type: p9.Tread, Fid: e.fid, Count: 8192})
		if err := rerr(r); err != nil {
			e.c.t.Fatalf("events: %v", err)
		}
		e.buf += string(r.Data)
	}
	i := strings.IndexByte(e.buf, '\n')
	l := e.buf[:i]
	e.buf = e.buf[i+1:]
	return l
}

func (e *evreader) expect(want ...string) {
	e.c.t.Helper()
	for _, w := range want {
		if got := e.line(); got != w {
			e.c.t.Fatalf("event: got %q, want %q", got, w)
		}
	}
}

// quiet checks that no line is waiting, by flushing a read that would block.
func (e *evreader) quiet() {
	e.c.t.Helper()
	if e.buf != "" {
		e.c.t.Fatalf("unexpected event %q", e.buf)
	}
	ch := e.c.start(&p9.Fcall{Type: p9.Tread, Fid: e.fid, Count: 8192})
	tag := e.c.tag
	select {
	case r := <-ch:
		e.c.t.Fatalf("unexpected event %q", r.Data)
	case <-time.After(30 * time.Millisecond):
	}
	if r := e.c.rpc(&p9.Fcall{Type: p9.Tflush, Oldtag: tag}); r.Type != p9.Rflush {
		e.c.t.Fatalf("flush: type %d", r.Type)
	}
}

func newFS(t *testing.T) (*FS, string) {
	dir := t.TempDir()
	fs, err := NewFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	return fs, dir
}

func TestCreateWriteReadRemove(t *testing.T) {
	fs, _ := newFS(t)
	c := dial(t, fs)
	if got := strings.Join(c.ls(""), " "); got != "events persist session" {
		t.Fatalf("root: %q", got)
	}
	fid, err := c.create("session", "answer", p9.DMDIR|0o775, p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	c.clunk(fid)
	c.put("session/answer/scope", `"group"`)
	if got := c.mustCat("session/answer/scope"); got != `"group"` {
		t.Fatalf("got %q", got)
	}
	d := c.stat("session/answer/scope")
	if d.Length != 7 || d.Mode != 0o666 || d.UID == "" || d.Mtime == 0 {
		t.Fatalf("stat %+v", d)
	}
	if d := c.stat("session/answer"); d.Mode&p9.DMDIR == 0 {
		t.Fatalf("dir stat %+v", d)
	}
	if err := c.remove("session/answer"); err == nil || err.Error() != ErrNotEmpty.Error() {
		t.Fatalf("remove non-empty dir: %v", err)
	}
	if err := c.remove("session/answer/scope"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.cat("session/answer/scope"); err == nil {
		t.Fatal("removed file still there")
	}
	if err := c.remove("session/answer"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"persist", "session", "events"} {
		if err := c.remove(p); err == nil {
			t.Fatalf("removed %s", p)
		}
	}
	if _, err := c.open("events", p9.OWRITE); err == nil {
		t.Fatal("events opened for writing")
	}
	if _, err := c.create("", "x", 0o664, p9.OWRITE); err == nil {
		t.Fatal("created in the root")
	}
	if _, err := c.create("session", "a/b", 0o664, p9.OWRITE); err == nil {
		t.Fatal("created a name with a slash")
	}
}

func TestWriteAtClunk(t *testing.T) {
	fs, _ := newFS(t)
	c := dial(t, fs)
	c.put("session/v", "old")
	fid, err := c.open("session/v", p9.OWRITE)
	if err != nil {
		t.Fatal(err)
	}
	// Without OTRUNC the buffer starts from the contents.
	c.write(fid, 3, "-a")
	c.write(fid, 5, "-b")
	c.write(fid, 0, "OLD")
	if got := c.mustCat("session/v"); got != "old" {
		t.Fatalf("before clunk: %q", got)
	}
	c.clunk(fid)
	if got := c.mustCat("session/v"); got != "OLD-a-b" {
		t.Fatalf("after clunk: %q", got)
	}
	// OTRUNC starts empty.
	fid, _ = c.open("session/v", p9.OWRITE|p9.OTRUNC)
	c.write(fid, 0, "x")
	c.write(fid, 1, "y")
	c.clunk(fid)
	if got := c.mustCat("session/v"); got != "xy" {
		t.Fatalf("truncated: %q", got)
	}
	// Creating a file that is there truncates it, as Plan 9's create does.
	fid, err = c.create("session", "v", 0o664, p9.OWRITE)
	if err != nil {
		t.Fatal(err)
	}
	c.write(fid, 0, "z")
	c.clunk(fid)
	if got := c.mustCat("session/v"); got != "z" {
		t.Fatalf("recreated: %q", got)
	}
	// An open that writes nothing changes nothing.
	fid, _ = c.open("session/v", p9.ORDWR)
	c.clunk(fid)
	if got := c.mustCat("session/v"); got != "z" {
		t.Fatalf("unwritten: %q", got)
	}
}

func TestPersistOnDisk(t *testing.T) {
	fs, dir := newFS(t)
	c := dial(t, fs)
	fid, err := c.create("persist", "view", p9.DMDIR|0o775, p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	c.clunk(fid)
	c.put("persist/view/group", `"group"`)
	c.put("persist/selected", `3`)
	c.put("session/gone", `1`)
	b, err := os.ReadFile(filepath.Join(dir, "view", "group"))
	if err != nil || string(b) != `"group"` {
		t.Fatalf("on disk: %q %v", b, err)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), tmpPrefix) {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
	// A restart loads persist/ and has an empty session/.
	fs2, err := NewFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	c2 := dial(t, fs2)
	if got := c2.mustCat("persist/view/group"); got != `"group"` {
		t.Fatalf("reloaded: %q", got)
	}
	if got := c2.mustCat("persist/selected"); got != "3" {
		t.Fatalf("reloaded: %q", got)
	}
	if got := c2.ls("session"); len(got) != 0 {
		t.Fatalf("session survived: %v", got)
	}
	if err := c2.remove("persist/view/group"); err != nil {
		t.Fatal(err)
	}
	if err := c2.remove("persist/view"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "view")); !os.IsNotExist(err) {
		t.Fatalf("removed dir still on disk: %v", err)
	}
}

func TestEvents(t *testing.T) {
	fs, _ := newFS(t)
	a, b := dial(t, fs), dial(t, fs)
	ea, eb := a.events(), b.events()
	ea.expect("resync - seq=0")
	eb.expect("resync - seq=0")
	fid, _ := b.create("session", "answer", p9.DMDIR|0o775, p9.OREAD)
	b.clunk(fid)
	b.put("session/answer/scope", `"x"`)
	a.put("persist/selected", `1`)
	a.put("persist/selected", `1`) // identical: no event
	if err := b.remove("session/answer/scope"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"mkdir session/answer seq=1",
		"update session/answer/scope seq=2",
		"update persist/selected seq=3",
		"delete session/answer/scope seq=4",
	}
	ea.expect(want...)
	eb.expect(want...)
	ea.quiet()
	// A late subscriber starts from the current seq.
	ec := a.events()
	ec.expect("resync - seq=4")
	a.put("session/q", "a b")
	ec.expect("update session/q seq=5")
	ea.expect("update session/q seq=5")
}

func TestNoEventOnIdenticalCommit(t *testing.T) {
	fs, _ := newFS(t)
	c := dial(t, fs)
	c.put("session/v", "same")
	e := c.events()
	e.expect("resync - seq=1")
	c.put("session/v", "same")
	fid, _ := c.open("session/v", p9.OWRITE)
	c.write(fid, 0, "sa")
	c.write(fid, 2, "me")
	c.clunk(fid)
	e.quiet()
	c.put("session/v", "other")
	e.expect("update session/v seq=2")
	if d := c.stat("session/v"); d.Qid.Version == 0 {
		t.Fatalf("qid version not bumped: %+v", d.Qid)
	}
}

func TestShortReadsAndOverflow(t *testing.T) {
	fs, _ := newFS(t)
	fs.queueMax = 3
	c := dial(t, fs)
	e := c.events()
	// A byte at a time, as Linux reads a stream.
	var got []byte
	for !strings.HasSuffix(string(got), "\n") {
		r := c.rpc(&p9.Fcall{Type: p9.Tread, Fid: e.fid, Count: 1})
		got = append(got, r.Data...)
	}
	if string(got) != "resync - seq=0\n" {
		t.Fatalf("got %q", got)
	}
	for i := range 5 {
		c.put("session/v", strings.Repeat("x", i+1))
	}
	e.expect("lost - seq=4", "update session/v seq=5")
}

func TestFlushEndsBlockedEventsRead(t *testing.T) {
	fs, _ := newFS(t)
	c := dial(t, fs)
	e := c.events()
	e.expect("resync - seq=0")
	ch := c.start(&p9.Fcall{Type: p9.Tread, Fid: e.fid, Count: 8192})
	tag := c.tag
	time.Sleep(20 * time.Millisecond)
	if r := c.rpc(&p9.Fcall{Type: p9.Tflush, Oldtag: tag}); r.Type != p9.Rflush {
		t.Fatalf("flush: type %d", r.Type)
	}
	select {
	case r := <-ch:
		t.Fatalf("flushed read answered: %+v", r)
	case <-time.After(20 * time.Millisecond):
	}
	// The subscription goes on.
	c.put("session/v", "1")
	e.expect("update session/v seq=1")
}

func TestWstatTruncateAndRename(t *testing.T) {
	fs, dir := newFS(t)
	c := dial(t, fs)
	c.put("persist/a", "hello")
	e := c.events()
	e.expect("resync - seq=1")
	// Linux's `echo x >f`: open with OTRUNC, then a wstat of length 0.
	fid, _ := c.open("persist/a", p9.OWRITE|p9.OTRUNC)
	wf, _ := c.walk("persist/a")
	d := p9.Dir{Type: ^uint16(0), Dev: ^uint32(0), Qid: p9.Qid{Type: ^uint8(0), Version: ^uint32(0), Path: ^uint64(0)},
		Mode: ^uint32(0), Atime: ^uint32(0), Mtime: ^uint32(0), Length: 0}
	if err := rerr(c.rpc(&p9.Fcall{Type: p9.Twstat, Fid: wf, Stat: d.Bytes()})); err != nil {
		t.Fatal(err)
	}
	c.write(fid, 0, "x\n")
	c.clunk(fid)
	e.expect("update persist/a seq=2")
	d.Length, d.Name = ^uint64(0), "b"
	if err := rerr(c.rpc(&p9.Fcall{Type: p9.Twstat, Fid: wf, Stat: d.Bytes()})); err != nil {
		t.Fatal(err)
	}
	e.expect("delete persist/a seq=3", "update persist/b seq=4")
	if b, err := os.ReadFile(filepath.Join(dir, "b")); err != nil || string(b) != "x\n" {
		t.Fatalf("renamed on disk: %q %v", b, err)
	}
}
