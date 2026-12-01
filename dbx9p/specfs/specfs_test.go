package specfs

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"dbx9p/p9"
	"dbx9p/spec9p"
)

// TestRouterParams holds the router to discobox's document: every item
// template that an operation's path names has that parameter, so a request
// can be built for it.
func TestRouterParams(t *testing.T) {
	doc, err := spec9p.EmbeddedServer()
	if err != nil {
		t.Fatal(err)
	}
	routes, err := spec9p.New(doc, spec9p.DefaultOverlay()).Classify()
	if err != nil {
		t.Fatal(err)
	}
	r := newRouter(routes)
	for _, rt := range r.routes {
		for _, p := range rt.Op.PathParams() {
			segs := spec9p.Segments(spec9p.TreePath(rt.Op))
			path := make([]string, len(segs))
			for i, s := range segs {
				path[i] = s
				if spec9p.IsParam(s) {
					path[i] = "X" + strings.Trim(s, "{}")
				}
			}
			_, params, _ := r.match(path)
			if params[p] != "X"+p {
				t.Errorf("%s: {%s} is %q at %s", rt.Op.ID, p, params[p], strings.Join(path, "/"))
			}
		}
	}
	sb, _, _ := r.match([]string{"projects", "P", "sandboxes", "S"})
	if sb.get == nil || sb.verbs["start"] == nil || sb.static["live"] == nil || sb.static["live"].liveInto == nil || sb.static["files"].mirror == nil {
		t.Errorf("sandboxes/S: get %v, start %v, live/, files/ not as expected", sb.get != nil, sb.verbs["start"] != nil)
	}
}

func TestTreeFromSpec(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	c := e.c
	names, err := c.ls(proj)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ctl", "events", "json", "sync", "sandboxes", "index", "sandbox-events", "name", "default", "pools"} {
		if !slices.Contains(names, want) {
			t.Errorf("%s/ lacks %s: %v", proj, want, names)
		}
	}
	if got := c.mustCat(proj + "/name"); got != "Proj\n" {
		t.Errorf("name = %q", got)
	}
	if got := c.mustCat("servers/s/sync"); !strings.Contains(got, "spec=fetched") {
		t.Errorf("server sync = %q", got)
	}
	// Membership and live/ come from the stream.
	names, _ = c.ls(sbs)
	if !slices.Contains(names, "S1") || !slices.Contains(names, "S2") {
		t.Fatalf("sandboxes/ = %v", names)
	}
	if got := c.mustCat(sbs + "/S1/live/displayState"); got != "running\n" {
		t.Errorf("live/displayState = %q", got)
	}
	if got := c.mustCat(sbs + "/S1/live/program/state"); got != "idle\n" {
		t.Errorf("live/program/state = %q", got)
	}
	if got := c.mustCat(sbs + "/S1/live/tags"); got != "repo=a/b\n" {
		t.Errorf("live/tags = %q", got)
	}
	// The item's fields, from its GET, by the API's names.
	if got := c.mustCat(sbs + "/S1/meta/name"); got != "First\n" {
		t.Errorf("meta/name = %q", got)
	}
	if got := c.mustCat(sbs + "/S1/meta/tags"); got != "pr=7\nrepo=a/b\n" {
		t.Errorf("meta/tags = %q", got)
	}
	if got := c.mustCat(sbs + "/S1/displayName"); got != "First (display)\n" {
		t.Errorf("displayName = %q", got)
	}
	// A directory of data is laid out when it's read.
	if got := c.mustCat(sbs + "/S1/config/source/url"); got != "https://x/S1\n" {
		t.Errorf("config/source/url = %q", got)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(c.mustCat(sbs+"/S1/config/json")), &v); err != nil || v["name"] != "cfg-S1" {
		t.Errorf("config/json = %v, %v", v, err)
	}
	// The hand-written views.
	idx := c.mustCat(proj + "/index")
	if !strings.Contains(idx, "S1\tname-S1\tFirst\trunning\tidle\t\t2026-01-02T03:04:05Z\n") {
		t.Errorf("index = %q", idx)
	}
	names, _ = c.ls(sbs + "/S1/sources")
	if !slices.Contains(names, "primary") {
		t.Errorf("sources/ = %v", names)
	}
	// ctl lists the verbs with their arguments.
	usage := c.mustCat(sbs + "/S1/ctl")
	for _, want := range []string{"start force=boolean\n", "refresh\n", "delete\n"} {
		if !strings.Contains(usage, want) {
			t.Errorf("ctl lacks %q:\n%s", want, usage)
		}
	}
	if got := c.mustCat(sbs + "/S1/meta/ctl"); !strings.Contains(got, "tag KEY=VALUE…") || !strings.Contains(got, "untag KEY…") {
		t.Errorf("meta/ctl = %q", got)
	}
	// Execs: a listing, its entries' fields, and their files.
	names, _ = c.ls(sbs + "/S1/execs")
	if !slices.Contains(names, "E1") || !slices.Contains(names, "E2") {
		t.Errorf("execs/ = %v", names)
	}
	if got := c.mustCat(sbs + "/S1/execs/E1/primary"); got != "true\n" {
		t.Errorf("primary = %q", got)
	}
	names, _ = c.ls(sbs + "/S1/execs/E1")
	for _, want := range []string{"attach", "input", "logs", "lifecycle", "screen", "wait", "run"} {
		if !slices.Contains(names, want) {
			t.Errorf("execs/E1/ lacks %s: %v", want, names)
		}
	}
	// A name nobody has can't be walked to, and rm is refused.
	if _, err := c.walk(sbs + "/S9"); err == nil {
		t.Error("walked to a sandbox the stream never sent")
	}
	fid, _ := c.walk(sbs + "/S1/meta/name")
	if r := c.rpc(&p9.Fcall{Type: p9.Tremove, Fid: fid}); r.Type != p9.Rerror {
		t.Error("rm of a field worked")
	}
}

