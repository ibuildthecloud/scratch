package discobox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"dbx9p/p9"
	"dbx9p/tree"
)

// fakeAPI is one sandbox with one terminal exec, ex1, whose attach sends
// what the test says, and records what the client sent.
type fakeAPI struct {
	t       *testing.T
	srv     *httptest.Server
	status  string // ex1's status
	mu      sync.Mutex
	got     [][]byte // frames the client sent, by type and payload
	attachs int
	closed  chan struct{} // a websocket ended
	live    chan []byte   // frames to send after the dump
	query   string
}

const ebase = "/v1/servers/s/api/projects/P/sandboxes/S/agent/execs"

func newFake(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, status: "running", closed: make(chan struct{}, 8), live: make(chan []byte, 8)}
	mux := http.NewServeMux()
	rec := func() map[string]any {
		f.mu.Lock()
		defer f.mu.Unlock()
		return map[string]any{"id": "ex1", "status": f.status, "tty": true, "primary": true,
			"command": []string{"/bin/bash", "-l"}, "startupCommand": []string{"claude"}, "createdAt": "2026-01-02T03:04:05Z"}
	}
	mux.HandleFunc("GET "+ebase, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"execs": []any{rec(),
			map[string]any{"id": "ex2", "status": "running", "tty": false, "command": []string{"svc"}}}})
	})
	mux.HandleFunc("GET "+ebase+"/ex1", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(rec())
	})
	mux.HandleFunc("GET "+ebase+"/ex1/screen", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"cols": 100, "rows": 30, "lines": []string{}})
	})
	mux.HandleFunc("GET "+ebase+"/ex1/attach", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.attachs++
		f.query = r.URL.RawQuery
		f.mu.Unlock()
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { f.closed <- struct{}{} }()
		ctx := r.Context()
		nc := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		defer nc.Close()
		ready := make(chan struct{})
		gone := make(chan struct{}) // the client closed it
		go func() {
			var once sync.Once
			defer close(gone)
			for {
				var hdr [5]byte
				if _, err := readFull(nc, hdr[:]); err != nil {
					once.Do(func() { close(ready) })
					return
				}
				p := make([]byte, binary.BigEndian.Uint32(hdr[1:]))
				_, _ = readFull(nc, p)
				f.mu.Lock()
				f.got = append(f.got, append([]byte{hdr[0]}, p...))
				f.mu.Unlock()
				if hdr[0] == frameReady {
					once.Do(func() { close(ready) })
				}
			}
		}()
		// The host holds the replay until the client says it is reading.
		<-ready
		// The dump, its header and payload in two messages, as a byte pipe
		// may deliver them.
		dump := frame(frameStdout, "\x1b[H\x1b[2JDUMP")
		_, _ = nc.Write(dump[:3])
		_, _ = nc.Write(dump[3:])
		for {
			select {
			case b := <-f.live:
				if _, err := nc.Write(b); err != nil {
					return
				}
				if b[0] == frameExit {
					return
				}
			case <-gone:
				return
			case <-ctx.Done():
				return
			}
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		k, err := c.Read(b[n:])
		n += k
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func frame(typ byte, payload string) []byte {
	b := make([]byte, 5, 5+len(payload))
	b[0] = typ
	binary.BigEndian.PutUint32(b[1:], uint32(len(payload)))
	return append(b, payload...)
}

// setup is a Sync with a running sandbox S whose execs are listed, served
// over 9P.
func setup(t *testing.T, f *fakeAPI) (*Sync, *tree.Tree, *client) {
	c, err := NewClient(f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	tr := tree.New()
	s := NewSync(c, tr)
	s.SizePoll = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.ctx = ctx
	sp := "servers/s/projects/P/sandboxes/S"
	tr.Update(sp, map[string]string{"runtime": "running", "display": "running"})
	s.listExecs(ctx, ebase, sp)
	return s, tr, dial(t, tr)
}

const ttyPath = "servers/s/projects/P/sandboxes/S/execs/ex1/tty"

func TestExecsAreListed(t *testing.T) {
	f := newFake(t)
	_, tr, _ := setup(t, f)
	ep := "servers/s/projects/P/sandboxes/S/execs/"
	got := tr.Fields(ep + "ex1")
	want := map[string]string{"status": "running", "primary": "on", "terminal": "on", "command": "claude",
		"created": "2026-01-02T03:04:05Z", "size": "100 30"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("ex1 %s = %q, want %q", k, got[k], v)
		}
	}
	if g := tr.Fields(ep + "ex2"); g["terminal"] != "off" || g["primary"] != "off" || g["size"] != "" {
		t.Errorf("ex2 %v", g)
	}
}

func TestTTYIsTheDumpThenLiveOutput(t *testing.T) {
	f := newFake(t)
	_, _, c := setup(t, f)
	if err := c.open(1, ttyPath, p9.OREAD); err != nil {
		t.Fatal(err)
	}
	f.live <- frame(frameStdout, "live1 ")
	// A frame split across messages, and stderr merged in order.
	b := frame(frameStdout, "live2 ")
	f.live <- b[:7]
	f.live <- append(b[7:], frame(frameStderr, "err")...)
	var out string
	for !strings.HasSuffix(out, "err") {
		out += c.read(1, 5) // short reads split a chunk
	}
	if out != "\x1b[H\x1b[2JDUMPlive1 live2 err" {
		t.Fatalf("read %q", out)
	}
	// The exec's exit is the end of the file.
	f.live <- frame(frameExit, `{"status":"exited"}`)
	if got := c.read(1, 100); got != "" {
		t.Fatalf("after exit %q", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.query != "replay=true" {
		t.Errorf("attach query %q", f.query)
	}
	// Read only: the client sent Ready and nothing else.
	if len(f.got) != 1 || f.got[0][0] != frameReady || len(f.got[0]) != 1 {
		t.Errorf("client sent %q", f.got)
	}
}

func TestClosingTheTTYClosesTheAttach(t *testing.T) {
	f := newFake(t)
	s, tr, c := setup(t, f)
	ep := "servers/s/projects/P/sandboxes/S/execs/ex1"
	if err := c.open(1, ttyPath, p9.OREAD); err != nil {
		t.Fatal(err)
	}
	if err := c.open(2, ttyPath, p9.OREAD); err != nil {
		t.Fatal(err)
	}
	// Each open is its own attach, with its own dump.
	for _, fid := range []uint32{1, 2} {
		if got := c.read(fid, 100); !strings.HasSuffix(got, "DUMP") {
			t.Fatalf("fid %d read %q", fid, got)
		}
	}
	// While it is open, the size is kept current.
	tr.Update(ep, map[string]string{"size": "1 1"})
	waitFor(t, func() bool { return tr.Get(ep, "size") == "100 30" })

	c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: 1})
	select {
	case <-f.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attach is still open")
	}
	if !s.watchingSize(ep) {
		t.Fatal("the size watch stopped with a reader left")
	}
	c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: 2})
	select {
	case <-f.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the last attach is still open")
	}
	if s.watchingSize(ep) {
		t.Fatal("the size watch outlived the last reader")
	}
}

