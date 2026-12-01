package discobox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"github.com/coder/websocket"

	"dbx9p/p9"
)

// Frame types of discobox's exec stream (pkg/execstream/frame): a 1-byte
// type, a 4-byte big-endian length, the payload.
const (
	frameInput  = 0
	frameStdout = 1
	frameStderr = 2
	frameResize = 3 // payload {"cols":C,"rows":R}
	frameError  = 5
	frameExit   = 6
	frameReady  = 8
)

// Attach is one attach to a terminal exec (discobox's execstream codec over
// a websocket), read as bytes: the output frames' payloads in order. Input
// goes only through Input; nothing else this sends reaches the program: a
// Ready (which the replay waits for) and the resizes asked for.
type Attach struct {
	cancel  context.CancelFunc
	chunks  chan []byte
	done    chan struct{} // closed when the attach has ended
	err     error         // why, set before done closes; nil is end of file
	part    []byte        // the rest of a chunk a short read left
	mu      sync.Mutex
	OnClose func()     // called once, when Close has ended the attach
	wmu     sync.Mutex // writes to nc: Ready, then resizes
	nc      net.Conn   // set once the websocket is up
}

func NewAttach(parent context.Context, dial func(context.Context) (*websocket.Conn, error)) *Attach {
	ctx, cancel := context.WithCancel(parent)
	t := &Attach{cancel: cancel, chunks: make(chan []byte, 64), done: make(chan struct{})}
	go func() {
		t.err = t.run(ctx, dial)
		close(t.done)
	}()
	return t
}

func (t *Attach) run(ctx context.Context, dial func(context.Context) (*websocket.Conn, error)) error {
	ws, err := dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("attach: %w", err)
	}
	defer func() { _ = ws.CloseNow() }()
	// A screen dump with scrollback is one frame, and may be large.
	ws.SetReadLimit(64 << 20)
	nc := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	t.wmu.Lock()
	t.nc = nc
	t.wmu.Unlock()
	defer func() {
		t.wmu.Lock()
		t.nc = nil
		t.wmu.Unlock()
	}()
	// The frames are a byte stream over the websocket's messages, which a
	// hop may split anywhere.
	var hdr [5]byte
	ready := false
	for {
		if !ready {
			// The replay waits for this: the read loop is running.
			t.wmu.Lock()
			_, err := nc.Write([]byte{frameReady, 0, 0, 0, 0})
			t.wmu.Unlock()
			if err != nil {
				return t.ended(ctx, err)
			}
			ready = true
		}
		if _, err := io.ReadFull(nc, hdr[:]); err != nil {
			return t.ended(ctx, err)
		}
		n := binary.BigEndian.Uint32(hdr[1:])
		if n > 64<<20 {
			return fmt.Errorf("attach: frame of %d bytes", n)
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(nc, payload); err != nil {
			return t.ended(ctx, err)
		}
		switch hdr[0] {
		case frameStdout, frameStderr:
			if len(payload) == 0 {
				continue
			}
			select {
			case t.chunks <- payload:
			case <-ctx.Done():
				return nil
			}
		case frameExit:
			return nil
		case frameError:
			return fmt.Errorf("attach: %s", payload)
		}
	}
}

// ended is the attach's end as the reader sees it: closed by us or by the
// far end is end of file.
func (t *Attach) ended(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, io.EOF) || websocket.CloseStatus(err) != -1 {
		return nil
	}
	return fmt.Errorf("attach: %w", err)
}

func (t *Attach) Read(ctx context.Context, count uint32) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.part) > 0 {
		return t.take(t.part, count), nil
	}
	select {
	case b := <-t.chunks:
		return t.take(b, count), nil
	default:
	}
	select {
	case b := <-t.chunks:
		return t.take(b, count), nil
	case <-t.done:
		// What arrived before the end is read first.
		select {
		case b := <-t.chunks:
			return t.take(b, count), nil
		default:
		}
		return nil, t.err
	case <-ctx.Done():
		return nil, p9.ErrInterrupt
	}
}

func (t *Attach) take(b []byte, count uint32) []byte {
	k := min(len(b), int(count))
	t.part = b[k:]
	return b[:k]
}

// Input sends p to the program as one input frame.
func (t *Attach) Input(p []byte) error {
	return t.send(frameInput, p)
}

func (t *Attach) send(typ byte, p []byte) error {
	b := make([]byte, 5, 5+len(p))
	b[0] = typ
	binary.BigEndian.PutUint32(b[1:], uint32(len(p)))
	b = append(b, p...)
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if t.nc == nil {
		return errors.New("the attach isn't open")
	}
	_, err := t.nc.Write(b)
	return err
}

// Resize sends a resize frame on the attach.
func (t *Attach) Resize(cols, rows uint16) error {
	p, err := json.Marshal(map[string]uint16{"cols": cols, "rows": rows})
	if err != nil {
		return err
	}
	if err := t.send(frameResize, p); err != nil {
		return fmt.Errorf("resize: %w", err)
	}
	return nil
}

// Close ends the attach, closing its websocket, and returns once it is.
func (t *Attach) Close() error {
	t.cancel()
	<-t.done
	if t.OnClose != nil {
		t.OnClose()
	}
	return nil
}
