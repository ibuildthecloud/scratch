package specfs

// ports/ under a sandbox: the ports its agent reports listening on
// (runtime.agentStatus.ports, x-9p ports on get-sandbox), and, on
// request, each TCP one forwarded to a loopback listener here, as
// `discobox proxy` does: every connection accepted is one websocket to
// the server's agent/tcp/attach, carrying discobox's execstream frames.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// The tunnel's frames (discobox pkg/execstream/frame): Input and
// CloseInput go to the target; Stdout, CloseOutput and Error come back.
const (
	tunInput       = 0
	tunStdout      = 1
	tunError       = 5
	tunCloseInput  = 7
	tunCloseOutput = 13
)

// The local port's search, as discobox's portforward: the remote number,
// else the next free one within portSearch above it; a privileged one is
// looked for 8000 higher. Last, any port.
const (
	portSearch       = 64
	privilegedOffset = 8000
)

// portTarget is one port the sandbox reports.
type portTarget struct {
	name        string // its entry: PORT, or PORT-udp
	port        int
	network     string // tcp, udp
	protocol    string // http https tcp udp unknown
	host        string // what the tunnel dials inside the sandbox
	addresses   []string
	serviceID   string
	serviceName string
}

// portsOf reads the ports at field (a dotted path) of a sandbox's value.
func portsOf(v any, field string) []portTarget {
	for _, k := range strings.Split(field, ".") {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	arr, _ := v.([]any)
	var out []portTarget
	seen := map[string]bool{}
	for _, x := range arr {
		m, _ := x.(map[string]any)
		n, err := strconv.Atoi(scalar(m["port"]))
		if err != nil || n < 1 || n > 65535 {
			continue
		}
		t := portTarget{port: n, protocol: scalar(m["protocol"]), serviceID: scalar(m["serviceId"]), serviceName: oneLine(scalar(m["serviceName"]))}
		if as, ok := m["addresses"].([]any); ok {
			for _, a := range as {
				t.addresses = append(t.addresses, scalar(a))
			}
		}
		t.network, t.name = "tcp", strconv.Itoa(n)
		if t.protocol == "udp" {
			t.network, t.name = "udp", strconv.Itoa(n)+"-udp"
		}
		t.host = dialHost(t.addresses, t.network)
		if seen[t.name] {
			continue
		}
		seen[t.name] = true
		out = append(out, t)
	}
	return out
}

// dialHost is the host the tunnel dials, as discobox's dialHostForPort: a
// wildcard or loopback bind at localhost (UDP: a loopback address of its
// family), anything else at the address it bound.
func dialHost(addrs []string, network string) string {
	if network == "udp" {
		v6 := false
		for _, a := range addrs {
			switch a {
			case "0.0.0.0", "127.0.0.1":
				return "127.0.0.1"
			case "::", "[::]", "::1", "[::1]":
				v6 = true
			}
		}
		if v6 {
			return "::1"
		}
	} else {
		for _, a := range addrs {
			switch a {
			case "0.0.0.0", "::", "[::]", "*", "127.0.0.1", "::1", "[::1]", "localhost":
				return "localhost"
			}
		}
	}
	for _, a := range addrs {
		if a != "" {
			return a
		}
	}
	if network == "udp" {
		return "127.0.0.1"
	}
	return "localhost"
}

// fillPorts fills a sandbox's ports/ from its data, fetched when older
// than Lazy. From then on every fetch of the sandbox updates it.
func (rt *Runtime) fillPorts(ctx context.Context, l *loc) error {
	sb := l.up()
	if sb == nil {
		return nil
	}
	o := sb.owner()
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
	rt.mu.Lock()
	rt.mat[l.path] = true
	rt.mu.Unlock()
	rt.applyPorts(l.path, l.tn.ports.Annot.Ports, v)
	return nil
}

// portsFilled is the hook of every fill of a node: a sandbox whose ports/
// has been looked at, or is forwarded, has it updated from v.
func (rt *Runtime) portsFilled(path string, tn *tnode, v any) {
	if tn == nil {
		return
	}
	c := tn.static["ports"]
	if c == nil || c.ports == nil {
		return
	}
	dir := path + "/ports"
	rt.mu.Lock()
	use := rt.mat[dir] || rt.forwards[dir] != nil
	rt.mu.Unlock()
	if use {
		rt.applyPorts(dir, c.ports.Annot.Ports, v)
	}
}

// applyPorts lays out ports/ at dir and hands the ports to its forward.
func (rt *Runtime) applyPorts(dir, field string, v any) {
	ts := portsOf(v, field)
	rt.mu.Lock()
	fw := rt.forwards[dir]
	rt.mu.Unlock()
	keep := map[string]bool{}
	for _, t := range ts {
		keep[t.name] = true
		rt.t.Update(dir+"/"+t.name, map[string]string{
			"port": strconv.Itoa(t.port), "network": t.network, "protocol": t.protocol, "host": t.host,
			"addresses": strings.Join(t.addresses, " "), "serviceId": t.serviceID, "serviceName": t.serviceName,
		})
	}
	rt.removeOthers(dir, keep)
	if fw != nil {
		fw.set(ts)
	} else {
		rt.setLocal(dir, ts, nil)
	}
}

// setLocal writes each entry's local and url: where it is forwarded to,
// or empty.
func (rt *Runtime) setLocal(dir string, ts []portTarget, local map[string]int) {
	for _, t := range ts {
		f := map[string]string{"local": "", "url": ""}
		if n := local[t.name]; n > 0 {
			f["local"] = strconv.Itoa(n)
			if t.protocol == "http" || t.protocol == "https" {
				f["url"] = t.protocol + "://localhost:" + f["local"]
			}
		}
		if rt.t.Exists(dir + "/" + t.name) {
			rt.t.Update(dir+"/"+t.name, f)
		}
	}
	on := "false"
	if local != nil {
		on = "true"
	}
	rt.t.Update(dir, map[string]string{"forwarding": on})
}

// --- the forward

// portForward is one sandbox's ports forwarded: asked for by ctl forward,
// it lasts until ctl unforward, the sandbox is gone, or the server is. Its
// listeners are open only while the sandbox is running; a port the
// sandbox stops reporting loses its listener and its connections.
type portForward struct {
	rt      *Runtime
	dir     string // servers/S/projects/P/sandboxes/SID/ports
	sb      *loc
	tunnel  string // API path of the TCP tunnel
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	release func()

	mu      sync.Mutex
	targets []portTarget
	running bool
	binds   map[string]*portBind
}

// portBind is one local listener standing in for a remote port.
type portBind struct {
	mu     sync.Mutex // t: the listing renames a port's service
	t      portTarget
	local  int
	ln     net.Listener
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// forward starts forwarding the sandbox's ports at l (its ports/).
func (rt *Runtime) forward(l *loc) (string, error) {
	sb := l.up()
	if sb == nil || sb.srv == nil {
		return "", errors.New("forward: no sandbox here")
	}
	rt.mu.Lock()
	fw := rt.forwards[l.path]
	if fw == nil {
		ctx, cancel := context.WithCancel(sb.srv.ctx)
		fw = &portForward{rt: rt, dir: l.path, sb: sb, ctx: ctx, cancel: cancel, done: make(chan struct{}),
			binds: map[string]*portBind{}, tunnel: sb.apiPath(l.tn.ports) + "/agent/tcp/attach"}
		rt.forwards[l.path] = fw
		rt.mu.Unlock()
		fw.release = rt.hold(sb.path)
		go fw.run()
	} else {
		rt.mu.Unlock()
	}
	// The ports as they are now, and their listeners, before answering.
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	if err := rt.fillPorts(ctx, l); err != nil {
		return "", err
	}
	fw.check()
	return fw.answer(), nil
}

// unforward stops the forward at l, if there is one.
func (rt *Runtime) unforward(l *loc) {
	rt.mu.Lock()
	fw := rt.forwards[l.path]
	rt.mu.Unlock()
	if fw != nil {
		fw.stop()
	}
}

// stop ends the forward and waits for its listeners and connections.
func (fw *portForward) stop() {
	fw.cancel()
	<-fw.done
}

// answer is ctl forward's: each port and where it is forwarded.
func (fw *portForward) answer() string {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	var b strings.Builder
	if !fw.running {
		b.WriteString("forwarding once the sandbox runs\n")
	}
	for _, t := range fw.targets {
		at := "-"
		if pb := fw.binds[t.name]; pb != nil {
			at = "127.0.0.1:" + strconv.Itoa(pb.local)
		} else if t.network != "tcp" {
			at = "- (" + t.network + " isn't forwarded)"
		}
		fmt.Fprintf(&b, "%s %s\n", t.name, at)
	}
	return b.String()
}

// run keeps the forward in step with the sandbox: its state every second
// (the live stream keeps it), its ports every PortPoll while it runs.
func (fw *portForward) run() {
	rt := fw.rt
	defer close(fw.done)
	defer func() {
		rt.mu.Lock()
		if rt.forwards[fw.dir] == fw {
			delete(rt.forwards, fw.dir)
		}
		rt.mu.Unlock()
		fw.mu.Lock()
		fw.running = false
		fw.syncLocked()
		ts := fw.targets
		fw.mu.Unlock()
		if rt.t.Exists(fw.dir) {
			rt.setLocal(fw.dir, ts, nil)
		}
		fw.release()
	}()
	t := time.NewTicker(min(time.Second, rt.o.PortPoll))
	defer t.Stop()
	var polled time.Time
	for {
		select {
		case <-fw.ctx.Done():
			return
		case <-t.C:
		}
		if !rt.t.Exists(fw.sb.path) {
			return // the sandbox is gone
		}
		rt.touch(fw.sb.path)
		if fw.check() && time.Since(polled) >= rt.o.PortPoll {
			polled = time.Now()
			ctx, cancel := context.WithTimeout(fw.ctx, rt.o.Timeout)
			_ = rt.ensure(ctx, rt.unit(fw.sb.path), rt.o.PortPoll) // fills ports/ by the hook
			cancel()
		}
	}
}

// check reads whether the sandbox is running (its guard, from its live
// stream) and opens or closes the listeners to match.
func (fw *portForward) check() bool {
	running := fw.rt.sandboxRunning(fw.sb)
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if running != fw.running {
		fw.running = running
		fw.syncLocked()
		fw.publishLocked()
	}
	return running
}

// set takes the ports the sandbox now reports.
func (fw *portForward) set(ts []portTarget) {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	fw.targets = ts
	fw.syncLocked()
	fw.publishLocked()
}

func (fw *portForward) publishLocked() {
	local := map[string]int{}
	for name, pb := range fw.binds {
		local[name] = pb.local
	}
	fw.rt.setLocal(fw.dir, fw.targets, local)
}

// syncLocked opens a listener for each TCP port reported while the
// sandbox runs and the forward lasts, and closes the others.
func (fw *portForward) syncLocked() {
	want := map[string]portTarget{}
	if fw.running && fw.ctx.Err() == nil {
		for _, t := range fw.targets {
			if t.network == "tcp" {
				want[t.name] = t
			}
		}
	}
	for name, pb := range fw.binds {
		if t, ok := want[name]; ok && t.host == pb.t.host {
			pb.mu.Lock()
			pb.t = t
			pb.mu.Unlock()
			continue
		}
		pb.close()
		delete(fw.binds, name)
	}
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int { return want[a].port - want[b].port })
	for _, name := range names {
		if fw.binds[name] != nil {
			continue
		}
		t := want[name]
		ln, err := listenNear(t.port)
		if err != nil {
			continue // tried again at the next listing
		}
		ctx, cancel := context.WithCancel(fw.ctx)
		pb := &portBind{t: t, ln: ln, local: ln.Addr().(*net.TCPAddr).Port, ctx: ctx, cancel: cancel}
		fw.binds[name] = pb
		pb.wg.Add(1)
		go fw.accept(pb)
	}
}

// close stops the listener and every connection through it.
func (pb *portBind) close() {
	pb.cancel()
	_ = pb.ln.Close()
	pb.wg.Wait()
}

// listenNear listens on loopback at port, else the nearest free one above
// it (see portSearch), else anywhere.
func listenNear(port int) (net.Listener, error) {
	try := func(p int) (net.Listener, error) {
		return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
	}
	start := port
	if port < 1024 {
		if ln, err := try(port); err == nil {
			return ln, nil
		}
		start = port + privilegedOffset
	}
	for p := start; p < start+portSearch && p <= 65535; p++ {
		if ln, err := try(p); err == nil {
			return ln, nil
		}
	}
	return try(0)
}

func (fw *portForward) accept(pb *portBind) {
	defer pb.wg.Done()
	for {
		c, err := pb.ln.Accept()
		if err != nil {
			return
		}
		pb.wg.Add(1)
		go func() {
			defer pb.wg.Done()
			fw.serve(pb, c)
		}()
	}
}

// serve tunnels one accepted connection to its port in the sandbox. A
// sandbox that has stopped is not woken: the connection is closed.
func (fw *portForward) serve(pb *portBind, local net.Conn) {
	defer local.Close()
	ctx, cancel := context.WithCancel(pb.ctx)
	defer cancel()
	go func() { <-ctx.Done(); _ = local.Close() }()
	if !fw.rt.sandboxRunning(fw.sb) {
		return
	}
	pb.mu.Lock()
	t := pb.t
	pb.mu.Unlock()
	q := url.Values{"host": {t.host}, "port": {strconv.Itoa(t.port)}}
	dctx, dcancel := context.WithTimeout(ctx, 30*time.Second)
	ws, err := fw.rt.c.Dial(dctx, fw.tunnel+"?"+q.Encode())
	dcancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("%s: tunnel to %s:%d: %v", fw.dir, t.host, t.port, err)
		}
		return
	}
	ws.SetReadLimit(-1)
	defer ws.CloseNow()
	remote := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer remote.Close()
	if err := splice(local, remote); err == nil {
		_ = ws.Close(websocket.StatusNormalClosure, "done")
	}
}