func TestLazyReuseAndRefetch(t *testing.T) {
	e := newEnv(t, Options{Lazy: 300 * time.Millisecond})
	e.replay()
	get := "GET " + api + "/projects/P/sandboxes/S1"
	e.c.mustCat(sbs + "/S1/displayName")
	e.c.mustCat(sbs + "/S1/meta/name")
	e.c.mustCat(sbs + "/S1/json")
	if n := e.f.count(get+"?") + e.f.count(get) - e.f.count(get+"/"); n != 1 {
		t.Errorf("%d GETs of S1 for three reads within Lazy; want 1", n)
	}
	e.f.mu.Lock()
	e.f.sandboxes["S1"]["displayName"] = "Changed"
	e.f.mu.Unlock()
	time.Sleep(400 * time.Millisecond)
	if got := e.c.mustCat(sbs + "/S1/displayName"); got != "Changed\n" {
		t.Errorf("after Lazy, displayName = %q", got)
	}
	// Entries a listing fills are refreshed by listing again, once.
	for range 3 {
		e.c.mustCat(sbs + "/S1/execs/E1/status")
		e.c.mustCat(sbs + "/S1/execs/E2/status")
	}
	if n := e.f.count("GET " + api + "/projects/P/sandboxes/S1/agent/execs/E"); n != 0 {
		t.Errorf("%d GETs of single execs; the listing should fill them", n)
	}
}

