// Package tree is an in-memory file tree that says what changed: every
// directory has an events file, and every change to a node under it, made
// through Update or Remove, is a line on it.
//
// A node is a directory whose plain files are its fields, one value each.
// Whoever keeps the tree in sync with somewhere else (an API) only states
// what a node is now; the tree works out which fields changed and sends
// exactly those, so the events are as fine grained as the fields, whatever
// the source sends.
package tree

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type kind uint8

const (
	kDir kind = iota
	kField
	kGen    // a file whose content is computed when it is opened
	kEvents // the directory's event stream
	kCtl    // the directory's control file
	kStream // a byte stream, its own for each open (Opener)
)

// Ctl handles one line written to a directory's ctl file. Its error is the
// write's error.
type Ctl func(ctx context.Context, line string) error

// Gen computes a file's content when it is opened.
type Gen func() string

// Stream is one open of a stream file. Read blocks until there are bytes,
// the stream ends (no bytes, no error: end of file) or ctx does (a Tflush);
// Close is the clunk.
type Stream interface {
	Read(ctx context.Context, count uint32) ([]byte, error)
	Close() error
}

// Opener opens a stream file. Its error is the open's.
type Opener func() (Stream, error)

// Node is one file or directory.
type Node struct {
	t        *Tree
	name     string
	parent   *Node
	kind     kind
	children map[string]*Node
	value    string
	gen      Gen
	ctl      Ctl
	open     Opener
	qpath    uint64
	vers     uint32
	mtime    int64 // unix seconds
	gone     bool
}

// Tree is the file tree and its subscribers.
type Tree struct {
	mu    sync.Mutex
	hook  Hook
	root  *Node
	qpath uint64
	seq   uint64
	subs  map[*Sub]struct{}
	// queueMax is how many lines a subscriber may have waiting before it
	// is told it lost some.
	queueMax int
}

// New returns a tree with an empty root.
func New() *Tree {
	t := &Tree{subs: map[*Sub]struct{}{}, queueMax: 4096}
	t.root = t.newNode(nil, "/", kDir)
	return t
}

func (t *Tree) newNode(parent *Node, name string, k kind) *Node {
	t.qpath++
	n := &Node{t: t, name: name, parent: parent, kind: k, qpath: t.qpath, mtime: time.Now().Unix()}
	if k == kDir {
		n.children = map[string]*Node{}
		// Its events file is made when it is walked to (eventsOf), with
		// the qid path after the directory's.
		t.qpath++
	}
	if parent != nil {
		parent.children[name] = n
	}
	return n
}

// SetHook has h fill the tree as it is used and serve the files it doesn't
// hold (see Hook). Set it before serving.
func (t *Tree) SetHook(h Hook) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.hook = h
}

// eventsOf is directory n's events file. Every directory has one; it isn't
// kept among its children, as nearly every reader leaves it alone.
func eventsOf(n *Node) *Node {
	return &Node{t: n.t, name: "events", parent: n, kind: kEvents, qpath: n.qpath + 1, mtime: n.mtime}
}

// Path is the node's path from the root, "" for the root.
func (n *Node) Path() string {
	if n.parent == nil {
		return ""
	}
	if p := n.parent.Path(); p != "" {
		return p + "/" + n.name
	}
	return n.name
}

func split(path string) []string {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

// reserved names a field may not take: the files every directory has.
func reserved(name string) bool { return name == "events" || name == "ctl" }

// dir finds the directory at path, making the missing ones (and sending a
// new event for each) when make is set.
func (t *Tree) dir(path string, make bool) *Node {
	n := t.root
	for _, name := range split(path) {
		c := n.children[name]
		if c == nil {
			if !make {
				return nil
			}
			c = t.newNode(n, name, kDir)
			n.vers++
			t.emit("new", c.Path(), nil)
		} else if c.kind != kDir {
			return nil
		}
		n = c
	}
	return n
}

// Update states what the node at path is now: fields maps each field's name
// to its value, and a field missing from it is left alone. The node, and the
// directories above it, are made if they are missing. One event says what
// changed: "new PATH k=v…" for a new node with all its fields, otherwise
// "update PATH k=v…" with only the fields whose value is different. An empty
// value removes the field.
func (t *Tree) Update(path string, fields map[string]string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.update(path, fields, false)
}

// Replace is Update, but a field not in fields is removed (its event value
// is empty).
func (t *Tree) Replace(path string, fields map[string]string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.update(path, fields, true)
}

func (t *Tree) update(path string, fields map[string]string, replace bool) {
	isNew := t.dir(path, false) == nil
	n := t.root
	// Make the parents with their own new events, but this node's new
	// event carries its fields.
	if parts := split(path); len(parts) > 0 {
		parent := t.dir(strings.Join(parts[:len(parts)-1], "/"), true)
		if parent == nil {
			return
		}
		n = parent.children[parts[len(parts)-1]]
		if n == nil {
			n = t.newNode(parent, parts[len(parts)-1], kDir)
			parent.vers++
		} else if n.kind != kDir {
			return
		}
	}
	changed := map[string]string{}
	now := time.Now()
	if replace {
		for name, c := range n.children {
			if _, ok := fields[name]; !ok && c.kind == kField {
				c.gone = true
				delete(n.children, name)
				n.vers++
				changed[name] = ""
			}
		}
	}
	for name, v := range fields {
		if reserved(name) || strings.Contains(name, "/") {
			continue
		}
		c := n.children[name]
		switch {
		case c != nil && c.kind != kField:
			continue
		case c == nil:
			c = t.newNode(n, name, kField)
			c.value = v
			n.vers++
		case c.value == v:
			continue
		default:
			c.value, c.mtime = v, now.Unix()
			c.vers++
		}
		changed[name] = v
	}
	switch {
	case isNew:
		t.emit("new", n.Path(), changed)
	case len(changed) > 0:
		n.mtime = now.Unix()
		t.emit("update", n.Path(), changed)
	}
}

// Remove removes the node at path and everything under it, with one delete
// event.
func (t *Tree) Remove(path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, false)
	if n == nil || n == t.root {
		return
	}
	markGone(n)
	delete(n.parent.children, n.name)
	n.parent.vers++
	t.emit("delete", n.Path(), nil)
}

