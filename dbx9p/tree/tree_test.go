package tree

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"dbx9p/p9"
)

// client is just enough of a 9P client to drive the server in tests.
type client struct {
	t   *testing.T
	c   net.Conn
	tag uint16
}

func dial(t *testing.T, tr *Tree) *client {
	a, b := net.Pipe()
	go p9.ServeConn(context.Background(), b, NewFS(tr))
	t.Cleanup(func() { _ = a.Close() })
	c := &client{t: t, c: a}
	r := c.rpc(&p9.Fcall{Type: p9.Tversion, Tag: p9.NOTAG, Msize: 8192, Version: "9P2000"})
	if r.Version != "9P2000" {
		t.Fatalf("version %q", r.Version)
	}
	c.rpc(&p9.Fcall{Type: p9.Tattach, Fid: 0, Afid: p9.NOFID, Uname: "u"})
	return c
}

// write sends a T-message; tmsg reuses the R encoder's layout, so encode by
// hand the few the tests need.
func (c *client) send(f *p9.Fcall) {
	if _, err := c.c.Write(encodeT(f)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) recv() *p9.Fcall {
	r, err := readR(c.c)
	if err != nil {
		c.t.Fatal(err)
	}
	return r
}

func (c *client) rpc(f *p9.Fcall) *p9.Fcall {
	if f.Tag == 0 && f.Type != p9.Tversion {
		c.tag++
		f.Tag = c.tag
	}
	c.send(f)
	return c.recv()
}

func (c *client) open(fid uint32, path string, mode uint8) error {
	var names []string
	if path != "" {
		names = strings.Split(path, "/")
	}
	r := c.rpc(&p9.Fcall{Type: p9.Twalk, Fid: 0, Newfid: fid, Wname: names})
	if r.Type == p9.Rerror {
		return errors.New(r.Ename)
	}
	if len(r.Wqid) != len(names) {
		return p9.ErrNotFound
	}
	r = c.rpc(&p9.Fcall{Type: p9.Topen, Fid: fid, Mode: mode})
	if r.Type == p9.Rerror {
		return errors.New(r.Ename)
	}
	return nil
}

func (c *client) read(fid uint32) string {
	r := c.rpc(&p9.Fcall{Type: p9.Tread, Fid: fid, Count: 4096})
	if r.Type == p9.Rerror {
		c.t.Fatalf("read: %s", r.Ename)
	}
	return string(r.Data)
}

func (c *client) cat(fid uint32, path string) string {
	if err := c.open(fid, path, p9.OREAD); err != nil {
		c.t.Fatalf("open %s: %v", path, err)
	}
	defer c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: fid})
	return c.read(fid)
}

func stripSeq(s string) string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if i := strings.LastIndex(l, " seq="); i >= 0 {
			l = l[:i]
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func TestEventsAreTheFieldsThatChanged(t *testing.T) {
	tr := New()
	c := dial(t, tr)
	if err := c.open(1, "events", p9.OREAD); err != nil {
		t.Fatal(err)
	}
	if got := stripSeq(c.read(1)); got != "resync -" {
		t.Fatalf("first line %q", got)
	}
	tr.Update("a/b", map[string]string{"x": "1", "y": "two words"})
	tr.Update("a/b", map[string]string{"x": "1", "y": "2"})
	tr.Update("a/b", map[string]string{"x": "1"}) // nothing changed: no event
	tr.Update("a/b", map[string]string{"x": ""})
	tr.Remove("a")
	want := "new a\nnew a/b x=1 y='two words'\nupdate a/b y=2\nupdate a/b x=''\ndelete a"
	if got := stripSeq(c.read(1)); got != want {
		t.Fatalf("events:\n%s\nwant:\n%s", got, want)
	}
}

func TestEventsOnlyUnderTheirDirectory(t *testing.T) {
	tr := New()
	tr.Update("p/one", map[string]string{"v": "0"})
	tr.Update("p/two", map[string]string{"v": "0"})
	c := dial(t, tr)
	if err := c.open(1, "p/one/events", p9.OREAD); err != nil {
		t.Fatal(err)
	}
	c.read(1) // resync
	tr.Update("p/two", map[string]string{"v": "1"})
	tr.Update("p/one", map[string]string{"v": "1"})
	if got := stripSeq(c.read(1)); got != "update p/one v=1" {
		t.Fatalf("got %q", got)
	}
}

func TestFieldsAreFiles(t *testing.T) {
	tr := New()
	tr.Update("s", map[string]string{"display": "running", "program": ""})
	c := dial(t, tr)
	if got := c.cat(1, "s/display"); got != "running\n" {
		t.Fatalf("display %q", got)
	}
	if got := c.cat(1, "s/program"); got != "" {
		t.Fatalf("an empty field should be an empty file, got %q", got)
	}
}

func TestCtlErrorGoesToTheWriter(t *testing.T) {
	tr := New()
	var got []string
	tr.SetCtl("s", func(_ context.Context, line string) error {
		if line == "bad" {
			return errors.New("no such verb")
		}
		got = append(got, line)
		return nil
	})
	c := dial(t, tr)
	if err := c.open(1, "s/ctl", p9.OWRITE|p9.OTRUNC); err != nil {
		t.Fatal(err)
	}
	if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 1, Data: []byte("stop\nst")}); r.Type == p9.Rerror {
		t.Fatal(r.Ename)
	}
	if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 1, Data: []byte("art\n")}); r.Type == p9.Rerror {
		t.Fatal(r.Ename)
	}
	if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 1, Data: []byte("bad\n")}); r.Ename != "no such verb" {
		t.Fatalf("want the handler's error, got %+v", r)
	}
	if strings.Join(got, ",") != "stop,start" {
		t.Fatalf("applied %v", got)
	}
}

func TestFlushEndsABlockedRead(t *testing.T) {
	tr := New()
	c := dial(t, tr)
	if err := c.open(1, "events", p9.OREAD); err != nil {
		t.Fatal(err)
	}
	c.read(1) // resync; the next read blocks
	c.send(&p9.Fcall{Type: p9.Tread, Tag: 50, Fid: 1, Count: 4096})
	time.Sleep(20 * time.Millisecond)
	c.send(&p9.Fcall{Type: p9.Tflush, Tag: 51, Oldtag: 50})
	r := c.recv()
	if r.Type != p9.Rflush || r.Tag != 51 {
		t.Fatalf("want only Rflush, got type %d tag %d %q", r.Type, r.Tag, r.Ename)
	}
	// The connection still works.
	if got := c.cat(2, "events"); !strings.HasPrefix(got, "resync") {
		t.Fatalf("got %q", got)
	}
}

func encodeT(f *p9.Fcall) []byte          { return f.TBytes() }
func readR(r net.Conn) (*p9.Fcall, error) { return p9.ReadRcall(r) }
