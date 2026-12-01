package discobox

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"dbx9p/tree"
)

// A running sandbox's execs, from listing them, under the sandbox:
//
//	execs/EID/          status primary terminal harness command created
//	                    started exited exitcode error size
//	  tty               the terminal's output: a screen dump, then live
//	  ctl               resize COLS ROWS (on the open attaches); refresh
//
// Execs are listed every ExecPoll while the sandbox is running, and as soon
// as it starts. The listing, the exec and its screen are reads that start
// nothing, and tty never writes a byte the program could read (see
// openTTY). The one thing sent to a terminal is a resize, on ctl, so a
// viewer can give the program its own size; it goes over the attaches
// already open, since attaching just to resize would itself be an action.

// execRecord is the part of SandboxExec this keeps.
type execRecord struct {
	ID        string   `json:"id"`
	Status    string   `json:"status"`
	Command   []string `json:"command"`
	Startup   []string `json:"startupCommand"`
	TTY       bool     `json:"tty"`
	Primary   bool     `json:"primary"`
	Harness   string   `json:"harnessId"`
	Error     string   `json:"error"`
	ExitCode  *int64   `json:"exitCode"`
	CreatedAt string   `json:"createdAt"`
	StartedAt string   `json:"startedAt"`
	ExitedAt  string   `json:"exitedAt"`
}

func (e *execRecord) fields() map[string]string {
	cmd := e.Command
	if len(e.Startup) > 0 {
		// What is in the foreground of a harness terminal's shell.
		cmd = e.Startup
	}
	f := map[string]string{
		"status": e.Status, "primary": onOff(e.Primary), "terminal": onOff(e.TTY),
		"harness": e.Harness, "command": strings.Join(cmd, " "), "error": e.Error,
		"created": utc(e.CreatedAt), "started": utc(e.StartedAt), "exited": utc(e.ExitedAt),
		"exitcode": "",
	}
	if e.ExitCode != nil {
		f["exitcode"] = strconv.FormatInt(*e.ExitCode, 10)
	}
	return f
}

// running is whether a sandbox's fields say it is up: attaching to anything
// in one that isn't would start it.
func running(f map[string]string) bool {
	return f["runtime"] == "running" && f["display"] == "running"
}

// sandboxRunning is called for each sandbox state from the stream: a
// running sandbox gets an exec worker, listed now if it has just started.
func (s *Sync) sandboxRunning(ctx context.Context, base, p, sid string, was bool) {
	sp := p + "/sandboxes/" + sid
	wp := sp + "/execs"
	ebase := base + "/sandboxes/" + url.PathEscape(sid) + "/agent/execs"
	s.start(ctx, wp, func(ctx context.Context, kick chan struct{}) {
		s.every(ctx, s.ExecPoll, kick, func(ctx context.Context) {
			if running(s.t.Fields(sp)) {
				s.listExecs(ctx, ebase, sp)
			}
		})
	})
	if !was {
		s.kickUnder(wp)
	}
}

func (s *Sync) listExecs(ctx context.Context, ebase, sp string) {
	var list struct {
		Execs []execRecord `json:"execs"`
	}
	if err := s.c.Get(ctx, ebase, &list); err != nil {
		if ctx.Err() == nil {
			s.t.Event("error", sp, map[string]string{"msg": "list execs: " + err.Error()})
		}
		return
	}
	keep := map[string]bool{}
	for i := range list.Execs {
		e := &list.Execs[i]
		keep[e.ID] = true
		ep := sp + "/execs/" + e.ID
		f := e.fields()
		if !e.TTY {
			f["size"] = ""
		}
		s.t.Update(ep, f)
		if e.TTY {
			eurl := ebase + "/" + url.PathEscape(e.ID)
			s.t.SetStream(ep, "tty", func() (tree.Stream, error) { return s.openTTY(sp, ep, eurl) })
			s.t.SetCtl(ep, s.execCtl(ep, eurl))
			if e.Status == "running" && !s.watchingSize(ep) {
				s.fetchSize(ctx, eurl, ep)
			}
		}
	}
	s.prune(sp+"/execs", keep)
}

// fetchSize reads the terminal's size from its screen, which neither
// attaches nor resizes it.
func (s *Sync) fetchSize(ctx context.Context, eurl, ep string) {
	var scr struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	if err := s.c.Get(ctx, eurl+"/screen", &scr); err != nil || scr.Cols <= 0 || scr.Rows <= 0 {
		return
	}
	s.t.Update(ep, map[string]string{"size": fmt.Sprintf("%d %d", scr.Cols, scr.Rows)})
}

