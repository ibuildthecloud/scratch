package specfs

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"dbx9p/discobox"
	"dbx9p/spec9p"
)

// liveState is one live stream: an event stream that keeps a collection
// current (x-9p live), such as each project's sandbox-events.
type liveState struct {
	route *spec9p.Route
	node  string // the stream's node: servers/S/projects/P
	coll  string // the collection it keeps: …/sandboxes

	mu     sync.Mutex
	state  string // connecting, live, down
	cursor string
	at     time.Time
	err    string
	ready  chan struct{} // closed when the first replay has ended
	once   sync.Once
}

// startLive runs the live streams of every entry of the collection at
// path (servers/S/projects), and stops those of entries it no longer has.
// These are always loaded: the project list is cheap, and sandboxes are
// what everything watches.
func (rt *Runtime) startLive(s *server, path string, coll *tnode) {
	if coll.item == nil || len(coll.item.live) == 0 {
		return
	}
	entries := map[string]bool{}
	for _, name := range rt.t.Children(path) {
		if coll.static[name] != nil {
			continue
		}
		entries[name] = true
		for _, r := range coll.item.live {
			node := path + "/" + name
			key := node + " " + r.Op.ID
			s.mu.Lock()
			running := s.streams[key] != nil
			if !running {
				ctx, cancel := context.WithCancel(s.ctx)
				s.streams[key] = cancel
				ls := &liveState{route: r, node: node, coll: join(node, r.Annot.Live.Collection), state: "connecting", ready: make(chan struct{})}
				s.lives[key] = ls
				go rt.runLive(ctx, ls)
			}
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	for key, cancel := range s.streams {
		node, _, _ := strings.Cut(key, " ")
		if strings.HasPrefix(node, path+"/") && !entries[node[len(path)+1:]] {
			cancel()
			delete(s.streams, key)
			delete(s.lives, key)
		}
	}
	s.mu.Unlock()
}

func (ls *liveState) set(f func(*liveState)) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	f(ls)
}

// runLive follows one stream, reconnecting with its cursor (backoff 1s to
// 30s). A fresh connection, or a reset, replays the current state and ends
// it with an event that has only an id; entries the replay didn't send are
// gone then, and the collection is listed again if it has been.
func (rt *Runtime) runLive(ctx context.Context, ls *liveState) {
	r := ls.route
	a := r.Annot.Live
	l := rt.parse(ls.node)
	if l.tn == nil {
		return
	}
	cl := rt.parse(ls.coll)
	if cl.tn == nil || cl.tn.item == nil {
		return
	}
	item := cl.tn.item
	into := item
	if a.Into != "" {
		into = item.static[a.Into]
	}
	whole := a.Fields != "partial"
	rt.t.Mkdir(ls.coll)
	backoff := time.Second
	var cursor string
	for ctx.Err() == nil {
		catching := cursor == ""
		seen := map[string]bool{}
		ls.set(func(ls *liveState) { ls.state = "connecting" })
		q := url.Values{}
		if a.Cursor != "" && cursor != "" {
			q.Set(a.Cursor, cursor)
		}
		// Resumed from a cursor, the stream is live once it's answered:
		// it replays only what was missed, and may then say nothing until
		// something happens. A fresh one is live at the end of its replay
		// (below), so what it didn't send can be removed first.
		opened := func() {
			if !catching {
				ls.set(func(ls *liveState) { ls.state = "live" })
			}
		}
		err := rt.c.StreamOpen(ctx, l.apiPath(r), q, cursor, opened, func(ev discobox.SSE) {
			backoff = time.Second
			kind := a.Kinds[ev.Event]
			if ev.Event == "" && ev.Data == "" {
				// Where the stream stands; after a replay, its end.
				if ev.ID != "" {
					cursor = ev.ID
				}
				ls.set(func(ls *liveState) { ls.cursor, ls.state = cursor, "live" })
				if catching {
					catching = false
					for _, name := range rt.t.Children(ls.coll) {
						if !seen[name] && cl.tn.static[name] == nil {
							rt.t.Remove(ls.coll + "/" + name)
							rt.forget(ls.coll + "/" + name)
						}
					}
					ls.once.Do(func() { close(ls.ready) })
					if u := rt.peekUnit(ls.coll); u != nil {
						u.mu.Lock()
						listed := !u.fetched.IsZero()
						u.mu.Unlock()
						if listed {
							go func() {
								ctx, cancel := context.WithTimeout(ctx, rt.o.Timeout)
								defer cancel()
								_ = rt.ensure(ctx, u, 0)
							}()
						}
					}
				}
				return
			}
			if kind == "reset" {
				catching, seen = true, map[string]bool{}
				return
			}
			if ev.ID != "" {
				cursor = ev.ID
				ls.set(func(ls *liveState) { ls.cursor = cursor })
			}
			v, err := decode([]byte(ev.Data))
			if err != nil {
				return
			}
			m, _ := v.(map[string]any)
			key := scalar(m[a.Key])
			if key == "" {
				return
			}
			name := escape(key)
			ep := ls.coll + "/" + name
			if kind == "delete" {
				rt.t.Remove(ep)
				rt.forget(ep)
				return
			}
			seen[name] = true
			rt.applyNode(join(ep, a.Into), into, v, r.Layout, whole, false)
			ls.set(func(ls *liveState) { ls.at = time.Now() })
		})
		if ctx.Err() != nil {
			return
		}
		msg := "event stream ended"
		if err != nil {
			msg = err.Error()
		}
		ls.set(func(ls *liveState) { ls.state, ls.err = "down", msg })
		rt.t.Event("error", ls.node, map[string]string{"msg": r.Op.ID + ": " + msg})
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// livesFor are the live streams that feed l: its own, its collection's,
// its entry's data.
func (rt *Runtime) livesFor(l *loc) []*liveState {
	if l.srv == nil {
		return nil
	}
	var out []*liveState
	l.srv.mu.Lock()
	defer l.srv.mu.Unlock()
	for _, ls := range l.srv.lives {
		if l.path == ls.node || l.path == ls.coll || strings.HasPrefix(l.path, ls.coll+"/") {
			out = append(out, ls)
		}
	}
	return out
}

// waitLive waits, a few seconds at most, for the streams feeding l to
// finish their first replay, so that a fresh dbx9p's first ls isn't empty.
func (rt *Runtime) waitLive(ctx context.Context, l *loc) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, ls := range rt.livesFor(l) {
		select {
		case <-ls.ready:
		case <-ctx.Done():
			return
		}
	}
}

// liveUp says whether a live stream that feeds l is up, so what it filled
// is current.
func (rt *Runtime) liveUp(l *loc) bool {
	for _, ls := range rt.livesFor(l) {
		ls.mu.Lock()
		up := ls.state == "live"
		ls.mu.Unlock()
		if up {
			return true
		}
	}
	return false
}