func TestFlushEndsABlockedTTYRead(t *testing.T) {
	f := newFake(t)
	_, _, c := setup(t, f)
	if err := c.open(1, ttyPath, p9.OREAD); err != nil {
		t.Fatal(err)
	}
	c.read(1, 100) // the dump; the next read blocks
	c.send(&p9.Fcall{Type: p9.Tread, Tag: 50, Fid: 1, Count: 100})
	time.Sleep(20 * time.Millisecond)
	c.send(&p9.Fcall{Type: p9.Tflush, Tag: 51, Oldtag: 50})
	r := c.recv()
	if r.Type != p9.Rflush || r.Tag != 51 {
		t.Fatalf("want only Rflush, got type %d tag %d %q", r.Type, r.Tag, r.Ename)
	}
	// The attach is still there for the next read.
	f.live <- frame(frameStdout, "more")
	if got := c.read(1, 100); got != "more" {
		t.Fatalf("after flush %q", got)
	}
}

func TestTTYRefusesWrites(t *testing.T) {
	f := newFake(t)
	_, _, c := setup(t, f)
	if err := c.open(1, ttyPath, p9.OWRITE); err == nil || err.Error() != p9.ErrPerm.Error() {
		t.Fatalf("open for writing: %v", err)
	}
	if err := c.open(2, ttyPath, p9.OREAD); err != nil {
		t.Fatal(err)
	}
	if got := c.read(2, 100); !strings.HasSuffix(got, "DUMP") {
		t.Fatalf("read %q", got)
	}
	if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 2, Data: []byte("rm -rf /\n")}); r.Type != p9.Rerror {
		t.Fatal("a write was taken")
	}
	c.rpc(&p9.Fcall{Type: p9.Tclunk, Fid: 2})
	select {
	case <-f.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the attach is still open")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fr := range f.got {
		if fr[0] != frameReady {
			t.Fatalf("client sent frame type %d", fr[0])
		}
	}
}