// splice carries bytes both ways until both are done or either fails:
// local's bytes as Input frames (its end as CloseInput), the Stdout frames
// back to local (CloseOutput as a half close).
func splice(local net.Conn, remote net.Conn) error {
	var wmu sync.Mutex
	send := func(typ byte, p []byte) error {
		b := make([]byte, 5, 5+len(p))
		b[0] = typ
		binary.BigEndian.PutUint32(b[1:], uint32(len(p)))
		b = append(b, p...)
		wmu.Lock()
		defer wmu.Unlock()
		_, err := remote.Write(b)
		return err
	}
	errc := make(chan error, 2)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := local.Read(buf)
			if n > 0 {
				if werr := send(tunInput, buf[:n]); werr != nil {
					errc <- werr
					return
				}
			}
			if errors.Is(err, io.EOF) {
				errc <- send(tunCloseInput, nil)
				return
			}
			if err != nil {
				errc <- err
				return
			}
		}
	}()
	go func() {
		var hdr [5]byte
		for {
			if _, err := io.ReadFull(remote, hdr[:]); err != nil {
				errc <- err
				return
			}
			p := make([]byte, binary.BigEndian.Uint32(hdr[1:]))
			if _, err := io.ReadFull(remote, p); err != nil {
				errc <- err
				return
			}
			switch hdr[0] {
			case tunStdout:
				if _, err := local.Write(p); err != nil {
					errc <- err
					return
				}
			case tunCloseOutput:
				if cw, ok := local.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				}
				errc <- nil
				return
			case tunError:
				errc <- fmt.Errorf("tunnel: %s", strings.TrimSpace(string(p)))
				return
			}
		}
	}()
	for range 2 {
		if err := <-errc; err != nil {
			return err
		}
	}
	return nil
}

// sandboxRunning says whether the sandbox at sb passes its guard
// (live/displayState=running), read from its live stream.
func (rt *Runtime) sandboxRunning(sb *loc) bool {
	g := sb.tn.get
	if g == nil || g.Annot == nil || g.Annot.Guard == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	for _, cond := range strings.Split(g.Annot.Guard, ";") {
		file, want, ok := strings.Cut(strings.TrimSpace(cond), "=")
		if !ok {
			continue
		}
		p := join(sb.path, file)
		if fl := rt.parse(p[:strings.LastIndex(p, "/")]); fl.tn == nil || fl.tn.liveInto == nil {
			return false // only what a live stream keeps is read here
		}
		got, err := rt.fresh(ctx, sb, file)
		if err != nil || !contains(strings.Split(want, ","), got) {
			return false
		}
	}
	return true
}
