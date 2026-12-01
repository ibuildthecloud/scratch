package specfs

import (
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// backend stands for a server inside the sandbox: it reads a request to
// its end, answers "got:REQUEST" and closes, which takes a half close
// each way through the tunnel.
func backend(t *testing.T) (string, func() int) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var n int
	ch := make(chan int, 64)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			ch <- 1
			go func() {
				defer c.Close()
				b, _ := io.ReadAll(c)
				_, _ = c.Write([]byte("got:" + string(b)))
			}()
		}
	}()
	return ln.Addr().String(), func() int {
		for {
			select {
			case <-ch:
				n++
			default:
				return n
			}
		}
	}
}

// ask sends req to 127.0.0.1:port, half closes, and reads the answer.
func ask(port, req string) (string, error) {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(req)); err != nil {
		return "", err
	}
	_ = c.(*net.TCPConn).CloseWrite()
	b, err := io.ReadAll(c)
	return string(b), err
}

func setPorts(f *fake, id string, ports ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ps := make([]any, len(ports))
	for i, p := range ports {
		ps[i] = p
	}
	f.sandboxes[id]["runtime"] = map[string]any{"agentStatus": map[string]any{"ports": ps}}
}

var (
	desktop = map[string]any{"port": 46900, "protocol": "http", "serviceId": "ai.discobox.desktop", "serviceName": "Desktop"}
	dbPort  = map[string]any{"port": 46901, "protocol": "tcp", "addresses": []any{"127.0.0.1"}}
	dnsPort = map[string]any{"port": 53, "protocol": "udp", "addresses": []any{"0.0.0.0"}}
)