func TestWritesSendTheirBodies(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	c := e.c
	meta := "PATCH " + api + "/projects/P/sandboxes/S1/meta"
	if err := c.echo(sbs+"/S1/meta/name", "New title\n"); err != nil {
		t.Fatal(err)
	}
	if err := c.echo(sbs+"/S1/meta/ctl", "tag env=prod 'who=a b'\n"); err != nil {
		t.Fatal(err)
	}
	if err := c.echo(sbs+"/S1/meta/ctl", "untag env\n"); err != nil {
		t.Fatal(err)
	}
	if err := c.echo(sbs+"/S1/meta/setTags", "k=v\n"); err != nil {
		t.Fatal(err)
	}
	want := []string{`{"name":"New title"}`, `{"setTags":{"env":"prod","who":"a b"}}`, `{"removeTags":["env"]}`, `{"setTags":{"k":"v"}}`}
	if got := e.f.body(meta); !slices.Equal(got, want) {
		t.Errorf("meta PATCHes:\n got %q\nwant %q", got, want)
	}
	// A field of the item's own PATCH, typed by its schema.
	if err := c.echo(sbs+"/S1/discoboxApi", "true\n"); err != nil {
		t.Fatal(err)
	}
	if got := e.f.body("PATCH " + api + "/projects/P/sandboxes/S1"); !slices.Equal(got, []string{`{"discoboxApi":true}`}) {
		t.Errorf("sandbox PATCH = %q", got)
	}
	if err := c.echo(sbs+"/S1/discoboxApi", "maybe\n"); err == nil || !strings.Contains(err.Error(), "true or false") {
		t.Errorf("a bad value: %v", err)
	}
	// A verb, its body, and its answer read back on the same open.
	fid, err := c.open(sbs+"/S1/ctl", p9.ORDWR)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.write(fid, 0, "start force=true\n"); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.readAll(fid); !strings.Contains(got, `"accepted":true`) {
		t.Errorf("start's answer = %q", got)
	}
	c.clunk(fid)
	if got := e.f.body("POST " + api + "/projects/P/sandboxes/S1/start"); !slices.Equal(got, []string{`{"force":true}`}) {
		t.Errorf("start body = %q", got)
	}
	// A refusal fails the write, and reads back from ctl.
	e.f.mu.Lock()
	e.f.refuse["POST "+api+"/projects/P/sandboxes/S1/start"] = 409
	e.f.mu.Unlock()
	fid, _ = c.open(sbs+"/S1/ctl", p9.ORDWR)
	err = c.write(fid, 0, "start\n")
	if err == nil || err.Error() != "Refused: the fake says no" {
		t.Errorf("refused start: %v", err)
	}
	if got, _ := c.readAll(fid); got != "error: Refused: the fake says no\n" {
		t.Errorf("ctl read back = %q", got)
	}
	c.clunk(fid)
	// Bad arguments are refused before anything is sent.
	before := e.f.count("POST")
	for _, line := range []string{"start force=maybe\n", "start bogus=1\n", "nonesuch\n"} {
		if err := c.echo(sbs+"/S1/ctl", line); err == nil {
			t.Errorf("%q worked", line)
		}
	}
	if e.f.count("POST") != before {
		t.Error("a refused line sent a request")
	}
	// new reads back the new entry's name, then its JSON.
	fid, _ = c.open(proj+"/ssh-keys/ctl", p9.ORDWR)
	if err := c.write(fid, 0, "new name=k 'publicKey=ssh-ed25519 AAAA'\n"); err != nil {
		t.Fatal(err)
	}
	got, _ := c.readAll(fid)
	c.clunk(fid)
	if !strings.HasPrefix(got, "key1\n{") {
		t.Errorf("new read back %q", got)
	}
	if b := e.f.body("POST " + api + "/projects/P/ssh-keys"); len(b) != 1 || b[0] != `{"name":"k","publicKey":"ssh-ed25519 AAAA"}` {
		t.Errorf("new body = %q", b)
	}
	if err := c.echo(proj+"/ssh-keys/ctl", "new name=k\n"); err == nil || !strings.Contains(err.Error(), "missing publicKey") {
		t.Errorf("new without a required argument: %v", err)
	}
	// A flag that is a field: true PUTs; false has no DELETE, refused.
	if err := c.echo(proj+"/default", "true\n"); err != nil {
		t.Fatal(err)
	}
	if n := e.f.count("PUT " + api + "/projects/P/default"); n != 1 {
		t.Errorf("%d PUTs of default", n)
	}
	if err := c.echo(proj+"/default", "false\n"); err == nil {
		t.Error("default false worked with no DELETE")
	}
}

func TestGuardRefusesWakes(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay() // S2 is stopped
	c := e.c
	before := len(e.f.reqs)
	for _, p := range []string{"/execs/E1/logs", "/execs/E1/attach", "/execs/E1/lifecycle", "/files/a.txt"} {
		if _, err := c.cat(sbs + "/S2" + p); err == nil {
			t.Errorf("%s of a stopped sandbox worked", p)
		}
	}
	if _, err := c.ls(sbs + "/S2/files"); err == nil || !strings.Contains(err.Error(), "displayState is stopped") {
		t.Errorf("ls files/ of a stopped sandbox: %v", err)
	}
	if _, err := c.cat(sbs + "/S2/execs/E1/logs"); err == nil || !strings.Contains(err.Error(), "echo start >") {
		t.Errorf("the refusal says how to start it: %v", err)
	}
	e.f.mu.Lock()
	for _, r := range e.f.reqs[before:] {
		if strings.Contains(r, "/logs") || strings.Contains(r, "/attach") || strings.Contains(r, "/files/") || strings.Contains(r, "/events?") {
			t.Errorf("a guarded read sent %s", r)
		}
	}
	e.f.mu.Unlock()
	// Listing a wakes node shows its files, empty, without fetching it.
	names, err := c.ls(sbs + "/S2/execs/E1/resources")
	if err != nil || !slices.Contains(names, "sampledAt") {
		t.Errorf("resources/ = %v, %v", names, err)
	}
	if n := e.f.count("GET " + api + "/projects/P/sandboxes/S2/agent/execs/E1/resources"); n != 0 {
		t.Errorf("%d resources GETs", n)
	}
	// The exec's own guard: an exited exec is never attached.
	if _, err := c.cat(sbs + "/S1/execs/E2/attach"); err == nil || !strings.Contains(err.Error(), "status is exited") {
		t.Errorf("attach to an exited exec: %v", err)
	}
}

