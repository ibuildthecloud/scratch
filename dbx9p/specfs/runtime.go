package specfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dbx9p/discobox"
	"dbx9p/spec9p"
	"dbx9p/tree"
)

// Options are the runtime's intervals and sources.
type Options struct {
	// Lazy is how long something fetched is reused before a read fetches
	// it again (5s), so that `ls; cat` fetches once.
	Lazy time.Duration
	// Poll is how often a watched node is fetched again (30s), unless its
	// operation says otherwise (x-9p poll).
	Poll time.Duration
	// Evict is how long a fetched subtree nobody uses is kept (5m).
	Evict time.Duration
	// ServerPoll and ProjectPoll are how often the servers and each
	// server's projects are listed (15s, 1m).
	ServerPoll  time.Duration
	ProjectPoll time.Duration
	// ScreenPoll is how often an exec's screen is read while its attach is
	// open (2s): an attach isn't told when another client resizes it.
	ScreenPoll time.Duration
	// PortPoll is how often a forwarded sandbox's ports are read (5s)
	// while it runs.
	PortPoll time.Duration
	// Timeout bounds one request that isn't a stream (30s).
	Timeout time.Duration
	// Spec, when set, is the server document every server uses instead of
	// its own.
	Spec string
	// Overlay replaces the built-in x-9p overlay.
	Overlay *spec9p.Overlay
}

func (o *Options) defaults() {
	set := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	set(&o.Lazy, 5*time.Second)
	set(&o.Poll, 30*time.Second)
	set(&o.Evict, 5*time.Minute)
	set(&o.ServerPoll, 15*time.Second)
	set(&o.ProjectPoll, time.Minute)
	set(&o.ScreenPoll, 2*time.Second)
	set(&o.PortPoll, 5*time.Second)
	set(&o.Timeout, 30*time.Second)
	if o.Overlay == nil {
		o.Overlay = spec9p.DefaultOverlay()
	}
}

// Runtime keeps a tree.Tree as the file tree SPEC9P.md describes, for every
// server behind `discobox admin api serve`.
type Runtime struct {
	c   *discobox.Client
	t   *tree.Tree
	o   Options
	ctx context.Context

	servers atomic.Pointer[map[string]*server]
	kick    chan struct{} // list the servers now

	mu       sync.Mutex
	routers  map[[32]byte]*router // by document, so servers on one version share one
	units    map[string]*unit
	mat      map[string]bool // data directories laid out (materialize)
	mirrors  map[string]*mirror
	opens    map[string]int // open files that hold a node, by its path
	attaches map[string]map[*discobox.Attach]bool
	screens  map[string]*screenWatch
	forwards map[string]*portForward // by the path of the sandbox's ports/
	listed   time.Time
	listErr  string
}

// New makes the runtime for t; Run fills it.
func New(c *discobox.Client, t *tree.Tree, o Options) *Runtime {
	o.defaults()
	rt := &Runtime{c: c, t: t, o: o, ctx: context.Background(), kick: make(chan struct{}, 1),
		routers: map[[32]byte]*router{}, units: map[string]*unit{}, mat: map[string]bool{}, mirrors: map[string]*mirror{}, opens: map[string]int{}, attaches: map[string]map[*discobox.Attach]bool{},
		screens: map[string]*screenWatch{}, forwards: map[string]*portForward{}}
	rt.servers.Store(&map[string]*server{})
	t.SetHook(rt)
	return rt
}

// server is one server api serve lists.
type server struct {
	name    string
	base    string // /v1/servers/NAME/api
	addr    string
	id      string
	primary bool
	ctx     context.Context
	cancel  context.CancelFunc
	r       atomic.Pointer[router]

	mu      sync.Mutex
	spec    string // where the document came from: fetched, built in, FILE
	specErr string
	routes  int
	lives   map[string]*liveState // by the path of the stream's node
	streams map[string]context.CancelFunc
}

func (rt *Runtime) server(name string) *server { return (*rt.servers.Load())[name] }

// Run fills the tree until ctx ends: the servers every ServerPoll, each
// server's projects every ProjectPoll with their live streams, and the
// polling and eviction of what has been fetched.
func (rt *Runtime) Run(ctx context.Context) {
	rt.ctx = ctx
	go rt.housekeep(ctx)
	t := time.NewTicker(rt.o.ServerPoll)
	defer t.Stop()
	for {
		rt.listServers(ctx)
		select {
		case <-ctx.Done():
			for _, s := range *rt.servers.Load() {
				s.cancel()
			}
			return
		case <-t.C:
		case <-rt.kick:
		}
	}
}

