package discobox

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"dbx9p/tree"
)

// Sync keeps the tree in step with the API:
//
//	servers/NAME/                       address id primary status error
//	  projects/PID/                     name default stream
//	    index                           id name title display program, TSV, newest first
//	    sandboxes/SID/                  name title display state desired runtime
//	                                    program blocked app error powerdown tags
//	                                    parent creator at created
//	      execs/EID/                    see execs.go
//
// Sandbox state comes from each project's event stream, which sends a
// sandbox's whole state when any of it changes; the tree turns that into
// events for just the fields that changed. What the stream doesn't carry
// (the title, when it was made) comes from listing the sandboxes now and
// then, and from fetching one the stream says is new. Every directory with
// work behind it has a ctl that takes "refresh".
type Sync struct {
	c *Client
	t *tree.Tree
	// Intervals between polls; the event stream needs none.
	ServerPoll  time.Duration
	ProjectPoll time.Duration
	ListPoll    time.Duration
	ExecPoll    time.Duration // a running sandbox's execs
	SizePoll    time.Duration // an open tty's size

	ctx     context.Context // Run's
	mu      sync.Mutex
	workers map[string]*worker
	sizes   map[string]*sizeWatch
	ttys    map[string]map[*Attach]bool // open attaches, by exec path
}

type worker struct {
	cancel context.CancelFunc
	kick   chan struct{}
}

// NewSync syncs c's servers into t.
func NewSync(c *Client, t *tree.Tree) *Sync {
	return &Sync{c: c, t: t, ServerPoll: 15 * time.Second, ProjectPoll: time.Minute,
		ListPoll: 2 * time.Minute, ExecPoll: 30 * time.Second, SizePoll: 2 * time.Second,
		ctx: context.Background(), workers: map[string]*worker{}, sizes: map[string]*sizeWatch{}}
}

// Run syncs until ctx ends.
func (s *Sync) Run(ctx context.Context) {
	s.ctx = ctx
	kick := make(chan struct{}, 1)
	s.t.SetCtl("", func(ctx context.Context, line string) error {
		if line != "refresh" {
			return fmt.Errorf("unknown ctl %q: refresh", line)
		}
		s.kickUnder("")
		poke(kick)
		return nil
	})
	s.every(ctx, s.ServerPoll, kick, s.refreshServers)
}

func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// every runs fn now, then each interval or kick, until ctx ends.
func (s *Sync) every(ctx context.Context, d time.Duration, kick <-chan struct{}, fn func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		fn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
		}
	}
}

// start runs fn for path unless it already runs.
func (s *Sync) start(ctx context.Context, path string, fn func(ctx context.Context, kick chan struct{})) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workers[path] != nil {
		return
	}
	wctx, cancel := context.WithCancel(ctx)
	w := &worker{cancel: cancel, kick: make(chan struct{}, 1)}
	s.workers[path] = w
	go fn(wctx, w.kick)
}

// prune removes the nodes under dir whose names aren't in keep, and stops
// the work behind them.
func (s *Sync) prune(dir string, keep map[string]bool) {
	for _, name := range s.t.Children(dir) {
		if keep[name] {
			continue
		}
		s.remove(dir + "/" + name)
	}
}

// remove removes the node at p and stops the work behind it.
func (s *Sync) remove(p string) {
	s.mu.Lock()
	for wp, w := range s.workers {
		if wp == p || strings.HasPrefix(wp, p+"/") {
			w.cancel()
			delete(s.workers, wp)
		}
	}
	s.mu.Unlock()
	s.t.Remove(p)
}

func (s *Sync) kickUnder(prefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, w := range s.workers {
		if prefix == "" || p == prefix || strings.HasPrefix(p, prefix+"/") {
			poke(w.kick)
		}
	}
}

