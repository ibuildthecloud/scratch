package specfs

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"dbx9p/discobox"
	"dbx9p/spec9p"
	"dbx9p/tree"
)

// fake is discobox's API behind api serve, for one server (s) with one
// project (P): enough of it to drive the runtime, recording every request.
type fake struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	reqs        []string            // METHOD PATH?QUERY, in order
	bodies      map[string][]string // METHOD PATH → bodies sent
	sandboxes   map[string]map[string]any
	execs       map[string]map[string]any
	files       map[string]*ffile // relative to home; "" is home
	refuse      map[string]int    // METHOD PATH → status to refuse with
	noSpec      bool
	sseIDs      []string // Last-Event-ID|lastEventId of each connection
	sse         chan string
	frames      [][]byte // frames attach clients sent: type, then payload
	attachLive  chan []byte
	attachCount int
	// tunnels maps a port in a sandbox to the address that stands for it
	// here: tcp/attach dials it.
	tunnels map[int]string
	// creds is the project's credentials: secrets, bindings and the
	// requests waiting on a person (credfake_test.go).
	creds *creds
}

type ffile struct {
	dir     bool
	data    []byte
	version int
}

const api = "/v1/servers/s/api"

func newFake(t *testing.T) *fake {
	f := &fake{t: t, bodies: map[string][]string{}, refuse: map[string]int{},
		sse: make(chan string, 64), attachLive: make(chan []byte, 8),
		sandboxes: map[string]map[string]any{
			"S1": sandbox("S1", "First", map[string]any{"repo": "a/b", "pr": "7"}),
			"S2": sandbox("S2", "Second", nil),
		},
		execs: map[string]map[string]any{
			"E1": {"id": "E1", "status": "running", "tty": true, "primary": true, "command": []any{"bash"}},
			"E2": {"id": "E2", "status": "exited", "tty": false, "primary": false, "command": []any{"true"}},
		},
		creds: newCreds(),
		files: map[string]*ffile{
			"":           {dir: true},
			"a.txt":      {data: []byte("hello\n"), version: 1},
			"src":        {dir: true},
			"src/main.c": {data: []byte("int main;\n"), version: 1},
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func sandbox(id, title string, tags map[string]any) map[string]any {
	return map[string]any{
		"id": id, "projectId": "P", "displayName": title + " (display)", "createdAt": "2026-01-02T03:04:05Z",
		"meta":   map[string]any{"name": title, "tags": tags},
		"config": map[string]any{"name": "cfg-" + id,
			"source": map[string]any{"slug": "primary", "url": "https://x/" + id, "destination": map[string]any{"directory": "/src"}},
			"sourceCodeReferences": map[string]any{"/opt/lib": map[string]any{"slug": "lib", "url": "https://x/lib", "purpose": "work"}}},
	}
}

// event is a sandbox-events event for a sandbox in state.
func event(id, sid, kind, state string) string {
	d, _ := json.Marshal(map[string]any{"projectId": "P", "sandboxId": sid, "name": "name-" + sid,
		"displayState": state, "runtimeState": state, "program": map[string]any{"state": "idle"},
		"tags": map[string]any{"repo": "a/b"}})
	return fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", id, kind, d)
}

// mark is the event that ends a replay: only an id.
func mark(id string) string { return "id: " + id + "\n\n" }

func (f *fake) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reqs {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func (f *fake) body(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.bodies[key]...)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "title": title, "detail": detail})
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	b, _ := io.ReadAll(r.Body)
	key := r.Method + " " + p
	f.mu.Lock()
	q := ""
	if r.URL.RawQuery != "" {
		q = "?" + r.URL.RawQuery
	}
	f.reqs = append(f.reqs, key+q)
	if r.Method != http.MethodGet {
		f.bodies[key] = append(f.bodies[key], string(b))
	}
	status := f.refuse[key]
	f.mu.Unlock()
	if status != 0 {
		problem(w, status, "Refused", "the fake says no")
		return
	}
	if p == "/v1/servers" {
		writeJSON(w, map[string]any{"servers": []any{map[string]any{"name": "s", "address": "unix:///x", "id": "ID", "primary": true}}})
		return
	}
	rest, ok := strings.CutPrefix(p, api)
	if !ok {
		http.NotFound(w, r)
		return
	}
	sb := "/projects/P/sandboxes/"
	switch {
	case rest == "/openapi.yaml":
		f.mu.Lock()
		no := f.noSpec
		f.mu.Unlock()
		if no {
			problem(w, 404, "Not Found", "no document")
			return
		}
		_, _ = w.Write(spec9p.EmbeddedServerYAML())
	case rest == "/projects":
		writeJSON(w, map[string]any{"projects": []any{map[string]any{"id": "P", "name": "Proj", "default": true}}})
	case rest == "/projects/P":
		writeJSON(w, map[string]any{"id": "P", "name": "Proj", "default": true})
	case rest == "/projects/P/events":
		f.events(w, r)
	case rest == "/projects/P/sandboxes" && r.Method == http.MethodGet:
		f.mu.Lock()
		var list []any
		ids := make([]string, 0, len(f.sandboxes))
		for id := range f.sandboxes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			list = append(list, f.sandboxes[id])
		}
		f.mu.Unlock()
		writeJSON(w, map[string]any{"sandboxes": list})
	case strings.HasPrefix(rest, sb):
		f.sandbox(w, r, strings.Split(strings.TrimPrefix(rest, sb), "/"), b)
	case rest == "/projects/P/ssh-keys" && r.Method == http.MethodPost:
		writeJSON(w, map[string]any{"id": "key1", "name": "k", "publicKey": "ssh-ed25519 AAAA"})
	case rest == "/projects/P/ssh-keys":
		writeJSON(w, map[string]any{"sshKeys": []any{}})
	case rest == "/projects/P/default" && r.Method == http.MethodPut:
		w.WriteHeader(204)
	case f.creds.serve(w, r, rest, b):
	default:
		problem(w, 404, "Not Found", "fake: no "+key)
	}
}