func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (rt *Runtime) listServers(ctx context.Context) {
	var list struct {
		Servers []struct {
			Name       string `json:"name"`
			Address    string `json:"address"`
			ID         string `json:"id"`
			Primary    bool   `json:"primary"`
			Registered bool   `json:"registered"`
		} `json:"servers"`
	}
	cctx, cancel := context.WithTimeout(ctx, rt.o.Timeout)
	err := rt.c.Get(cctx, "/v1/servers", &list)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			rt.mu.Lock()
			rt.listErr = err.Error()
			rt.mu.Unlock()
			rt.t.Event("error", "servers", map[string]string{"msg": err.Error()})
		}
		return
	}
	rt.mu.Lock()
	rt.listed, rt.listErr = time.Now(), ""
	rt.mu.Unlock()
	rt.t.Mkdir("servers")
	old := *rt.servers.Load()
	next := map[string]*server{}
	for _, sv := range list.Servers {
		p := "servers/" + escape(sv.Name)
		rt.t.Update(p, map[string]string{"address": sv.Address, "id": sv.ID,
			"primary": strconv.FormatBool(sv.Primary), "registered": strconv.FormatBool(sv.Registered)})
		s := old[sv.Name]
		if s != nil && (s.addr != sv.Address || s.id != sv.ID) {
			// Its connection changed: it may be another version now.
			s.cancel()
			rt.forget("servers/" + escape(sv.Name) + "/")
			s = nil
		}
		if s == nil {
			sctx, cancel := context.WithCancel(ctx)
			s = &server{name: sv.Name, base: "/v1/servers/" + url.PathEscape(sv.Name) + "/api", addr: sv.Address, id: sv.ID,
				ctx: sctx, cancel: cancel, lives: map[string]*liveState{}, streams: map[string]context.CancelFunc{}}
			go rt.runServer(s)
		}
		s.mu.Lock()
		s.primary = sv.Primary
		s.mu.Unlock()
		next[sv.Name] = s
	}
	rt.servers.Store(&next)
	for name, s := range old {
		if next[name] == nil {
			s.cancel()
			rt.forget("servers/" + escape(name) + "/")
			rt.t.Remove("servers/" + escape(name))
		}
	}
}