func TestFilesReadThrough(t *testing.T) {
	e := newEnv(t, Options{Lazy: time.Hour})
	e.replay()
	c := e.c
	fs := sbs + "/S1/files"
	names, err := c.ls(fs)
	if err != nil || !slices.Equal(names, []string{"a.txt", "src"}) {
		t.Fatalf("files/ = %v, %v", names, err)
	}
	if got := c.mustCat(fs + "/a.txt"); got != "hello\n" {
		t.Errorf("a.txt = %q", got)
	}
	e.f.mu.Lock()
	e.f.files["a.txt"].data = []byte("changed\n")
	e.f.mu.Unlock()
	// Contents are never kept: the next open reads through, even within
	// Lazy (which the listing and stat are kept for).
	if got := c.mustCat(fs + "/a.txt"); got != "changed\n" {
		t.Errorf("a.txt after a change = %q", got)
	}
	if n := e.f.count("GET " + api + "/projects/P/sandboxes/S1/agent/files/content?"); n < 2 {
		t.Errorf("%d content reads", n)
	}
	if got := c.mustCat(fs + "/src/main.c"); got != "int main;\n" {
		t.Errorf("src/main.c = %q", got)
	}
	// Write: one PUT at close, with ifVersion from the open.
	if err := c.echo(fs+"/a.txt", "new\n"); err != nil {
		t.Fatal(err)
	}
	if b := e.f.body("PUT " + api + "/projects/P/sandboxes/S1/agent/files/content"); !slices.Equal(b, []string{"new\n"}) {
		t.Errorf("PUT bodies = %q", b)
	}
	if !slices.ContainsFunc(e.f.reqs, func(r string) bool { return strings.Contains(r, "content?ifVersion=1&path=~%2Fa.txt") }) {
		t.Errorf("no PUT with ifVersion: %v", e.f.reqs)
	}
	// Create, mkdir, rm (here, and only here).
	dir, _ := c.walk(fs)
	if r := c.rpc(&p9.Fcall{Type: p9.Tcreate, Fid: dir, Name: "b.txt", Perm: 0o644, Mode: p9.OWRITE}); r.Type == p9.Rerror {
		t.Fatal(r.Ename)
	}
	if err := c.write(dir, 0, "bee\n"); err != nil {
		t.Fatal(err)
	}
	c.clunk(dir)
	e.f.mu.Lock()
	got := string(e.f.files["b.txt"].data)
	e.f.mu.Unlock()
	if got != "bee\n" {
		t.Errorf("created b.txt = %q", got)
	}
	dir, _ = c.walk(fs)
	if r := c.rpc(&p9.Fcall{Type: p9.Tcreate, Fid: dir, Name: "d", Perm: p9.DMDIR | 0o755, Mode: p9.OREAD}); r.Type == p9.Rerror {
		t.Fatal(r.Ename)
	}
	c.clunk(dir)
	fid, _ := c.walk(fs + "/b.txt")
	if r := c.rpc(&p9.Fcall{Type: p9.Tremove, Fid: fid}); r.Type == p9.Rerror {
		t.Fatal(r.Ename)
	}
	if b := e.f.body("POST " + api + "/projects/P/sandboxes/S1/agent/files/remove"); !slices.Equal(b, []string{`{"path":"~/b.txt"}`}) {
		t.Errorf("remove = %q", b)
	}
	if b := e.f.body("POST " + api + "/projects/P/sandboxes/S1/agent/files/mkdir"); len(b) != 1 || !strings.Contains(b[0], `"path":"~/d"`) {
		t.Errorf("mkdir = %q", b)
	}
}