// The terminal has one size, the last any attached client sent; an attach
// is not told when another client changes it. So while an exec's tty is
// open, its size is read from its screen every SizePoll, and a change is an
// update event on the exec.
type sizeWatch struct {
	n      int
	cancel context.CancelFunc
}

func (s *Sync) watchingSize(ep string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sizes[ep] != nil
}

func (s *Sync) watchSize(ep, eurl string) (stop func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.sizes[ep]
	if w == nil {
		ctx, cancel := context.WithCancel(s.ctx)
		w = &sizeWatch{cancel: cancel}
		s.sizes[ep] = w
		go func() {
			t := time.NewTicker(s.SizePoll)
			defer t.Stop()
			for {
				s.fetchSize(ctx, eurl, ep)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	w.n++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if w.n--; w.n == 0 {
				w.cancel()
				delete(s.sizes, ep)
			}
		})
	}
}

// openTTY attaches to a terminal exec for one open of its tty: a websocket
// of its own, so every reader starts with its own screen dump, and closing
// the file closes it.
//
// It never sends input. The attach asks for a replay and sends the frame
// that asks for it (Ready, which says this end is reading), and otherwise
// only the resizes written to the exec's ctl (execCtl); never input, a
// signal or a repaint. Attaching is an action to
// discobox, though: to a stopped sandbox it would start it, and to an ended
// terminal it would relaunch it. So it attaches only to a running exec in a
// running sandbox, checked from the tree and then from a fresh read of the
// exec, and never reconnects: when the attach ends the read ends.
func (s *Sync) openTTY(sp, ep, eurl string) (tree.Stream, error) {
	if !running(s.t.Fields(sp)) {
		return nil, errors.New("sandbox is not running")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	var e execRecord
	if err := s.c.Get(ctx, eurl, &e); err != nil {
		return nil, err
	}
	s.t.Update(ep, e.fields())
	switch {
	case !e.TTY:
		return nil, errors.New("exec has no terminal")
	case e.Status != "running":
		return nil, fmt.Errorf("exec is %s, not running", e.Status)
	}
	stop := s.watchSize(ep, eurl)
	t := NewAttach(s.ctx, func(ctx context.Context) (*websocket.Conn, error) {
		return s.c.Dial(ctx, eurl+"/attach?replay=true")
	})
	s.mu.Lock()
	if s.ttys == nil {
		s.ttys = map[string]map[*Attach]bool{}
	}
	if s.ttys[ep] == nil {
		s.ttys[ep] = map[*Attach]bool{}
	}
	s.ttys[ep][t] = true
	s.mu.Unlock()
	t.OnClose = func() {
		s.mu.Lock()
		delete(s.ttys[ep], t)
		if len(s.ttys[ep]) == 0 {
			delete(s.ttys, ep)
		}
		s.mu.Unlock()
		stop()
	}
	return t, nil
}

// execCtl is a terminal exec's ctl: "resize COLS ROWS" sends a resize on
// every attach open on it (tty), so the program takes the size a viewer
// draws at; with none open it fails rather than attach. "refresh" reads
// the size again.
func (s *Sync) execCtl(ep, eurl string) tree.Ctl {
	return func(ctx context.Context, line string) error {
		f := strings.Fields(line)
		switch {
		case len(f) == 1 && f[0] == "refresh":
			s.fetchSize(ctx, eurl, ep)
			return nil
		case len(f) == 3 && f[0] == "resize":
			cols, err1 := strconv.ParseUint(f[1], 10, 16)
			rows, err2 := strconv.ParseUint(f[2], 10, 16)
			if err1 != nil || err2 != nil || cols == 0 || rows == 0 {
				return fmt.Errorf("resize %s %s: want two numbers from 1 to 65535", f[1], f[2])
			}
			s.mu.Lock()
			var open []*Attach
			for t := range s.ttys[ep] {
				open = append(open, t)
			}
			s.mu.Unlock()
			if len(open) == 0 {
				return errors.New("resize: not attached (open tty first)")
			}
			var errs []error
			for _, t := range open {
				errs = append(errs, t.Resize(uint16(cols), uint16(rows)))
			}
			if err := errors.Join(errs...); err != nil {
				return err
			}
			// The size field follows from the screen, as it would for any
			// client's resize; read it now instead of at the next poll.
			go s.fetchSize(s.ctx, eurl, ep)
			return nil
		}
		return fmt.Errorf("unknown ctl %q: resize COLS ROWS; refresh", line)
	}
}
