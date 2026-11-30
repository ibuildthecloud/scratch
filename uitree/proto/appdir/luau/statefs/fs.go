package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"dbx9p/p9"
)

// Errors beyond p9's, spelled as Plan 9 does.
var (
	ErrExists   = errors.New("file already exists")
	ErrNotEmpty = errors.New("directory is not empty")
	ErrBadName  = errors.New("bad file name")
	ErrTooBig   = errors.New("file too large")
)

// maxFile bounds what one open can buffer.
const maxFile = 16 << 20

type kind int

const (
	kDir kind = iota
	kFile
	kEvents
)

// node is a file or directory in the tree.
type node struct {
	name     string
	parent   *node // nil for the root
	kind     kind
	fixed    bool             // the root, persist, session, events: can't be removed or renamed
	children map[string]*node // a directory's
	data     []byte           // a file's committed contents; replaced, never changed in place
	qpath    uint64
	vers     uint32
	mtime    time.Time
	gone     bool                 // removed: fids that still hold it find nothing
	writers  map[*handle]struct{} // opens for writing, which a truncating wstat reaches
}

// path is n's path from the root without a leading slash: persist/selected.
func (n *node) path() string {
	if n.parent == nil {
		return ""
	}
	if n.parent.parent == nil {
		return n.name
	}
	return n.parent.path() + "/" + n.name
}

// FS is the state tree: persist/ mirrored to a directory on disk, session/
// in memory, and events.
type FS struct {
	dir      string // persist/'s directory on disk
	uid      string
	queueMax int // lines a subscriber may fall behind before it loses them

	mu      sync.Mutex
	root    *node
	persist *node
	qpath   uint64
	seq     uint64
	subs    map[*sub]struct{}
	writing int // opens for writing not yet closed, so shutdown can wait for their commits
}

// NewFS serves a tree whose persist/ is kept in dir, loading what is there.
func NewFS(dir string) (*FS, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	uid := "none"
	if u, err := user.Current(); err == nil {
		uid = u.Username
	}
	fs := &FS{dir: dir, uid: uid, queueMax: 10000, subs: map[*sub]struct{}{}}
	now := time.Now()
	fs.root = fs.newNode(nil, "/", kDir, now)
	fs.root.fixed = true
	fs.persist = fs.newNode(fs.root, "persist", kDir, now)
	session := fs.newNode(fs.root, "session", kDir, now)
	events := fs.newNode(fs.root, "events", kEvents, now)
	fs.persist.fixed, session.fixed, events.fixed = true, true, true
	if fi, err := os.Stat(dir); err == nil {
		fs.persist.mtime = fi.ModTime()
	}
	if err := fs.load(fs.persist, dir); err != nil {
		return nil, err
	}
	return fs, nil
}

func (fs *FS) newNode(parent *node, name string, k kind, mtime time.Time) *node {
	fs.qpath++
	n := &node{name: name, parent: parent, kind: k, qpath: fs.qpath, mtime: mtime}
	if k == kDir {
		n.children = map[string]*node{}
	}
	if parent != nil {
		parent.children[name] = n
	}
	return n
}

// inPersist says whether n is persist/ or under it. Called with mu.
func (fs *FS) inPersist(n *node) bool {
	for ; n != nil; n = n.parent {
		if n == fs.persist {
			return true
		}
	}
	return false
}

// diskPath is where n is kept in fs.dir. Only for nodes in persist/.
func (fs *FS) diskPath(n *node) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(n.path(), "persist"), "/")
	return filepath.Join(fs.dir, filepath.FromSlash(rel))
}

// touch notes that a directory's entries changed.
func touch(d *node) {
	d.vers++
	d.mtime = time.Now()
}

// commit makes data n's contents: on disk first for persist/, then in the
// tree, then as an event. Contents identical to the old are no change, unless
// force (a file just created). Called with mu.
func (fs *FS) commit(n *node, data []byte, force bool) error {
	if n.gone {
		return nil
	}
	if !force && bytes.Equal(n.data, data) {
		return nil
	}
	if fs.inPersist(n) {
		if err := writeAtomic(fs.diskPath(n), data); err != nil {
			return err
		}
	}
	n.data = data
	n.vers++
	n.mtime = time.Now()
	fs.emit("update", n)
	return nil
}

// emit sends one event line to every subscriber. Called with mu.
func (fs *FS) emit(op string, n *node) {
	fs.seq++
	line := op + " " + Quote(n.path()) + " seq=" + strconv.FormatUint(fs.seq, 10) + "\n"
	for s := range fs.subs {
		s.push(line, fs.queueMax, fs.seq)
	}
}