func TestLiveStream(t *testing.T) {
	e := newEnv(t, Options{})
	c := e.c
	e.eventually("sandboxes/", func() bool { return e.tr.Exists(sbs) })
	ev, err := c.open(sbs+"/events", p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	defer c.clunk(ev)
	e.replay()
	if !e.tr.Exists(sbs+"/S1/live") || !e.tr.Exists(sbs+"/S2/live") {
		t.Fatal("the replay made no sandboxes")
	}
	// A change is an update of the fields that changed.
	e.f.sse <- event("3", "S1", "sandbox.updated", "stopping")
	e.eventually("S1 stopping", func() bool { return e.tr.Get(sbs+"/S1/live", "displayState") == "stopping" })
	got := ""
	for !strings.Contains(got, "displayState=stopping") {
		b, err := c.read(ev, 0, 8192)
		if err != nil {
			t.Fatal(err)
		}
		got += string(b)
	}
	if !strings.Contains(got, "update "+sbs+"/S1/live displayState=stopping runtimeState=stopping seq=") {
		t.Errorf("events:\n%s", got)
	}
	// The stream ends: it reconnects with its cursor, both ways.
	e.f.sse <- "close"
	e.eventually("a reconnect", func() bool {
		e.f.mu.Lock()
		defer e.f.mu.Unlock()
		return len(e.f.sseIDs) == 2
	})
	e.f.mu.Lock()
	ids := slices.Clone(e.f.sseIDs)
	e.f.mu.Unlock()
	if ids[0] != "|" || ids[1] != "3|3" {
		t.Errorf("cursors sent: %q", ids)
	}
	// Resumed from its cursor, the stream is live as soon as it's
	// answered, though it sends nothing until something happens (the
	// server sends no position event then).
	e.eventually("live after the reconnect", func() bool {
		return strings.Contains(c.mustCat(sbs+"/sync"), "state=live")
	})
	// A reset replays the current state: what it doesn't send by the end
	// is gone (with a delete event).
	e.f.sse <- "event: reset\ndata: {}\n\n"
	e.f.sse <- event("10", "S1", "sandbox.updated", "running")
	e.f.sse <- event("11", "S3", "sandbox.created", "starting")
	e.f.sse <- mark("11")
	e.eventually("S2 pruned", func() bool { return !e.tr.Exists(sbs + "/S2") })
	if !e.tr.Exists(sbs+"/S3/live") || e.tr.Get(sbs+"/S1/live", "displayState") != "running" {
		t.Error("the reset's replay wasn't taken")
	}
	got = ""
	for !strings.Contains(got, "delete "+sbs+"/S2 ") {
		b, _ := c.read(ev, 0, 8192)
		got += string(b)
	}
	// A deleted event removes one.
	e.f.sse <- event("12", "S3", "sandbox.deleted", "deleted")
	e.eventually("S3 deleted", func() bool { return !e.tr.Exists(sbs + "/S3") })
	if got := c.mustCat(sbs + "/sync"); !strings.Contains(got, "state=live cursor=12") {
		t.Errorf("sync = %q", got)
	}
}

func TestWatchedPolling(t *testing.T) {
	e := newEnv(t, Options{Lazy: 50 * time.Millisecond, Poll: 200 * time.Millisecond})
	e.replay()
	c := e.c
	get := "GET " + api + "/projects/P/sandboxes/S1/agent/execs"
	c.mustCat(sbs + "/S1/execs/E1/status")
	time.Sleep(1500 * time.Millisecond)
	if n := e.f.count(get); n != 1 {
		t.Errorf("unwatched: %d listings, want 1", n)
	}
	ev, err := c.open(sbs+"/S1/events", p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	e.f.mu.Lock()
	e.f.execs["E1"]["status"] = "exited"
	e.f.mu.Unlock()
	got := ""
	for !strings.Contains(got, "status=exited") {
		b, err := c.read(ev, 0, 8192)
		if err != nil {
			t.Fatal(err)
		}
		got += string(b)
	}
	if !strings.Contains(got, "update "+sbs+"/S1/execs/E1 status=exited") {
		t.Errorf("events: %s", got)
	}
	c.clunk(ev)
	n := e.f.count(get)
	time.Sleep(1500 * time.Millisecond)
	if m := e.f.count(get); m > n+1 {
		t.Errorf("polled %d times after the last events closed", m-n)
	}
}

// seq is where the tree's events stand.
func (e *env) seq() string {
	fid, err := e.c.open("events", p9.OREAD)
	if err != nil {
		e.t.Fatal(err)
	}
	defer e.c.clunk(fid)
	b, _ := e.c.read(fid, 0, 8192)
	line := strings.SplitN(string(b), "\n", 2)[0]
	return line[strings.LastIndex(line, "seq="):]
}

func TestEviction(t *testing.T) {
	e := newEnv(t, Options{Evict: 300 * time.Millisecond})
	e.replay()
	c := e.c
	c.mustCat(sbs + "/S1/config/source/url")
	c.mustCat(sbs + "/S2/meta/name")
	c.mustCat(sbs + "/S1/execs/E1/status")
	// Something open below S2 keeps it.
	fid, err := c.open(sbs+"/S2/execs/E2/wait", p9.ORDWR)
	if err != nil {
		t.Fatal(err)
	}
	before := e.seq()
	e.eventually("S1 evicted", func() bool { return !e.tr.Has(sbs+"/S1", "displayName") })
	if after := e.seq(); after != before {
		t.Errorf("eviction sent events: %s, then %s", before, after)
	}
	if e.tr.Exists(sbs+"/S1/config/source") || len(e.tr.Children(sbs+"/S1/execs")) != 0 {
		t.Error("S1's data, or its execs, outlived eviction")
	}
	if e.tr.Get(sbs+"/S1/live", "displayState") != "running" {
		t.Error("eviction took what the live stream feeds")
	}
	if !e.tr.Has(sbs+"/S2", "displayName") {
		t.Error("evicted S2, which has a file open")
	}
	c.clunk(fid)
	// Read again, it is fetched again.
	n := e.f.count("GET " + api + "/projects/P/sandboxes/S1")
	if got := c.mustCat(sbs + "/S1/config/source/url"); got != "https://x/S1\n" {
		t.Errorf("after eviction, url = %q", got)
	}
	if e.f.count("GET "+api+"/projects/P/sandboxes/S1") == n {
		t.Error("not fetched again after eviction")
	}
}

func TestAttach(t *testing.T) {
	e := newEnv(t, Options{ScreenPoll: 50 * time.Millisecond})
	e.replay()
	c := e.c
	ex := sbs + "/S1/execs/E1"
	// Opened to read only: output, and nothing sent but Ready and resizes.
	fid, err := c.open(ex+"/attach", p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := c.read(fid, 0, 8192); err != nil || string(b) != "DUMP" {
		t.Fatalf("first read = %q, %v", b, err)
	}
	if err := c.write(fid, 0, "ls\n"); err == nil {
		t.Error("wrote input on a read-only attach")
	}
	if err := c.echo(ex+"/ctl", "resize 120 40\n"); err != nil {
		t.Fatal(err)
	}
	e.f.attachLive <- frame(2, "err")
	e.f.attachLive <- frame(1, "out")
	got := ""
	for got != "errout" {
		b, err := c.read(fid, 0, 8192)
		if err != nil {
			t.Fatal(err)
		}
		got += string(b)
	}
	e.eventually("the screen read while attached", func() bool { return e.tr.Get(ex+"/screen", "cols") == "100" })
	e.f.attachLive <- frame(6, "{}")
	if b, err := c.read(fid, 0, 8192); err != nil || len(b) != 0 {
		t.Errorf("after exit: %q, %v", b, err)
	}
	c.clunk(fid)
	fr := e.f.sentFrames()
	if len(fr) != 2 || fr[0][0] != 8 || fr[1][0] != 3 || string(fr[1][1:]) != `{"cols":120,"rows":40}` {
		t.Errorf("frames sent: %q", fr)
	}
	if err := c.echo(ex+"/ctl", "resize 120 40\n"); err == nil {
		t.Error("resize with no attach open worked")
	}
	// Opened read-write, a write is an input frame on the same attach.
	fid, err = c.open(ex+"/attach", p9.ORDWR)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := c.read(fid, 0, 8192); string(b) != "DUMP" {
		t.Errorf("dump = %q", b)
	}
	if err := c.write(fid, 0, "ls\n"); err != nil {
		t.Fatal(err)
	}
	e.eventually("the input frame", func() bool {
		fr := e.f.sentFrames()
		return len(fr) == 4 && fr[3][0] == 0 && string(fr[3][1:]) == "ls\n"
	})
	c.clunk(fid)
}

func TestFilesOfOperations(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	c := e.c
	ex := sbs + "/S1/execs/E1"
	// A log: { data } elements, decoded and concatenated.
	if got := c.mustCat(ex + "/logs"); got != "hello\n" {
		t.Errorf("logs = %q", got)
	}
	// A write-only file: each write one request.
	if err := c.echo(ex+"/input", "hi"); err == nil {
		// The fake has no input endpoint: the refusal is the write's.
		t.Error("input to the fake worked")
	}
	if b := e.f.body("POST " + api + "/projects/P/sandboxes/S1/agent/execs/E1/input"); !slices.Equal(b, []string{`{"input":[{"text":"hi"}]}`}) {
		t.Errorf("input body = %q", b)
	}
	// A query file: arguments written, then the answer read, on one open.
	fid, err := c.open(ex+"/wait", p9.ORDWR)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.write(fid, 0, "timeoutSeconds=5 until.exit=true\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(fid, 0, 8192); err == nil {
		t.Error("the fake has no wait; the read should fail")
	}
	c.clunk(fid)
	if b := e.f.body("POST " + api + "/projects/P/sandboxes/S1/agent/execs/E1/wait"); !slices.Equal(b, []string{`{"timeoutSeconds":5,"until":{"exit":true}}`}) {
		t.Errorf("wait body = %q", b)
	}
}

func TestSpecFallback(t *testing.T) {
	e := newEnv(t, Options{}, func(f *fake) { f.noSpec = true })
	e.replay()
	if got := e.c.mustCat("servers/s/sync"); !strings.Contains(got, "spec=built-in") || !strings.Contains(got, "no document") {
		t.Errorf("sync = %q", got)
	}
	if got := e.c.mustCat(sbs + "/S1/meta/name"); got != "First\n" {
		t.Errorf("meta/name = %q", got)
	}
}

func TestSourceFiles(t *testing.T) {
	e := newEnv(t, Options{Lazy: time.Hour})
	e.replay()
	c := e.c
	src := sbs + "/S1/sources"
	names, err := c.ls(src)
	if err != nil || !slices.Contains(names, "lib") || !slices.Contains(names, "primary") {
		t.Fatalf("sources/ = %v, %v", names, err)
	}
	// Where each source is in the box: destination.directory, else the
	// key it's under in sourceCodeReferences.
	for _, x := range [][3]string{{"primary", "/src", "true"}, {"lib", "/opt/lib", "false"}} {
		if got := c.mustCat(src + "/" + x[0] + "/directory"); got != x[1]+"\n" {
			t.Errorf("%s/directory = %q", x[0], got)
		}
		if got := c.mustCat(src + "/" + x[0] + "/primary"); got != x[2]+"\n" {
			t.Errorf("%s/primary = %q", x[0], got)
		}
	}
	// A source's files are rooted at its directory, by absolute path.
	names, err = c.ls(src + "/primary/files")
	if err != nil || !slices.Equal(names, []string{"main.c"}) {
		t.Fatalf("sources/primary/files/ = %v, %v", names, err)
	}
	if got := c.mustCat(src + "/primary/files/main.c"); got != "int main;\n" {
		t.Errorf("main.c = %q", got)
	}
	e.f.mu.Lock()
	reqs := slices.Clone(e.f.reqs)
	e.f.mu.Unlock()
	if !slices.ContainsFunc(reqs, func(r string) bool { return strings.Contains(r, "files/list?path=%2Fsrc") }) ||
		!slices.ContainsFunc(reqs, func(r string) bool { return strings.Contains(r, "files/content?") && strings.Contains(r, "path=%2Fsrc%2Fmain.c") }) {
		t.Errorf("no absolute paths in %v", reqs)
	}
	// The sandbox's own files/ is still the home.
	if names, _ := c.ls(sbs + "/S1/files"); !slices.Equal(names, []string{"a.txt", "src"}) {
		t.Errorf("files/ = %v", names)
	}
}
