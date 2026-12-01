package specfs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

func errorf(format string, a ...any) error { return fmt.Errorf(format, a...) }

// housekeep polls what is watched and evicts what nobody uses, every
// second, until ctx ends.
func (rt *Runtime) housekeep(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			rt.sweep(ctx, time.Now())
		}
	}
}

// sweep is one round of polling and eviction.
//
// Watched: a unit fetched before, with an events file open on it or above
// it, is fetched again every poll (its operation's, else Poll); with poll
// "always", whether watched or not. Not a unit whose operation has an
// effect, nor an entry a listing fills (the listing's poll refreshes it).
//
// Evicted: a unit nobody has read, walked into or watched for Evict, with
// no file open on it or below it, loses what was fetched, without events:
// the data is no longer known, not deleted. Never what a live stream feeds,
// nor the servers and projects.
func (rt *Runtime) sweep(ctx context.Context, now time.Time) {
	rt.mu.Lock()
	for _, m := range rt.mirrors {
		m.prune(now)
	}
	us := make([]*unit, 0, len(rt.units))
	for _, u := range rt.units {
		us = append(us, u)
	}
	opens := make([]string, 0, len(rt.opens))
	for p := range rt.opens {
		opens = append(opens, p)
	}
	rt.mu.Unlock()
	held := func(p string) bool {
		for _, o := range opens {
			if o == p || strings.HasPrefix(o, p+"/") {
				return true
			}
		}
		return false
	}
	// Shallow first, so an evicted parent takes its children's data with
	// it and they are then forgotten too.
	slices.SortFunc(us, func(a, b *unit) int { return strings.Count(a.path, "/") - strings.Count(b.path, "/") })
	for _, u := range us {
		u.mu.Lock()
		fetched, accessed, busy, polling, via := u.fetched, u.accessed, u.busy != nil, u.polling, u.via
		u.mu.Unlock()
		l := rt.parse(u.path)
		if l.tn == nil || len(l.rest) > 0 {
			rt.forgetUnit(u.path)
			continue
		}
		if len(l.segs) <= 4 {
			// servers/S/projects and servers/S/projects/P: always loaded.
			continue
		}
		watched := rt.t.Watched(u.path)
		idle := now.Sub(accessed) > rt.o.Evict && !watched && !held(u.path)
		if fetched.IsZero() {
			if idle && !busy {
				rt.forgetUnit(u.path)
			}
			continue
		}
		r := rt.fetchRoute(l)
		byList := l.tn.get == nil || l.tn.parent != nil && l.tn.parent.list != nil && r != nil && via == l.tn.parent.list.Op.ID
		if byList && l.tn.seg == "" && l.tn.parent != nil && l.tn.parent.list != nil {
			if pu := rt.peekUnit(l.up().path); pu != nil {
				// The listing above keeps this entry; it is polled and
				// evicted with it.
				continue
			}
		}
		d, always := pollSpec(r)
		if d <= 0 {
			d = rt.o.Poll
		}
		if (watched || always) && now.Sub(fetched) >= d && !busy && !polling && !effect(r, "wakes", "relaunches") {
			u.mu.Lock()
			u.polling = true
			u.mu.Unlock()
			go func() {
				ctx, cancel := context.WithTimeout(ctx, rt.o.Timeout)
				_ = rt.ensure(ctx, u, 0)
				cancel()
				u.mu.Lock()
				u.polling = false
				u.mu.Unlock()
			}()
			continue
		}
		if idle && !busy && !polling {
			rt.evict(l)
		}
	}
}

// evict drops what a unit fetched, without events, keeping the node's
// shape (its static directories, and what a live stream feeds), and
// forgets the unit, so that the next read fetches it again.
func (rt *Runtime) evict(l *loc) {
	n := l.tn
	keepStatic := func(t *tnode) func(string, bool) bool {
		return func(name string, dir bool) bool {
			c := t.static[name]
			return dir && c != nil && (c.liveInto != nil || schemaOf(t).Prop(name) == nil)
		}
	}
	switch {
	case n.list != nil && n.liveColl != nil:
		// The stream keeps the entries; the listing's data in them goes,
		// unless an entry is in use itself.
		for _, name := range rt.t.Children(l.path) {
			if n.static[name] != nil {
				continue
			}
			ep := l.path + "/" + name
			if eu := rt.peekUnit(ep); eu != nil {
				eu.mu.Lock()
				recent := time.Since(eu.accessed) < rt.o.Evict
				eu.mu.Unlock()
				if recent || rt.t.Watched(ep) {
					continue
				}
			}
			rt.t.DropChildren(ep, keepStatic(n.item))
			rt.dropMerged(ep, n.item)
			rt.unmat(ep)
			rt.forgetUnit(ep)
		}
	case n.list != nil:
		rt.t.DropChildren(l.path, func(name string, dir bool) bool { return dir && n.static[name] != nil })
		rt.forget(l.path)
	default:
		rt.t.DropChildren(l.path, keepStatic(n))
		rt.dropMerged(l.path, n)
		rt.unmat(l.path)
	}
	rt.forgetUnit(l.path)
}

// dropMerged drops the data in the static directories that a field of the
// node also fills (meta/ under a sandbox), keeping their own static ones.
func (rt *Runtime) dropMerged(path string, n *tnode) {
	for name, c := range n.static {
		if c.liveInto != nil || schemaOf(n).Prop(name) == nil {
			continue
		}
		rt.t.DropChildren(path+"/"+name, func(cn string, dir bool) bool { return dir && c.static[cn] != nil })
	}
}