func TestPorts(t *testing.T) {
	web, webConns := backend(t)
	db, _ := backend(t)
	e := newEnv(t, Options{Lazy: time.Millisecond, PortPoll: 20 * time.Millisecond}, func(f *fake) {
		f.tunnels = map[int]string{46900: web, 46901: db}
		setPorts(f, "S1", desktop, dbPort, dnsPort)
		setPorts(f, "S2", desktop)
	})
	e.replay()
	c := e.c
	ports := sbs + "/S1/ports"

	// The listing, and each port's fields, before anything is forwarded.
	names, err := c.ls(ports)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"46900", "46901", "53-udp", "ctl"} {
		if !slices.Contains(names, want) {
			t.Errorf("ports/ lacks %s: %v", want, names)
		}
	}
	for file, want := range map[string]string{"46900/serviceId": "ai.discobox.desktop", "46900/serviceName": "Desktop",
		"46900/protocol": "http", "46900/host": "localhost", "46900/network": "tcp", "46900/local": "", "46900/url": "",
		"46901/host": "localhost", "53-udp/network": "udp", "53-udp/host": "127.0.0.1", "forwarding": "false"} {
		if got := strings.TrimSuffix(c.mustCat(ports+"/"+file), "\n"); got != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
	if u := c.mustCat(ports + "/ctl"); !strings.Contains(u, "forward\n") || !strings.Contains(u, "unforward\n") {
		t.Errorf("ports/ctl = %q", u)
	}
	if e.f.count("GET "+api+"/projects/P/sandboxes/S1/agent/tcp") != 0 {
		t.Fatal("a tunnel was opened before anything was forwarded")
	}

	// forward: a loopback listener per TCP port; a connection is spliced
	// through the tunnel, both half closes included.
	if err := c.echo(ports+"/ctl", "forward\n"); err != nil {
		t.Fatal(err)
	}
	local := strings.TrimSpace(c.mustCat(ports + "/46900/local"))
	if local == "" {
		t.Fatal("46900 has no local port")
	}
	if got := strings.TrimSpace(c.mustCat(ports + "/46900/url")); got != "http://localhost:"+local {
		t.Errorf("url = %q", got)
	}
	if got := c.mustCat(ports + "/53-udp/local"); got != "\n" && got != "" {
		t.Errorf("udp local = %q", got)
	}
	if got := strings.TrimSpace(c.mustCat(ports + "/forwarding")); got != "true" {
		t.Errorf("forwarding = %q", got)
	}
	got, err := ask(local, "hello")
	if err != nil || got != "got:hello" {
		t.Fatalf("through the tunnel: %q, %v", got, err)
	}
	if n := webConns(); n != 1 {
		t.Errorf("backend saw %d connections", n)
	}
	if e.f.count("GET "+api+"/projects/P/sandboxes/S1/agent/tcp/attach?host=localhost&port=46900") != 1 {
		t.Errorf("tunnel requests: %v", e.f.reqs)
	}
	dbLocal := strings.TrimSpace(c.mustCat(ports + "/46901/local"))
	if got, err := ask(dbLocal, "select"); err != nil || got != "got:select" {
		t.Errorf("46901: %q, %v", got, err)
	}
	// The listener is on loopback only.
	if ln, err := net.Listen("tcp", "127.0.0.1:"+local); err == nil {
		ln.Close()
		t.Error("the local port isn't listened on")
	}

	// A port the sandbox stops reporting loses its listener, and an open
	// connection through it.
	held, err := net.Dial("tcp", "127.0.0.1:"+dbLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	_, _ = held.Write([]byte("x"))
	setPorts(e.f, "S1", desktop, dnsPort)
	e.eventually("46901 gone", func() bool { return !e.tr.Exists(ports + "/46901") })
	e.eventually("46901's listener closed", func() bool {
		cn, err := net.DialTimeout("tcp", "127.0.0.1:"+dbLocal, 100*time.Millisecond)
		if err == nil {
			cn.Close()
		}
		return err != nil
	})
	_ = held.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(held); err != nil {
		t.Errorf("the held connection wasn't closed: %v", err)
	}
	// A port that appears is forwarded.
	setPorts(e.f, "S1", desktop, dbPort, dnsPort)
	e.eventually("46901 back", func() bool { return e.tr.Get(ports+"/46901", "local") != "" })

	// The sandbox stops: the listeners close (a connection would start
	// it), and open again when it runs.
	e.f.sse <- event("3", "S1", "sandbox.updated", "stopped")
	e.eventually("closed while stopped", func() bool { return e.tr.Get(ports+"/46900", "local") == "" })
	if _, err := ask(local, "x"); err == nil {
		t.Error("a stopped sandbox's port answered")
	}
	e.f.sse <- event("4", "S1", "sandbox.updated", "running")
	e.eventually("open when running", func() bool { return e.tr.Get(ports+"/46900", "local") != "" })
	local = e.tr.Get(ports+"/46900", "local")
	if got, err := ask(local, "again"); err != nil || got != "got:again" {
		t.Errorf("after the restart: %q, %v", got, err)
	}

	// unforward: every listener closes; the ports stay listed.
	if err := c.echo(ports+"/ctl", "unforward\n"); err != nil {
		t.Fatal(err)
	}
	if got := c.mustCat(ports + "/46900/local"); strings.TrimSpace(got) != "" {
		t.Errorf("local after unforward = %q", got)
	}
	if got := strings.TrimSpace(c.mustCat(ports + "/forwarding")); got != "false" {
		t.Errorf("forwarding = %q", got)
	}
	if _, err := ask(local, "x"); err == nil {
		t.Error("answered after unforward")
	}
	e.rt.mu.Lock()
	n := len(e.rt.forwards)
	e.rt.mu.Unlock()
	if n != 0 {
		t.Errorf("%d forwards left", n)
	}

	// A stopped sandbox's forward opens nothing, and doesn't wake it.
	if err := c.echo(sbs+"/S2/ports/ctl", "forward\n"); err != nil {
		t.Fatal(err)
	}
	if got := c.mustCat(sbs + "/S2/ports/46900/local"); strings.TrimSpace(got) != "" {
		t.Errorf("stopped S2 forwarded at %q", got)
	}
	// The sandbox goes away: so does its forward.
	e.f.sse <- event("5", "S2", "sandbox.deleted", "deleted")
	e.eventually("S2's forward ended", func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return len(e.rt.forwards) == 0
	})
	if e.f.count("GET "+api+"/projects/P/sandboxes/S2/agent/tcp") != 0 || e.f.count("POST "+api+"/projects/P/sandboxes/S2/start") != 0 {
		t.Error("S2 was tunneled to or started")
	}
}