func refreshCtl(s *Sync, path string) tree.Ctl {
	return func(ctx context.Context, line string) error {
		if line != "refresh" {
			return fmt.Errorf("unknown ctl %q: refresh", line)
		}
		s.kickUnder(path)
		return nil
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (s *Sync) refreshServers(ctx context.Context) {
	var list struct {
		Servers []struct {
			Name    string `json:"name"`
			Address string `json:"address"`
			ID      string `json:"id"`
			Primary bool   `json:"primary"`
		} `json:"servers"`
	}
	if err := s.c.Get(ctx, "/v1/servers", &list); err != nil {
		if ctx.Err() == nil {
			s.t.Event("error", "servers", map[string]string{"msg": err.Error()})
			log.Printf("servers: %v", err)
		}
		return
	}
	keep := map[string]bool{}
	for _, sv := range list.Servers {
		keep[sv.Name] = true
		p := "servers/" + sv.Name
		s.t.Update(p, map[string]string{"address": sv.Address, "id": sv.ID, "primary": onOff(sv.Primary)})
		s.t.SetCtl(p, refreshCtl(s, p))
		name := sv.Name
		s.start(ctx, p, func(ctx context.Context, kick chan struct{}) {
			s.every(ctx, s.ProjectPoll, kick, func(ctx context.Context) { s.refreshProjects(ctx, name) })
		})
	}
	s.prune("servers", keep)
}

func (s *Sync) api(server string) string { return "/v1/servers/" + url.PathEscape(server) + "/api" }

func (s *Sync) refreshProjects(ctx context.Context, server string) {
	sp := "servers/" + server
	var list struct {
		Projects []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Default bool   `json:"default"`
		} `json:"projects"`
	}
	if err := s.c.Get(ctx, s.api(server)+"/projects", &list); err != nil {
		if ctx.Err() == nil {
			s.t.Update(sp, map[string]string{"status": "error", "error": err.Error()})
		}
		return
	}
	s.t.Update(sp, map[string]string{"status": "ok", "error": ""})
	keep := map[string]bool{}
	for _, pr := range list.Projects {
		keep[pr.ID] = true
		p := sp + "/projects/" + pr.ID
		s.t.Update(p, map[string]string{"name": pr.Name, "default": onOff(pr.Default)})
		s.t.SetCtl(p, refreshCtl(s, p))
		s.t.SetGen(p, "index", func() string { return s.index(p + "/sandboxes") })
		pid := pr.ID
		s.start(ctx, p, func(ctx context.Context, kick chan struct{}) {
			s.runProject(ctx, server, pid, kick)
		})
	}
	s.prune(sp+"/projects", keep)
}

// sandboxEvent is SandboxEventData: a sandbox's whole state.
type sandboxEvent struct {
	ProjectID    string            `json:"projectId"`
	SandboxID    string            `json:"sandboxId"`
	Name         string            `json:"name"`
	At           string            `json:"at"`
	DesiredState string            `json:"desiredState"`
	State        string            `json:"state"`
	RuntimeState string            `json:"runtimeState"`
	DisplayState string            `json:"displayState"`
	ErrorMessage string            `json:"errorMessage"`
	PowerDown    string            `json:"powerDownReason"`
	ParentID     string            `json:"parentSandboxId"`
	CreatedBy    string            `json:"createdBySandboxId"`
	Tags         map[string]string `json:"tags"`
	Program      *struct {
		State string `json:"state"`
		Kind  string `json:"kind"`
		App   string `json:"app"`
	} `json:"program"`
}

// fields are the event's fields. Each event is the whole state, so an
// absent value is "" and clears the field.
func (e *sandboxEvent) fields() map[string]string {
	f := map[string]string{
		"name": e.Name, "at": utc(e.At), "desired": e.DesiredState, "state": e.State,
		"runtime": e.RuntimeState, "display": e.DisplayState, "error": e.ErrorMessage,
		"powerdown": e.PowerDown, "parent": e.ParentID, "creator": e.CreatedBy,
		"program": "", "blocked": "", "app": "", "tags": tagLines(e.Tags),
	}
	if e.Program != nil {
		f["program"], f["blocked"], f["app"] = e.Program.State, e.Program.Kind, e.Program.App
	}
	return f
}

// tagLines are tags as a file: key=value, one per line, sorted.
func tagLines(tags map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		b.WriteString(k + "=" + tags[k] + "\n")
	}
	return b.String()
}

// listedSandbox is the part of a listed Sandbox the stream doesn't carry.
type listedSandbox struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	CreatedAt   string `json:"createdAt"`
	Meta        struct {
		Name string `json:"name"`
	} `json:"meta"`
}

func (l *listedSandbox) fields() map[string]string {
	title := cmp.Or(l.Meta.Name, l.DisplayName)
	return map[string]string{"title": title, "created": utc(l.CreatedAt)}
}

// utc writes a time the way the stream does, so times from both sort as
// text.
func utc(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339)
}

// runProject follows the project's event stream, and lists its sandboxes
// every ListPoll, on a kick, and after the stream reconnects.
func (s *Sync) runProject(ctx context.Context, server, pid string, kick chan struct{}) {
	base := s.api(server) + "/projects/" + url.PathEscape(pid)
	p := "servers/" + server + "/projects/" + pid
	relist := make(chan struct{}, 1)
	go s.stream(ctx, base, p, relist)
	t := time.NewTicker(s.ListPoll)
	defer t.Stop()
	for {
		s.list(ctx, base, p)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
		case <-relist:
		}
	}
}

func (s *Sync) list(ctx context.Context, base, p string) {
	var list struct {
		Sandboxes []listedSandbox `json:"sandboxes"`
	}
	if err := s.c.Get(ctx, base+"/sandboxes", &list); err != nil {
		if ctx.Err() == nil {
			s.t.Event("error", p, map[string]string{"msg": "list sandboxes: " + err.Error()})
		}
		return
	}
	// The stream says which sandboxes exist; a listing only adds what it
	// doesn't carry, to the ones it has made.
	for i := range list.Sandboxes {
		sp := p + "/sandboxes/" + list.Sandboxes[i].ID
		if s.t.Get(sp, "display") != "" {
			s.t.Update(sp, list.Sandboxes[i].fields())
		}
	}
	s.t.Update(p, map[string]string{"listed": time.Now().UTC().Format(time.RFC3339)})
}