// runServer loads the server's document, then keeps its projects listed
// and each project's live streams running.
func (rt *Runtime) runServer(s *server) {
	p := "servers/" + escape(s.name)
	backoff := time.Second
	for s.ctx.Err() == nil {
		err := rt.loadSpec(s)
		if err == nil {
			break
		}
		s.mu.Lock()
		s.specErr = err.Error()
		s.mu.Unlock()
		rt.t.Event("error", p, map[string]string{"msg": "spec: " + err.Error()})
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
	r := s.r.Load()
	if r == nil {
		return
	}
	projects := r.root.static["projects"]
	if projects == nil || projects.list == nil {
		return
	}
	t := time.NewTicker(rt.o.ProjectPoll)
	defer t.Stop()
	for {
		u := rt.unit(p + "/projects")
		ctx, cancel := context.WithTimeout(s.ctx, rt.o.Timeout)
		err := rt.ensure(ctx, u, 0)
		cancel()
		if err == nil {
			rt.startLive(s, p+"/projects", projects)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// loadSpec gets the server's document: -spec's, else the server's own
// (GET …/api/openapi.yaml), else the built-in copy. Servers whose documents
// are the same share their routes.
func (rt *Runtime) loadSpec(s *server) error {
	var b []byte
	var src, why string
	switch {
	case rt.o.Spec != "":
		var err error
		if b, err = os.ReadFile(rt.o.Spec); err != nil {
			return err
		}
		src = rt.o.Spec
	default:
		ctx, cancel := context.WithTimeout(s.ctx, rt.o.Timeout)
		var err error
		b, _, err = rt.c.Bytes(ctx, discobox.Request{Method: http.MethodGet, Path: s.base + "/openapi.yaml"})
		cancel()
		src = "fetched"
		if err != nil {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			why, b, src = err.Error(), nil, "built-in"
		}
	}
	r, err := rt.routerFor(b)
	if err != nil && src == "fetched" {
		why, src = err.Error(), "built-in"
		r, err = rt.routerFor(nil)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.spec, s.specErr, s.routes = src, why, len(r.routes)
	s.mu.Unlock()
	s.r.Store(r)
	if why != "" {
		log.Printf("%s: using the built-in document: %s", s.name, why)
	}
	return nil
}

// routerFor classifies a server document (nil: the built-in copy) and
// indexes its routes, once per distinct document.
func (rt *Runtime) routerFor(b []byte) (*router, error) {
	key := sha256.Sum256(b)
	rt.mu.Lock()
	r := rt.routers[key]
	rt.mu.Unlock()
	if r != nil {
		return r, nil
	}
	var doc *spec9p.Doc
	var err error
	if b == nil {
		doc, err = spec9p.EmbeddedServer()
	} else if doc, err = spec9p.LoadBytes("server.yaml", b); err == nil {
		err = doc.Index()
	}
	if err != nil {
		return nil, err
	}
	routes, err := spec9p.New(doc, rt.o.Overlay).Classify()
	if err != nil {
		return nil, err
	}
	r = newRouter(routes)
	// The routes hold what they need, resolved; the document's own maps
	// aren't needed again.
	doc.Root = nil
	for _, op := range doc.Ops {
		op.Raw = nil
	}
	rt.mu.Lock()
	rt.routers[key] = r
	rt.mu.Unlock()
	return r, nil
}

// loc is a path of the tree, parsed.
type loc struct {
	path   string
	segs   []string
	srv    *server // nil above a server
	r      *router
	tn     *tnode
	params map[string]string
	rest   []string // names inside tn's data
}

// base is the path of l's template node: the path without rest.
func (l *loc) base() string {
	return strings.Join(l.segs[:len(l.segs)-len(l.rest)], "/")
}

// parse finds where path is. It takes no lock of the tree.
func (rt *Runtime) parse(path string) *loc {
	path = strings.Trim(path, "/")
	l := &loc{path: path}
	if path != "" {
		l.segs = strings.Split(path, "/")
	}
	if len(l.segs) < 2 || l.segs[0] != "servers" {
		return l
	}
	l.srv = rt.server(unescape(l.segs[1]))
	if l.srv == nil {
		return l
	}
	if l.r = l.srv.r.Load(); l.r == nil {
		return l
	}
	n, params, rest := l.r.match(l.segs[2:])
	l.tn, l.params, l.rest = n, params, rest
	return l
}

// up is the location of l's template parent; nil at the top, or inside
// a node's data.
func (l *loc) up() *loc {
	if l.tn == nil || l.tn.parent == nil || len(l.rest) > 0 {
		return nil
	}
	segs := l.segs[:len(l.segs)-1]
	p := &loc{path: strings.Join(segs, "/"), segs: segs, srv: l.srv, r: l.r, tn: l.tn.parent, params: map[string]string{}}
	for k, v := range l.params {
		if k != l.tn.param {
			p.params[k] = v
		}
	}
	return p
}

// owner is the node whose fetch fills l: l itself when it has a source of
// its own, else (a directory of data, or one such as meta/ that a field of
// its parent fills) the node above it that has.
func (l *loc) owner() *loc {
	o := &loc{path: l.base(), segs: l.segs[:len(l.segs)-len(l.rest)], srv: l.srv, r: l.r, tn: l.tn, params: l.params}
	for o != nil && o.tn != nil {
		n := o.tn
		if n.liveInto != nil || n.get != nil || n.list != nil || n.seg == "" && n.parent != nil && n.parent.list != nil {
			return o
		}
		if n.seg == "" || n.parent == nil || schemaOf(n.parent).Prop(n.seg) == nil {
			return nil
		}
		o = o.up()
	}
	return nil
}

// apiPath is an operation's request path, with l's parameters.
func (l *loc) apiPath(rt *spec9p.Route) string {
	segs := spec9p.Segments(rt.Op.Path)
	for i, s := range segs {
		if spec9p.IsParam(s) {
			segs[i] = url.PathEscape(l.params[strings.Trim(s, "{}")])
		}
	}
	return l.srv.base + "/" + strings.Join(segs, "/")
}

// --- the tree's hook

// Lookup fills dir before a walk to name, if name isn't there: it fetches
// what has the name (a listing, an item), unless that would call an
// operation with an effect.
func (rt *Runtime) Lookup(ctx context.Context, dir, name string) {
	l := rt.parse(dir)
	rt.touch(l.path)
	if l.tn == nil {
		return
	}
	rt.shape(l)
	if rt.t.Has(dir, name) {
		return
	}
	for _, x := range rt.Extras(dir) {
		if x.Name == name {
			return
		}
	}
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	n := l.tn
	switch {
	case len(l.rest) == 0 && n.from != "":
		rt.fillFrom(ctx, l)
	case len(l.rest) == 0 && n.isCollection():
		if n.liveColl != nil {
			rt.waitLive(ctx, l)
			return
		}
		if n.list != nil && !effect(n.list, "wakes") {
			_ = rt.ensure(ctx, rt.unit(l.path), rt.maxAge(n.list))
			if rt.t.Has(dir, name) {
				return
			}
		}
		// Walk-only, or not listed yet: fetch the item itself.
		if g := n.item.get; g != nil && !effect(g, "wakes") {
			u := rt.unit(join(l.path, name))
			if err := rt.ensure(ctx, u, rt.o.Lazy); err != nil {
				rt.forgetUnit(u.path)
			}
		}
	default:
		o := l.owner()
		if o == nil || o.tn.liveInto != nil || rt.wakes(o) {
			return
		}
		_ = rt.ensureOwner(ctx, o, rt.unit(o.path))
		if len(l.rest) > 0 {
			_ = rt.materialize(ctx, l)
		}
	}
}

// List fills dir before it is read: its listing, or its item's fields, if
// what the tree holds is older than Lazy.
func (rt *Runtime) List(ctx context.Context, dir string) error {
	l := rt.parse(dir)
	rt.touch(l.path)
	if l.tn == nil {
		return nil
	}
	rt.shape(l)
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	n := l.tn
	switch {
	case len(l.rest) == 0 && n.from != "":
		return rt.fillFrom(ctx, l)
	case len(l.rest) == 0 && n.isCollection():
		if n.liveColl != nil {
			// The stream says which entries there are.
			rt.waitLive(ctx, l)
			return nil
		}
		if n.list == nil || effect(n.list, "wakes") {
			return nil
		}
		return rt.softErr(rt.unit(l.path), rt.ensure(ctx, rt.unit(l.path), rt.maxAge(n.list)))
	}
	o := l.owner()
	if o == nil || o.tn.liveInto != nil {
		return nil
	}
	if rt.wakes(o) {
		rt.preshape(o)
		return nil
	}
	u := rt.unit(o.path)
	if err := rt.softErr(u, rt.ensureOwner(ctx, o, u)); err != nil {
		return err
	}
	if len(l.rest) > 0 {
		return rt.materialize(ctx, l)
	}
	return nil
}

// OpenField fills a field's node, if it is older than Lazy, before the
// field is read; a node whose GET would wake a sandbox is fetched only if
// the sandbox is running.
func (rt *Runtime) OpenField(ctx context.Context, dir, name string) error {
	l := rt.parse(dir)
	rt.touch(l.path)
	if l.tn == nil {
		return nil
	}
	o := l.owner()
	if o == nil || o.tn.liveInto != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(rt.ctx, rt.o.Timeout)
	defer cancel()
	if rt.wakes(o) {
		if err := rt.guard(ctx, o, rt.fetchRoute(o)); err != nil {
			return err
		}
	}
	u := rt.unit(o.path)
	if err := rt.softErr(u, rt.ensureOwner(ctx, o, u)); err != nil {
		return err
	}
	if len(l.rest) > 0 {
		return rt.materialize(ctx, l)
	}
	return nil
}

// softErr is a fetch's error as a read sees it: what was fetched before is
// served, with the error in sync and an event; only a node never fetched
// fails the read.
func (rt *Runtime) softErr(u *unit, err error) error {
	if err == nil {
		return nil
	}
	u.mu.Lock()
	had := !u.fetched.IsZero()
	u.mu.Unlock()
	if had {
		return nil
	}
	return err
}

// Writable says whether dir's field takes writes: a field of its PATCH, or
// a flag that is a field.
func (rt *Runtime) Writable(dir, name string) bool {
	l := rt.parse(dir)
	if l.tn == nil || len(l.rest) > 0 {
		return false
	}
	if f := l.tn.flags[name]; f != nil && f.put != nil {
		return true
	}
	if p := l.tn.patch; p != nil {
		return p.Op.Body.SchemaOrNil().Prop(strings.TrimSuffix(name, "_")) != nil && !l.tn.writeOnly[name]
	}
	return false
}

// wakes says whether fetching o would call an operation that starts a
// stopped sandbox.
func (rt *Runtime) wakes(o *loc) bool { return effect(rt.fetchRoute(o), "wakes") }

// fetchRoute is the operation that fills o.
func (rt *Runtime) fetchRoute(o *loc) *spec9p.Route {
	n := o.tn
	switch {
	case n.get != nil:
		return n.get
	case n.list != nil:
		return n.list
	case n.seg == "" && n.parent != nil:
		return n.parent.list
	}
	return nil
}

// maxAge is how long what rt fetched is reused: Lazy, or for a slow
// operation its poll interval (a 5 MB listing isn't fetched again for an
// ls five seconds later).
func (rt *Runtime) maxAge(r *spec9p.Route) time.Duration {
	if effect(r, "slow") {
		return max(rt.o.Lazy, rt.pollOf(r))
	}
	return rt.o.Lazy
}

func (rt *Runtime) maxAgeAt(o *loc) time.Duration {
	if o.tn.get == nil && o.tn.seg == "" && o.tn.parent != nil && o.tn.parent.list != nil {
		return rt.maxAge(o.tn.parent.list)
	}
	return rt.maxAge(rt.fetchRoute(o))
}

// pollOf is a route's poll interval: its annotation's, else Poll.
func (rt *Runtime) pollOf(r *spec9p.Route) time.Duration {
	d, _ := pollSpec(r)
	if d <= 0 {
		return rt.o.Poll
	}
	return d
}

// pollSpec reads x-9p poll: "2m", or "always 2m".
func pollSpec(r *spec9p.Route) (time.Duration, bool) {
	if r == nil || r.Annot == nil || r.Annot.Poll == "" {
		return 0, false
	}
	s, always := strings.CutPrefix(r.Annot.Poll, "always ")
	d, _ := time.ParseDuration(strings.TrimSpace(s))
	return d, always
}

// shape makes l's static subdirectories, which are there whether or not
// anything has been fetched: execs/ and meta/ under a sandbox.
func (rt *Runtime) shape(l *loc) {
	if len(l.rest) > 0 || l.tn == nil {
		return
	}
	for name, c := range l.tn.static {
		if c.mirror != nil || c.liveInto != nil {
			continue
		}
		if !rt.t.Has(l.path, name) {
			rt.t.Mkdir(join(l.path, name))
		}
	}
}

// --- units: what has been fetched

// unit is one node with a source: a listing, an item, a singleton.
type unit struct {
	path string

	mu       sync.Mutex
	fetched  time.Time // last fetched, or filled by a listing
	via      string    // the operation that last filled it
	err      string
	errAt    time.Time
	raw      []byte // its value as last fetched (an item, a listing)
	busy     chan struct{}
	accessed time.Time
	polling  bool
}

// unit is the unit at path, made if new.
func (rt *Runtime) unit(path string) *unit {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	u := rt.units[path]
	if u == nil {
		u = &unit{path: path, accessed: time.Now()}
		rt.units[path] = u
	}
	return u
}

func (rt *Runtime) peekUnit(path string) *unit {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.units[path]
}

func (rt *Runtime) forgetUnit(path string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	delete(rt.units, path)
}

// forget drops every unit under prefix (which ends in a slash, or is a
// path).
func (rt *Runtime) forget(prefix string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	p := strings.TrimSuffix(prefix, "/")
	for k := range rt.units {
		if k == p || strings.HasPrefix(k, p+"/") {
			delete(rt.units, k)
		}
	}
	rt.unmatLocked(p)
}

// unmat forgets which data directories at or under p were laid out.
func (rt *Runtime) unmat(p string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.unmatLocked(p)
}

func (rt *Runtime) unmatLocked(p string) {
	for k := range rt.mat {
		if k == p || strings.HasPrefix(k, p+"/") {
			delete(rt.mat, k)
		}
	}
}

// touch marks path, and every unit above it, as used now.
func (rt *Runtime) touch(path string) {
	now := time.Now()
	rt.mu.Lock()
	var us []*unit
	for p := path; ; {
		if u := rt.units[p]; u != nil {
			us = append(us, u)
		}
		i := strings.LastIndex(p, "/")
		if i < 0 {
			break
		}
		p = p[:i]
	}
	rt.mu.Unlock()
	for _, u := range us {
		u.mu.Lock()
		u.accessed = now
		u.mu.Unlock()
	}
}

// hold counts an open file that keeps path from being evicted; the
// returned func lets it go.
func (rt *Runtime) hold(path string) func() {
	rt.mu.Lock()
	rt.opens[path]++
	rt.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			rt.mu.Lock()
			if rt.opens[path]--; rt.opens[path] <= 0 {
				delete(rt.opens, path)
			}
			rt.mu.Unlock()
			rt.touch(path)
		})
	}
}

// ensure fetches u unless it was fetched less than maxAge ago (0: always).
// Concurrent callers share one fetch.
func (rt *Runtime) ensure(ctx context.Context, u *unit, maxAge time.Duration) error {
	u.mu.Lock()
	if maxAge > 0 && !u.fetched.IsZero() && time.Since(u.fetched) < maxAge {
		u.mu.Unlock()
		return nil
	}
	if ch := u.busy; ch != nil {
		u.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.err != "" && u.errAt.After(u.fetched) {
			return fmt.Errorf("%s", u.err)
		}
		return nil
	}
	ch := make(chan struct{})
	u.busy = ch
	u.mu.Unlock()
	err := rt.fetch(ctx, u)
	u.mu.Lock()
	u.busy = nil
	if err != nil {
		u.err, u.errAt = err.Error(), time.Now()
	} else {
		u.err = ""
	}
	u.mu.Unlock()
	close(ch)
	if err != nil && ctx.Err() == nil {
		rt.t.Event("error", u.path, map[string]string{"msg": err.Error()})
	}
	return err
}

// --- sync files

func (rt *Runtime) syncText(l *loc) string {
	var b strings.Builder
	line := func(kv ...string) {
		for i := 0; i+1 < len(kv); i += 2 {
			if kv[i+1] == "" {
				continue
			}
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte(' ')
			}
			b.WriteString(kv[i] + "=" + tree.Quote(kv[i+1]))
		}
		b.WriteByte('\n')
	}
	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	switch {
	case l.path == "" || l.path == "servers":
		rt.mu.Lock()
		at, e := rt.listed, rt.listErr
		rt.mu.Unlock()
		line("source", "GET /v1/servers", "poll", rt.o.ServerPoll.String(), "listed", ts(at), "error", e)
		return b.String()
	case l.srv == nil:
		return ""
	case len(l.segs) == 2:
		l.srv.mu.Lock()
		line("spec", l.srv.spec, "routes", strconv.Itoa(l.srv.routes), "error", l.srv.specErr)
		l.srv.mu.Unlock()
		return b.String()
	}
	if l.tn == nil {
		line("state", "loading")
		return b.String()
	}
	if isPorts(l) {
		rt.mu.Lock()
		fw := rt.forwards[l.path]
		rt.mu.Unlock()
		kv := []string{"source", l.tn.ports.Op.ID + " " + l.tn.ports.Annot.Ports, "forward", "off"}
		if fw != nil {
			kv = append(kv[:2], "forward", "on", "poll", rt.o.PortPoll.String()+" while running", "tunnel", fw.tunnel)
		}
		line(kv...)
		return b.String()
	}
	if l.tn.liveInto != nil || len(l.rest) == 0 && l.tn.liveColl != nil || len(l.tn.live) > 0 {
		for _, ls := range rt.livesFor(l) {
			ls.mu.Lock()
			line("source", ls.route.Op.ID, "state", ls.state, "cursor", ls.cursor, "at", ts(ls.at), "error", ls.err)
			ls.mu.Unlock()
		}
	}
	if o := l.owner(); o != nil && o.tn.liveInto == nil {
		r := rt.fetchRoute(o)
		u := rt.peekUnit(o.path)
		kv := []string{"source", r.Op.ID}
		if u != nil {
			u.mu.Lock()
			kv = append(kv, "via", u.via, "fetched", ts(u.fetched), "error", u.err)
			u.mu.Unlock()
		} else {
			kv = append(kv, "fetched", "never")
		}
		if d, always := pollSpec(r); always {
			kv = append(kv, "poll", "always "+d.String())
		} else {
			kv = append(kv, "poll", rt.pollOf(r).String()+" while watched")
		}
		if effect(r, "wakes") {
			kv = append(kv, "effect", "wakes")
		}
		line(kv...)
	}
	return b.String()
}

// --- small helpers

func trimNL(b []byte) []byte { return bytes.TrimSuffix(b, []byte("\n")) }

func sortedNames(m map[string]bool) []string {
	var s []string
	for k := range m {
		s = append(s, k)
	}
	slices.Sort(s)
	return s
}