// Children are the names of the directories directly under path.
func (t *Tree) Children(path string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, false)
	if n == nil {
		return nil
	}
	var names []string
	for name, c := range n.children {
		if c.kind == kDir {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Get is a field's value, "" when it has none.
func (t *Tree) Get(path, field string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, false)
	if n == nil {
		return ""
	}
	if c := n.children[field]; c != nil && c.kind == kField {
		return c.value
	}
	return ""
}

// Fields are a node's fields.
func (t *Tree) Fields(path string) map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, false)
	if n == nil {
		return nil
	}
	out := map[string]string{}
	for name, c := range n.children {
		if c.kind == kField {
			out[name] = c.value
		}
	}
	return out
}

// SetCtl gives the directory at path a ctl file, made if missing. Several
// directories at one level share a handler by registering each.
func (t *Tree) SetCtl(path string, h Ctl) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, true)
	c := n.children["ctl"]
	if c == nil {
		c = t.newNode(n, "ctl", kCtl)
	}
	c.ctl = h
}

// SetGen makes path/name a file computed when it is opened. It sends no
// events of its own; its directory's do.
func (t *Tree) SetGen(path, name string, g Gen) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, true)
	c := n.children[name]
	if c == nil {
		c = t.newNode(n, name, kGen)
	}
	c.gen = g
}

// SetStream makes path/name a read-only stream: each open calls open for
// its own Stream, and reads take what it has, ignoring the offset. It sends
// no events; whatever feeds it says what it likes with Update or Event.
func (t *Tree) SetStream(path, name string, open Opener) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, true)
	c := n.children[name]
	if c == nil {
		c = t.newNode(n, name, kStream)
	}
	c.open = open
}

// Mkdir makes the directory at path and those above it, without events: a
// directory that is part of the tree's shape (a collection nobody has read
// yet) rather than something that changed.
func (t *Tree) Mkdir(path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.root
	for _, name := range split(path) {
		c := n.children[name]
		if c == nil {
			c = t.newNode(n, name, kDir)
			n.vers++
		} else if c.kind != kDir {
			return
		}
		n = c
	}
}

// Has says whether the directory at dir has a file or directory called
// name.
func (t *Tree) Has(dir, name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(dir, false)
	return n != nil && n.children[name] != nil
}

// Exists says whether there is a directory at path.
func (t *Tree) Exists(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dir(path, false) != nil
}

// Drop removes the node at path and everything under it without an event:
// what it held is no longer known, which is not the same as deleted. A
// reader that cares keeps it watched.
func (t *Tree) Drop(path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, false)
	if n == nil || n == t.root {
		return
	}
	markGone(n)
	delete(n.parent.children, n.name)
	n.parent.vers++
}

// DropChildren removes, without events, the children of the directory at
// path that keep doesn't want, and everything under them.
func (t *Tree) DropChildren(path string, keep func(name string, dir bool) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.dir(path, false)
	if n == nil {
		return
	}
	for name, c := range n.children {
		if c.kind != kDir && c.kind != kField || keep(name, c.kind == kDir) {
			continue
		}
		markGone(c)
		delete(n.children, name)
		n.vers++
	}
}

func markGone(n *Node) {
	n.gone = true
	for _, c := range n.children {
		markGone(c)
	}
}

// Watched says whether an events file is open on path or above it.
func (t *Tree) Watched(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	path = strings.Trim(path, "/")
	for s := range t.subs {
		if s.prefix == "" || path == s.prefix || strings.HasPrefix(path, s.prefix+"/") {
			return true
		}
	}
	return false
}

// Event sends an event that isn't a change to the tree, such as an error
// reaching the source: "KIND PATH k=v…".
func (t *Tree) Event(kind, path string, attrs map[string]string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emit(kind, strings.Trim(path, "/"), attrs)
}

// emit sends a line to every subscriber at or above path. Called with mu.
func (t *Tree) emit(kind, path string, attrs map[string]string) {
	t.seq++
	var b strings.Builder
	b.WriteString(kind)
	b.WriteByte(' ')
	if path == "" {
		b.WriteByte('-')
	} else {
		b.WriteString(Quote(path))
	}
	for _, k := range slices.Sorted(maps.Keys(attrs)) {
		b.WriteByte(' ')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(Quote(oneLine(attrs[k])))
	}
	b.WriteString(" seq=")
	b.WriteString(strconv.FormatUint(t.seq, 10))
	b.WriteByte('\n')
	line := b.String()
	for s := range t.subs {
		if s.prefix == "" || path == s.prefix || strings.HasPrefix(path, s.prefix+"/") {
			s.push(line, t.queueMax, t.seq)
		}
	}
}

// oneLine keeps a value that has several lines (tags) on the event's one
// line: newlines become spaces, and the file has the value as it is.
func oneLine(s string) string {
	return strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", " ")
}

// Quote quotes a word as rc and uitree's ctl do: bare if it needs nothing,
// otherwise in single quotes with a quote doubled.
func Quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'=#;&|^$`(){}<>\\\"") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