// fetch gets one sandbox's listed fields, for a sandbox the stream has just
// made.
func (s *Sync) fetch(ctx context.Context, base, p, sid string) error {
	var sb listedSandbox
	if err := s.c.Get(ctx, base+"/sandboxes/"+url.PathEscape(sid), &sb); err != nil {
		return err
	}
	if s.t.Get(p+"/sandboxes/"+sid, "display") != "" {
		s.t.Update(p+"/sandboxes/"+sid, sb.fields())
	}
	return nil
}

func (s *Sync) sandboxCtl(base, p, sid string) tree.Ctl {
	return func(ctx context.Context, line string) error {
		verb := strings.Fields(line)
		if len(verb) == 0 {
			return nil
		}
		path := base + "/sandboxes/" + url.PathEscape(sid) + "/" + verb[0]
		switch verb[0] {
		case "refresh":
			s.kickUnder(p + "/sandboxes/" + sid + "/execs")
			return s.fetch(ctx, base, p, sid)
		case "start", "stop", "suspend", "restart":
			body := map[string]any{}
			if len(verb) > 1 && verb[1] == "force" {
				body["force"] = true
			}
			return s.c.Post(ctx, path, body)
		case "unarchive", "repair", "reconcile":
			return s.c.Post(ctx, path, nil)
		}
		return fmt.Errorf("unknown ctl %q: start, stop, suspend, restart [force]; unarchive, repair, reconcile; refresh", verb[0])
	}
}

// stream follows the project's events, reconnecting with its cursor. With no
// cursor, or after a reset, the stream sends every sandbox's state and then
// an event with only an ID; sandboxes it didn't send by then are gone.
func (s *Sync) stream(ctx context.Context, base, p string, relist chan struct{}) {
	var cursor string
	backoff := time.Second
	for ctx.Err() == nil {
		catchingUp := cursor == ""
		seen := map[string]bool{}
		s.t.Update(p, map[string]string{"stream": "connecting"})
		err := s.c.Stream(ctx, base+"/events", cursor, func(ev SSE) {
			backoff = time.Second
			switch ev.Event {
			case "reset":
				catchingUp, seen = true, map[string]bool{}
				return
			case "":
				if ev.Data == "" {
					if ev.ID != "" {
						cursor = ev.ID
					}
					if catchingUp {
						catchingUp = false
						s.prune(p+"/sandboxes", seen)
						s.t.Update(p, map[string]string{"stream": "live"})
						poke(relist)
					}
					return
				}
			}
			if ev.ID != "" {
				cursor = ev.ID
			}
			var data sandboxEvent
			if err := json.Unmarshal([]byte(ev.Data), &data); err != nil || data.SandboxID == "" {
				return
			}
			sp := p + "/sandboxes/" + data.SandboxID
			if ev.Event == "sandbox.deleted" {
				s.remove(sp)
				return
			}
			seen[data.SandboxID] = true
			isNew := s.t.Get(sp, "display") == ""
			was := running(s.t.Fields(sp))
			f := data.fields()
			s.t.Update(sp, f)
			if running(f) {
				s.sandboxRunning(ctx, base, p, data.SandboxID, was)
			}
			if isNew {
				s.t.SetCtl(sp, s.sandboxCtl(base, p, data.SandboxID))
				if !catchingUp {
					go func() { _ = s.fetch(ctx, base, p, data.SandboxID) }()
				}
			}
		})
		if ctx.Err() != nil {
			return
		}
		s.t.Update(p, map[string]string{"stream": "down"})
		s.t.Event("error", p, map[string]string{"msg": "event stream: " + err.Error()})
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// index is a project's sandboxes as TSV, newest first: id, name, title,
// display state, program state; the title is the name when it has none.
// Ready for a uitree list's items.
func (s *Sync) index(dir string) string {
	type row struct {
		id, created string
		f           map[string]string
	}
	var rows []row
	for _, id := range s.t.Children(dir) {
		f := s.t.Fields(dir + "/" + id)
		rows = append(rows, row{id, cmp.Or(f["created"], f["at"]), f})
	}
	slices.SortFunc(rows, func(a, b row) int { return cmp.Or(cmp.Compare(b.created, a.created), cmp.Compare(a.id, b.id)) })
	var b strings.Builder
	clean := func(v string) string { return strings.NewReplacer("\t", " ", "\n", " ").Replace(v) }
	for _, r := range rows {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\n", r.id, clean(r.f["name"]), clean(cmp.Or(r.f["title"], r.f["name"])), r.f["display"], r.f["program"])
	}
	return b.String()
}