func (f *fake) sandbox(w http.ResponseWriter, r *http.Request, segs []string, body []byte) {
	f.mu.Lock()
	s := f.sandboxes[segs[0]]
	f.mu.Unlock()
	if s == nil {
		problem(w, 404, "Not Found", "no sandbox "+segs[0])
		return
	}
	switch {
	case len(segs) == 1 && r.Method == http.MethodGet:
		f.mu.Lock()
		b, _ := json.Marshal(s)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	case len(segs) == 1 && r.Method == http.MethodPatch, len(segs) == 2 && segs[1] == "meta":
		writeJSON(w, s)
	case len(segs) == 2 && segs[1] == "start":
		writeJSON(w, map[string]any{"id": segs[0], "accepted": true})
	case len(segs) == 4 && segs[1] == "agent" && segs[2] == "tcp" && segs[3] == "attach":
		f.tunnel(w, r)
	case len(segs) >= 3 && segs[1] == "agent" && segs[2] == "execs":
		f.exec(w, r, segs[3:])
	case len(segs) == 4 && segs[1] == "agent" && segs[2] == "files":
		f.file(w, r, segs[3], body)
	default:
		problem(w, 404, "Not Found", "fake: no "+r.Method+" "+r.URL.Path)
	}
}

func (f *fake) exec(w http.ResponseWriter, r *http.Request, segs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case len(segs) == 0:
		writeJSON(w, map[string]any{"execs": []any{f.execs["E1"], f.execs["E2"]}})
	case len(segs) == 1 && f.execs[segs[0]] != nil:
		writeJSON(w, f.execs[segs[0]])
	case len(segs) == 2 && segs[1] == "screen":
		writeJSON(w, map[string]any{"cols": 100, "rows": 30, "lines": []any{"$ "}})
	case len(segs) == 2 && segs[1] == "logs":
		writeJSON(w, map[string]any{"entries": []any{map[string]any{"data": "aGVsbG8K", "stream": "stdout", "timestamp": "2026-01-02T03:04:05Z"}}})
	case len(segs) == 2 && segs[1] == "attach":
		f.attachCount++
		f.mu.Unlock()
		f.attach(w, r)
		f.mu.Lock()
	default:
		problem(w, 404, "Not Found", "no exec")
	}
}