func TestTTYAttachesOnlyToARunningTerminal(t *testing.T) {
	f := newFake(t)
	_, tr, c := setup(t, f)
	sp := "servers/s/projects/P/sandboxes/S"
	tr.Update(sp, map[string]string{"display": "stopped", "runtime": "stopped"})
	if err := c.open(1, ttyPath, p9.OREAD); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("stopped sandbox: %v", err)
	}
	tr.Update(sp, map[string]string{"display": "running", "runtime": "running"})
	f.mu.Lock()
	f.status = "exited"
	f.mu.Unlock()
	if err := c.open(2, ttyPath, p9.OREAD); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("exited exec: %v", err)
	}
	if got := tr.Get(sp+"/execs/ex1", "status"); got != "exited" {
		t.Fatalf("status %q", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attachs != 0 {
		t.Fatalf("%d attaches", f.attachs)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 250 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out")
}

// client is just enough 9P to drive the tree's server.
type client struct {
	t   *testing.T
	c   net.Conn
	tag uint16
}

func dial(t *testing.T, tr *tree.Tree) *client {
	a, b := net.Pipe()
	go p9.ServeConn(context.Background(), b, tree.NewFS(tr))
	t.Cleanup(func() { _ = a.Close() })
	c := &client{t: t, c: a}
	c.rpc(&p9.Fcall{Type: p9.Tversion, Tag: p9.NOTAG, Msize: 8192, Version: "9P2000"})
	c.rpc(&p9.Fcall{Type: p9.Tattach, Fid: 0, Afid: p9.NOFID, Uname: "u"})
	return c
}

func (c *client) send(f *p9.Fcall) {
	if _, err := c.c.Write(f.TBytes()); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) recv() *p9.Fcall {
	r, err := p9.ReadRcall(c.c)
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
	names := strings.Split(path, "/")
	r := c.rpc(&p9.Fcall{Type: p9.Twalk, Fid: 0, Newfid: fid, Wname: names})
	if r.Type == p9.Rerror {
		return errors.New(r.Ename)
	}
	r = c.rpc(&p9.Fcall{Type: p9.Topen, Fid: fid, Mode: mode})
	if r.Type == p9.Rerror {
		return errors.New(r.Ename)
	}
	return nil
}

func (c *client) read(fid uint32, count uint32) string {
	r := c.rpc(&p9.Fcall{Type: p9.Tread, Fid: fid, Count: count})
	if r.Type == p9.Rerror {
		c.t.Fatalf("read: %s", r.Ename)
	}
	return string(r.Data)
}

func TestResizeGoesOverTheOpenAttach(t *testing.T) {
	f := newFake(t)
	_, _, c := setup(t, f)
	ctl := "servers/s/projects/P/sandboxes/S/execs/ex1/ctl"
	if err := c.open(1, ttyPath, p9.OREAD); err != nil {
		t.Fatal(err)
	}
	if got := c.read(1, 100); !strings.HasSuffix(got, "DUMP") {
		t.Fatalf("read %q", got)
	}
	if err := c.open(2, ctl, p9.OWRITE); err != nil {
		t.Fatal(err)
	}
	if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 2, Data: []byte("resize 120 40\n")}); r.Type == p9.Rerror {
		t.Fatalf("resize: %s", r.Ename)
	}
	for _, bad := range []string{"resize 0 40\n", "resize x 40\n", "resize 120\n", "input hi\n"} {
		if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 2, Data: []byte(bad)}); r.Type != p9.Rerror {
			t.Errorf("%q was taken", bad)
		}
	}
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.got) >= 2
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.got) != 2 || f.got[0][0] != frameReady || f.got[1][0] != frameResize ||
		string(f.got[1][1:]) != `{"cols":120,"rows":40}` {
		t.Fatalf("client sent %q", f.got)
	}
}

func TestResizeWithNoAttachFails(t *testing.T) {
	f := newFake(t)
	_, _, c := setup(t, f)
	if err := c.open(1, "servers/s/projects/P/sandboxes/S/execs/ex1/ctl", p9.OWRITE); err != nil {
		t.Fatal(err)
	}
	if r := c.rpc(&p9.Fcall{Type: p9.Twrite, Fid: 1, Data: []byte("resize 120 40\n")}); r.Type != p9.Rerror {
		t.Fatal("a resize with no attach was taken")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attachs != 0 {
		t.Fatalf("it attached %d times", f.attachs)
	}
}