// Wait waits up to d for opens that are writing to be closed, so a shutdown
// that ended their connections lets their commits land.
func (fs *FS) Wait(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		fs.mu.Lock()
		w := fs.writing
		fs.mu.Unlock()
		if w == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (fs *FS) Attach(context.Context, string, string) (p9.File, error) {
	return &file{fs: fs, n: fs.root}, nil
}

// file is a node as a fid sees it.
type file struct {
	fs *FS
	n  *node
}

func (f *file) Qid() p9.Qid {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	return qid(f.n)
}

func qid(n *node) p9.Qid {
	if n.kind == kDir {
		return p9.Qid{Type: p9.QTDIR, Version: n.vers, Path: n.qpath}
	}
	return p9.Qid{Type: p9.QTFILE, Version: n.vers, Path: n.qpath}
}

func (f *file) Stat() p9.Dir {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	return f.fs.stat(f.n)
}

// stat is n's directory entry. Called with mu.
func (fs *FS) stat(n *node) p9.Dir {
	t := uint32(n.mtime.Unix())
	d := p9.Dir{Qid: qid(n), Name: n.name, UID: fs.uid, GID: fs.uid, MUID: fs.uid, Atime: t, Mtime: t}
	// Every mode is open to all: the socket (0600) is the access control,
	// and a plain 9mount (no -i) shows the files as nobody's, so only the
	// "other" bits let its user write.
	switch n.kind {
	case kDir:
		d.Mode = p9.DMDIR | 0o777
		if n == fs.root {
			d.Mode = p9.DMDIR | 0o555
		}
	case kFile:
		d.Mode, d.Length = 0o666, uint64(len(n.data))
	case kEvents:
		d.Mode = 0o444
	}
	return d
}

func (f *file) Walk(name string) (p9.File, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	n := f.n
	if n.gone {
		return nil, p9.ErrNotFound
	}
	if n.kind != kDir {
		return nil, p9.ErrNotDir
	}
	if name == ".." {
		if n.parent == nil {
			return f, nil
		}
		return &file{fs: f.fs, n: n.parent}, nil
	}
	c := n.children[name]
	if c == nil {
		return nil, p9.ErrNotFound
	}
	return &file{fs: f.fs, n: c}, nil
}

func (f *file) Open(mode uint8) (p9.Handle, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	return f.fs.open(f.n, mode, false)
}

func writing(mode uint8) bool { return mode&3 == p9.OWRITE || mode&3 == p9.ORDWR }

// open opens n. Called with mu.
func (fs *FS) open(n *node, mode uint8, created bool) (p9.Handle, error) {
	if n.gone {
		return nil, p9.ErrNotFound
	}
	switch n.kind {
	case kDir:
		if writing(mode) {
			return nil, p9.ErrIsDir
		}
		names := slices.Sorted(maps.Keys(n.children))
		ents := make([]p9.Dir, 0, len(names))
		for _, name := range names {
			ents = append(ents, fs.stat(n.children[name]))
		}
		return p9.NewDirReader(ents), nil
	case kEvents:
		if writing(mode) || mode&p9.OTRUNC != 0 {
			return nil, p9.ErrPerm
		}
		s := &sub{wake: make(chan struct{}, 1)}
		s.q = []string{"resync - seq=" + strconv.FormatUint(fs.seq, 10) + "\n"}
		fs.subs[s] = struct{}{}
		return &events{fs: fs, s: s}, nil
	}
	h := &handle{fs: fs, n: n, write: writing(mode), created: created}
	switch {
	case !h.write:
		// A reader sees the contents as they were at open; a commit
		// replaces n.data rather than changing it, so no copy.
		h.buf = n.data
	case mode&p9.OTRUNC != 0:
		// Emptying the file is itself a change, written at clunk.
		h.dirty = true
	default:
		h.buf = slices.Clone(n.data)
	}
	if h.write {
		if n.writers == nil {
			n.writers = map[*handle]struct{}{}
		}
		n.writers[h] = struct{}{}
		fs.writing++
	}
	return h, nil
}

// goodName refuses names that can't be a file here, or can't go on one
// event line.
func goodName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, tmpPrefix) {
		return false
	}
	for _, r := range name {
		if r == '/' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Create makes a file or (DMDIR) a directory. Creating a file that is there
// already opens it truncated, as Plan 9's create does.
func (f *file) Create(_ context.Context, name string, perm uint32, mode uint8) (p9.File, p9.Handle, error) {
	fs := f.fs
	fs.mu.Lock()
	defer fs.mu.Unlock()
	d := f.n
	if d.gone {
		return nil, nil, p9.ErrNotFound
	}
	if d.kind != kDir {
		return nil, nil, p9.ErrNotDir
	}
	if d == fs.root {
		return nil, nil, p9.ErrPerm
	}
	if !goodName(name) {
		return nil, nil, ErrBadName
	}
	if c := d.children[name]; c != nil {
		if perm&p9.DMDIR != 0 || c.kind != kFile {
			return nil, nil, ErrExists
		}
		h, err := fs.open(c, mode|p9.OTRUNC, false)
		if err != nil {
			return nil, nil, err
		}
		return &file{fs: fs, n: c}, h, nil
	}
	disk := fs.inPersist(d)
	if perm&p9.DMDIR != 0 {
		if disk {
			if err := os.Mkdir(filepath.Join(fs.diskPath(d), name), 0o755); err != nil {
				return nil, nil, err
			}
		}
		c := fs.newNode(d, name, kDir, time.Now())
		touch(d)
		fs.emit("mkdir", c)
		return &file{fs: fs, n: c}, p9.NewDirReader(nil), nil
	}
	if disk {
		if err := writeAtomic(filepath.Join(fs.diskPath(d), name), nil); err != nil {
			return nil, nil, err
		}
	}
	c := fs.newNode(d, name, kFile, time.Now())
	touch(d)
	// The create's event is sent at clunk, with what was written, so a
	// new value is one event.
	h, err := fs.open(c, mode, true)
	if err != nil {
		return nil, nil, err
	}
	return &file{fs: fs, n: c}, h, nil
}

// Remove removes a file, or a directory that is empty.
func (f *file) Remove(context.Context) error {
	fs := f.fs
	fs.mu.Lock()
	defer fs.mu.Unlock()
	n := f.n
	if n.gone {
		return p9.ErrNotFound
	}
	if n.fixed {
		return p9.ErrPerm
	}
	if n.kind == kDir && len(n.children) > 0 {
		return ErrNotEmpty
	}
	if fs.inPersist(n) {
		if err := os.Remove(fs.diskPath(n)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	delete(n.parent.children, n.name)
	n.gone = true
	touch(n.parent)
	fs.emit("delete", n)
	return nil
}

// Wstat takes a new length (Linux truncates that way) and a new name in the
// same directory (a file only). Modes and times are taken as done.
func (f *file) Wstat(_ context.Context, d p9.Dir) error {
	fs := f.fs
	fs.mu.Lock()
	defer fs.mu.Unlock()
	n := f.n
	if n.gone {
		return p9.ErrNotFound
	}
	if d.Length != ^uint64(0) {
		if n.kind != kFile {
			if n.kind == kDir {
				return p9.ErrIsDir
			}
			return p9.ErrPerm
		}
		if d.Length > maxFile {
			return ErrTooBig
		}
		if len(n.writers) > 0 {
			// Open for writing (Linux's `>`: an open, then this): the
			// opens' buffers take it, and it lands with their commit.
			for h := range n.writers {
				h.mu.Lock()
				h.buf = resize(h.buf, int(d.Length))
				h.dirty = true
				h.mu.Unlock()
			}
		} else if err := fs.commit(n, resize(slices.Clone(n.data), int(d.Length)), false); err != nil {
			return err
		}
	}
	if d.Name != "" && d.Name != n.name {
		return fs.rename(n, d.Name)
	}
	return nil
}

func resize(b []byte, n int) []byte {
	if n <= len(b) {
		return b[:n]
	}
	return append(b, make([]byte, n-len(b))...)
}

// rename renames a file within its directory: the old path's delete, the
// new path's update. Called with mu.
func (fs *FS) rename(n *node, name string) error {
	if n.fixed || n.kind != kFile {
		return p9.ErrPerm
	}
	if !goodName(name) {
		return ErrBadName
	}
	d := n.parent
	if d.children[name] != nil {
		return ErrExists
	}
	if fs.inPersist(n) {
		if err := os.Rename(fs.diskPath(n), filepath.Join(fs.diskPath(d), name)); err != nil {
			return err
		}
	}
	fs.emit("delete", n)
	delete(d.children, n.name)
	n.name = name
	d.children[name] = n
	touch(d)
	n.vers++
	fs.emit("update", n)
	return nil
}

// handle is an open file. Writes go to buf, and buf becomes the file's
// contents when the fid is clunked: a shell writes a value in several
// writes, and nobody sees it half done.
type handle struct {
	fs      *FS
	n       *node
	write   bool
	created bool // by this open's Tcreate: its clunk sends the file's first event

	mu     sync.Mutex
	buf    []byte
	dirty  bool
	closed bool
}

func (h *handle) Read(_ context.Context, off uint64, count uint32) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if off >= uint64(len(h.buf)) {
		return nil, nil
	}
	return slices.Clone(h.buf[off:min(off+uint64(count), uint64(len(h.buf)))]), nil
}

func (h *handle) Write(_ context.Context, off uint64, data []byte) (int, error) {
	if !h.write {
		return 0, p9.ErrPerm
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	end := off + uint64(len(data))
	if end > maxFile {
		return 0, ErrTooBig
	}
	if end > uint64(len(h.buf)) {
		h.buf = resize(h.buf, int(end))
	}
	copy(h.buf[off:], data)
	h.dirty = true
	return len(data), nil
}

func (h *handle) Close() error {
	fs := h.fs
	fs.mu.Lock()
	defer fs.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	if h.write {
		delete(h.n.writers, h)
		fs.writing--
	}
	if !h.dirty && !h.created {
		return nil
	}
	data := h.buf
	if !h.dirty {
		data = h.n.data
	}
	if err := fs.commit(h.n, data, h.created); err != nil {
		// 9P has no answer for a failed clunk (and Linux drops it), so
		// the log is where it goes.
		log.Printf("statefs: commit %s: %v", h.n.path(), err)
		return err
	}
	return nil
}

// Quote quotes a path as rc and uitree's ctl do: bare if it needs nothing,
// otherwise in single quotes with a quote doubled.
func Quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'=#;&|^$`(){}<>\\\"") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