// events is the project's sandbox-events stream: what the test puts in
// f.sse, until it puts "close".
func (f *fake) events(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.sseIDs = append(f.sseIDs, r.Header.Get("Last-Event-ID")+"|"+r.URL.Query().Get("lastEventId"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	_, _ = io.WriteString(w, "retry: 2000\n\n")
	fl.Flush()
	for {
		select {
		case s := <-f.sse:
			if s == "close" {
				return
			}
			_, _ = io.WriteString(w, s)
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (f *fake) file(w http.ResponseWriter, r *http.Request, op string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rel := func(p string) string {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/")
		return p
	}
	stat := func(p string) map[string]any {
		x := f.files[p]
		t := "file"
		if x.dir {
			t = "directory"
		}
		return map[string]any{"path": "/home/u/" + p, "name": path.Base("/" + p), "type": t, "size": len(x.data),
			"mode": 0o644, "modifiedAt": "2026-01-02T03:04:05Z", "version": strconv.Itoa(x.version)}
	}
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	switch op {
	case "stat":
		p := rel(r.URL.Query().Get("path"))
		if f.files[p] == nil {
			problem(w, 404, "Not Found", "no such file")
			return
		}
		writeJSON(w, stat(p))
	case "list":
		p := rel(r.URL.Query().Get("path"))
		var es []any
		var names []string
		for k := range f.files {
			if k != "" && path.Dir("/"+k) == path.Clean("/"+p) {
				names = append(names, k)
			}
		}
		sort.Strings(names)
		for _, k := range names {
			es = append(es, stat(k))
		}
		writeJSON(w, map[string]any{"path": p, "entries": es})
	case "content":
		p := rel(r.URL.Query().Get("path"))
		x := f.files[p]
		if r.Method == http.MethodPut {
			if v := r.URL.Query().Get("ifVersion"); v != "" && (x == nil || strconv.Itoa(x.version) != v) {
				problem(w, 412, "Precondition Failed", "the file changed")
				return
			}
			if x == nil {
				x = &ffile{}
				f.files[p] = x
			}
			x.data, x.version = append([]byte(nil), body...), x.version+1
			writeJSON(w, stat(p))
			return
		}
		if x == nil {
			problem(w, 404, "Not Found", "no such file")
			return
		}
		off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		n, err := strconv.Atoi(r.URL.Query().Get("length"))
		if err != nil {
			n = len(x.data)
		}
		off = min(off, len(x.data))
		_, _ = w.Write(x.data[off:min(off+n, len(x.data))])
	case "remove":
		p := rel(req["path"].(string))
		delete(f.files, p)
		w.WriteHeader(204)
	case "mkdir":
		p := rel(req["path"].(string))
		f.files[p] = &ffile{dir: true}
		writeJSON(w, stat(p))
	case "move":
		from, to := rel(req["from"].(string)), rel(req["to"].(string))
		f.files[to] = f.files[from]
		delete(f.files, from)
		writeJSON(w, stat(to))
	default:
		problem(w, 404, "Not Found", "no "+op)
	}
}

// attach is an exec's attach: it waits for Ready, sends a dump, then what
// the test puts in attachLive, recording every frame the client sends.
func (f *fake) attach(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ctx := r.Context()
	nc := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer nc.Close()
	ready := make(chan struct{})
	gone := make(chan struct{})
	go func() {
		var once sync.Once
		defer close(gone)
		for {
			var hdr [5]byte
			if _, err := io.ReadFull(nc, hdr[:]); err != nil {
				once.Do(func() { close(ready) })
				return
			}
			p := make([]byte, binary.BigEndian.Uint32(hdr[1:]))
			_, _ = io.ReadFull(nc, p)
			f.mu.Lock()
			f.frames = append(f.frames, append([]byte{hdr[0]}, p...))
			f.mu.Unlock()
			if hdr[0] == 8 {
				once.Do(func() { close(ready) })
			}
		}
	}()
	<-ready
	_, _ = nc.Write(frame(1, "DUMP"))
	for {
		select {
		case b := <-f.attachLive:
			_, _ = nc.Write(b)
		case <-gone:
			return
		case <-ctx.Done():
			return
		}
	}
}

func frame(typ byte, p string) []byte {
	b := make([]byte, 5, 5+len(p))
	b[0] = typ
	binary.BigEndian.PutUint32(b[1:], uint32(len(p)))
	return append(b, p...)
}

func (f *fake) sentFrames() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.frames...)
}

// env is a runtime on a fake API, its tree, and a 9P client of it.
type env struct {
	t  *testing.T
	f  *fake
	rt *Runtime
	tr *tree.Tree
	c  *pc
}

const (
	proj = "servers/s/projects/P"
	sbs  = proj + "/sandboxes"
)

func newEnv(t *testing.T, o Options, setup ...func(*fake)) *env {
	f := newFake(t)
	for _, s := range setup {
		s(f)
	}
	addr := "unix://" + listenUnixFor(t, f.srv)
	c, err := discobox.NewClient(addr)
	if err != nil {
		t.Fatal(err)
	}
	if o.Lazy == 0 {
		o.Lazy = time.Hour
	}
	if o.Poll == 0 {
		o.Poll = time.Hour
	}
	if o.Evict == 0 {
		o.Evict = time.Hour
	}
	o.ServerPoll, o.ProjectPoll = time.Hour, time.Hour
	tr := tree.New()
	rt := New(c, tr, o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rt.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	e := &env{t: t, f: f, rt: rt, tr: tr, c: dial9(t, tr)}
	return e
}

// listenUnixFor serves the fake's handler on a unix socket too, as api
// serve does.
func listenUnixFor(t *testing.T, s *httptest.Server) string {
	p := t.TempDir() + "/api.sock"
	l, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: s.Config.Handler}
	go func() { _ = hs.Serve(l) }()
	t.Cleanup(func() { _ = hs.Close() })
	return p
}

// eventually waits for cond, failing after a few seconds.
func (e *env) eventually(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// replay starts the project's stream with S1 and S2 and ends its replay.
func (e *env) replay() {
	e.t.Helper()
	e.f.sse <- event("1", "S1", "sandbox.created", "running")
	e.f.sse <- event("2", "S2", "sandbox.updated", "stopped")
	e.f.sse <- mark("2")
	e.eventually("the replay", func() bool {
		return strings.Contains(e.rt.syncText(e.rt.parse(sbs)), "state=live")
	})
}

// tunnel is the sandbox agent's tcp/attach: it dials what stands for the
// port, then pumps Input/CloseInput frames to it and its bytes back as
// Stdout frames, its end as CloseOutput.
func (f *fake) tunnel(w http.ResponseWriter, r *http.Request) {
	port, _ := strconv.Atoi(r.URL.Query().Get("port"))
	f.mu.Lock()
	addr := f.tunnels[port]
	f.mu.Unlock()
	if r.URL.Query().Get("host") == "" || addr == "" {
		problem(w, 502, "Bad Gateway", "dial: connection refused")
		return
	}
	tc, err := net.Dial("tcp", addr)
	if err != nil {
		problem(w, 502, "Bad Gateway", err.Error())
		return
	}
	defer tc.Close()
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	nc := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			var hdr [5]byte
			if _, err := io.ReadFull(nc, hdr[:]); err != nil {
				_ = tc.Close()
				return
			}
			p := make([]byte, binary.BigEndian.Uint32(hdr[1:]))
			_, _ = io.ReadFull(nc, p)
			switch hdr[0] {
			case 0:
				_, _ = tc.Write(p)
			case 7:
				_ = tc.(*net.TCPConn).CloseWrite()
			}
		}
	}()
	buf := make([]byte, 4096)
	for {
		n, err := tc.Read(buf)
		if n > 0 {
			_, _ = nc.Write(frame(1, string(buf[:n])))
		}
		if err != nil {
			_, _ = nc.Write(frame(13, ""))
			break
		}
	}
	<-gone
}

// creds is the fake's project credentials: its secrets, their bindings,
// and the requests waiting on a person, each kind answered on its own
// routes as discobox does (server/internal/handlers). Values are never
// kept or answered, only counted, as the API never returns one.
type creds struct {
	mu       sync.Mutex
	secrets  map[string]map[string]any
	values   map[string]int // secret ID → values written
	bindings map[string]map[string]any
	// inbox is every request, any status, as ApprovalRequest elements.
	inbox []map[string]any
	n     int
}

func newCreds() *creds {
	route := func(host string, paths ...string) map[string]any {
		r := map[string]any{"hosts": []any{host}}
		if len(paths) > 0 {
			var ps []any
			for _, p := range paths {
				ps = append(ps, p)
			}
			r["paths"] = ps
		}
		return r
	}
	c := &creds{
		secrets: map[string]map[string]any{
			"sec_gh": {"id": "sec_gh", "projectId": "P", "name": "github", "type": "token", "format": "ghp_{alnum:36}",
				"maxBindingTTLSeconds": 86400, "routes": []any{route("github.com"), route("api.github.com")},
				"createdAt": "2026-11-01T10:00:00Z", "updatedAt": "2026-11-20T10:00:00Z", "valueUpdatedAt": "2026-11-20T10:00:00Z",
				"ttlSeconds": 0},
			"sec_gh2": {"id": "sec_gh2", "projectId": "P", "name": "github-bot", "type": "token",
				"maxBindingTTLSeconds": 0, "routes": []any{route("*.github.com"), route("github.com")},
				"createdAt": "2026-11-02T10:00:00Z", "updatedAt": "2026-11-02T10:00:00Z", "valueUpdatedAt": "2026-11-02T10:00:00Z"},
			"sec_npm": {"id": "sec_npm", "projectId": "P", "name": "npm", "type": "token", "format": "npm_{base62:36}",
				"maxBindingTTLSeconds": 0, "routes": []any{route("registry.npmjs.org")},
				"createdAt": "2026-10-01T10:00:00Z", "updatedAt": "2026-10-01T10:00:00Z", "valueUpdatedAt": "2026-10-01T10:00:00Z",
				"ttlSeconds": 3600, "staleAt": "2026-10-01T11:00:00Z", "refreshCommand": []any{"npm", "token", "create"}},
		},
		values: map[string]int{"sec_gh": 1, "sec_gh2": 1, "sec_npm": 1},
		bindings: map[string]map[string]any{
			"bnd_1": {"id": "bnd_1", "projectId": "P", "secretId": "sec_gh", "secretName": "github", "targetKind": "sandbox",
				"targetId": "S1", "envVar": "GH_TOKEN", "use": true, "delegate": false, "createdAt": "2026-11-21T10:00:00Z",
				"updatedAt": "2026-11-21T10:00:00Z", "expiresAt": "2026-11-22T10:00:00Z", "createdBy": "user:me"},
			"bnd_2": {"id": "bnd_2", "projectId": "P", "secretId": "sec_npm", "secretName": "npm", "targetKind": "project",
				"targetId": "P", "envVar": "NPM_TOKEN", "use": true, "delegate": false, "createdAt": "2026-10-02T10:00:00Z",
				"updatedAt": "2026-10-02T10:00:00Z", "createdBy": "user:me"},
		},
	}
	c.inbox = []map[string]any{
		{"kind": "credential", "credential": map[string]any{"id": "sreq_both", "projectId": "P", "sandboxId": "S1",
			"requestedBy": "agent:S1", "status": "pending", "name": "github", "envName": "GH_TOKEN", "ttlSeconds": 7200,
			"justification": "push the fix branch and open a PR", "createdAt": "2026-11-26T09:00:00Z", "updatedAt": "2026-11-26T09:00:00Z",
			"use":      map[string]any{"add": true, "routes": []any{route("github.com", "/acme/app.git/**")}},
			"delegate": map[string]any{"routes": []any{route("api.github.com", "/repos/acme/app/**")}}}},
		{"kind": "credential", "credential": map[string]any{"id": "sreq_use", "projectId": "P", "sandboxId": "S2",
			"requestedBy": "agent:S2", "status": "pending", "name": "npm", "envName": "NPM_TOKEN",
			"justification": "install the private packages", "createdAt": "2026-11-26T08:00:00Z", "updatedAt": "2026-11-26T08:00:00Z",
			"use": map[string]any{"routes": []any{route("registry.npmjs.org")}}}},
		{"kind": "trust", "trust": map[string]any{"id": "htr_1", "projectId": "P", "sandboxId": "S1", "requestedBy": "agent:S1",
			"status": "pending", "host": "git.internal.example", "justification": "clone the internal mirror", "grantTTLSeconds": 86400,
			"createdAt": "2026-11-26T07:00:00Z", "updatedAt": "2026-11-26T07:00:00Z",
			"observedChain": []any{
				map[string]any{"subject": "CN=git.internal.example", "issuer": "CN=Example CA", "isCA": false, "selfSigned": false,
					"sha256": "aa11", "spkiSha256": "bb22", "notBefore": "2026-01-01T00:00:00Z", "notAfter": "2027-01-01T00:00:00Z", "pem": "-----"},
				map[string]any{"subject": "CN=Example CA", "issuer": "CN=Example CA", "isCA": true, "selfSigned": true,
					"sha256": "cc33", "spkiSha256": "dd44", "notBefore": "2025-01-01T00:00:00Z", "notAfter": "2035-01-01T00:00:00Z", "pem": "-----"}}}},
		{"kind": "refresh", "refresh": map[string]any{"id": "sref_1", "projectId": "P", "sandboxId": "S2", "secretId": "sec_npm",
			"secretName": "npm", "cause": "stale", "status": "pending", "createdAt": "2026-11-26T06:00:00Z"}},
		{"kind": "adoption", "adoption": map[string]any{"id": "adr_1", "projectId": "P", "requesterSandboxId": "S1", "requesterName": "First",
			"childSandboxId": "S2", "childName": "Second", "justification": "take over the release work", "status": "pending",
			"readOnly": false, "createdAt": "2026-11-26T05:00:00Z", "updatedAt": "2026-11-26T05:00:00Z"}},
		{"kind": "apiAccess", "apiAccess": map[string]any{"id": "aar_1", "projectId": "P", "requesterSandboxId": "S2",
			"justification": "start review boxes", "status": "pending", "createdAt": "2026-11-26T04:00:00Z", "updatedAt": "2026-11-26T04:00:00Z"}},
		{"kind": "credential", "credential": map[string]any{"id": "sreq_old", "projectId": "P", "sandboxId": "S1",
			"requestedBy": "agent:S1", "status": "approved", "name": "github", "envName": "GH_TOKEN", "secretId": "sec_gh",
			"createdAt": "2026-11-01T09:00:00Z", "updatedAt": "2026-11-01T09:05:00Z",
			"use": map[string]any{"outcome": "approved", "routes": []any{route("github.com")}}}},
	}
	return c
}

// req finds a request of kind by ID: the element and its object.
func (c *creds) req(kind, id string) map[string]any {
	for _, e := range c.inbox {
		if e["kind"] == kind {
			if o := e[kind].(map[string]any); o["id"] == id {
				return o
			}
		}
	}
	return nil
}

func sortedVals(m map[string]map[string]any) []any {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var out []any
	for _, k := range ks {
		out = append(out, m[k])
	}
	return out
}

// serve answers the credential routes of project P (rest is the path
// below the server's api), and says whether it did.
func (c *creds) serve(w http.ResponseWriter, r *http.Request, rest string, body []byte) bool {
	p, ok := strings.CutPrefix(rest, "/projects/P/")
	if !ok {
		return false
	}
	segs := strings.Split(p, "/")
	var in map[string]any
	if len(body) > 0 {
		d := json.NewDecoder(strings.NewReader(string(body)))
		d.UseNumber()
		if d.Decode(&in) != nil {
			problem(w, 400, "Bad Request", "body is not a JSON object")
			return true
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now().UTC().Format(time.RFC3339)
	get, post := r.Method == http.MethodGet, r.Method == http.MethodPost
	refuse := func(detail string) { problem(w, 422, "Unprocessable Entity", detail) }
	decide := func(o map[string]any, status string) {
		o["status"], o["updatedAt"], o["decidedAt"], o["decidedBy"] = status, now, now, "user:me"
		writeJSON(w, o)
	}
	switch {
	case p == "approval-requests" && get:
		st := r.URL.Query().Get("status")
		var out []any
		for _, e := range c.inbox {
			s := e[e["kind"].(string)].(map[string]any)["status"]
			if st == "" || s == st {
				out = append(out, e)
			}
		}
		writeJSON(w, map[string]any{"approvalRequests": out})
	case p == "secrets" && get:
		writeJSON(w, map[string]any{"secrets": sortedVals(c.secrets)})
	case p == "secrets" && post:
		name, _ := in["name"].(string)
		v, _ := in["value"].(map[string]any)
		if name == "" || in["type"] == nil || v == nil {
			refuse("name, type and value are required")
			return true
		}
		for _, s := range c.secrets {
			if s["name"] == name {
				problem(w, 409, "Conflict", "a secret named "+name+" exists")
				return true
			}
		}
		c.n++
		id := fmt.Sprintf("sec_new%d", c.n)
		s := map[string]any{"id": id, "projectId": "P", "name": name, "type": in["type"], "createdAt": now, "updatedAt": now,
			"valueUpdatedAt": now, "maxBindingTTLSeconds": 3600}
		for _, k := range []string{"format", "maxBindingTTLSeconds", "ttlSeconds", "routes", "allowRaw", "refreshCommand"} {
			if x, ok := in[k]; ok {
				s[k] = x
			}
		}
		c.secrets[id], c.values[id] = s, 1
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(s)
	case len(segs) == 2 && segs[0] == "secrets" && c.secrets[segs[1]] != nil:
		s := c.secrets[segs[1]]
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, s)
		case http.MethodPut:
			for k, x := range in {
				if k == "value" {
					c.values[segs[1]]++
					s["valueUpdatedAt"] = now
					continue
				}
				s[k] = x
			}
			s["updatedAt"] = now
			writeJSON(w, s)
		case http.MethodDelete:
			delete(c.secrets, segs[1])
			for id, b := range c.bindings {
				if b["secretId"] == segs[1] {
					delete(c.bindings, id)
				}
			}
			w.WriteHeader(204)
		default:
			return false
		}
	case len(segs) == 3 && segs[0] == "secrets" && segs[2] == "refresh" && post && c.secrets[segs[1]] != nil:
		if in["value"] == nil || in["via"] == nil {
			refuse("value and via are required")
			return true
		}
		c.values[segs[1]]++
		c.secrets[segs[1]]["valueUpdatedAt"] = now
		if id, _ := in["requestId"].(string); id != "" {
			if o := c.req("refresh", id); o != nil {
				o["status"], o["closedAt"] = "answered", now
			}
		}
		writeJSON(w, c.secrets[segs[1]])
	case p == "secret-bindings" && get:
		writeJSON(w, map[string]any{"secretBindings": sortedVals(c.bindings)})
	case len(segs) == 2 && segs[0] == "secret-bindings" && c.bindings[segs[1]] != nil:
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, c.bindings[segs[1]])
		case http.MethodDelete:
			delete(c.bindings, segs[1])
			writeJSON(w, map[string]any{"deleted": []any{segs[1]}})
		default:
			return false
		}
	case len(segs) >= 2 && segs[0] == "secret-requests" && c.req("credential", segs[1]) != nil:
		o := c.req("credential", segs[1])
		switch {
		case len(segs) == 2 && get:
			writeJSON(w, o)
		case len(segs) == 3 && segs[2] == "approve" && post:
			if o["status"] != "pending" {
				problem(w, 409, "Conflict", "the request was answered")
				return true
			}
			approving := false
			for _, part := range []string{"use", "delegate"} {
				_, asked := o[part]
				d, answered := in[part].(map[string]any)
				switch {
				case asked && !answered:
					refuse("the " + part + " part needs a decision")
					return true
				case !asked && answered:
					refuse("the request has no " + part + " part")
					return true
				case answered && d["decision"] == "approve":
					approving = true
				}
			}
			if approving && in["secretId"] == nil {
				refuse("a person must name a secret when approving a part")
				return true
			}
			for _, part := range []string{"use", "delegate"} {
				if d, ok := in[part].(map[string]any); ok {
					o[part].(map[string]any)["outcome"] = map[string]string{"approve": "approved", "deny": "denied"}[fmt.Sprint(d["decision"])]
				}
			}
			if id, ok := in["secretId"].(string); ok {
				o["secretId"] = id
			}
			decide(o, map[bool]string{true: "approved", false: "denied"}[approving])
		case len(segs) == 3 && segs[2] == "deny" && post:
			decide(o, "denied")
		default:
			return false
		}
	case len(segs) >= 2 && segs[0] == "trust-requests" && c.req("trust", segs[1]) != nil:
		o := c.req("trust", segs[1])
		switch {
		case len(segs) == 2 && get:
			writeJSON(w, o)
		case len(segs) == 3 && segs[2] == "approve" && post:
			pin, _ := in["pin"].(map[string]any)
			if pin == nil || pin["kind"] == nil || pin["sha256"] == nil {
				refuse("pin.kind and pin.sha256 are required")
				return true
			}
			decide(o, "approved")
		case len(segs) == 3 && segs[2] == "deny" && post:
			decide(o, "denied")
		default:
			return false
		}
	case p == "secret-refresh-requests" && get:
		var out []any
		for _, e := range c.inbox {
			if e["kind"] == "refresh" {
				out = append(out, e["refresh"])
			}
		}
		writeJSON(w, map[string]any{"secretRefreshRequests": out})
	case len(segs) == 3 && segs[0] == "secret-refresh-requests" && segs[2] == "dismiss" && post && c.req("refresh", segs[1]) != nil:
		o := c.req("refresh", segs[1])
		o["status"], o["closedAt"] = "dismissed", now
		writeJSON(w, o)
	case len(segs) >= 2 && (segs[0] == "adoption-requests" || segs[0] == "api-access-requests"):
		kind := map[string]string{"adoption-requests": "adoption", "api-access-requests": "apiAccess"}[segs[0]]
		o := c.req(kind, segs[1])
		switch {
		case o == nil:
			return false
		case len(segs) == 2 && get:
			writeJSON(w, o)
		case len(segs) == 3 && segs[2] == "approve" && post:
			decide(o, "approved")
		case len(segs) == 3 && segs[2] == "deny" && post:
			decide(o, "denied")
		default:
			return false
		}
	default:
		return false
	}
	return true
}
