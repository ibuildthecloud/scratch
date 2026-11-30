package main

import (
	"context"
	"strconv"
	"sync"

	"dbx9p/p9"
)

// sub is one open of events: its own queue, so two readers see the same
// lines and a slow one holds up nobody.
type sub struct {
	mu   sync.Mutex
	q    []string
	wake chan struct{}
	part string // the rest of a line a short read left
}

// push queues a line. A reader max lines behind loses its queue: it gets
// `lost - seq=N` in its place, should read the tree again, and goes on with
// the events after N.
func (s *sub) push(line string, max int, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.q) >= max {
		s.q = []string{"lost - seq=" + strconv.FormatUint(seq, 10) + "\n"}
	} else {
		s.q = append(s.q, line)
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// read returns as many whole lines as fit in count, blocking until there is
// one. A line longer than count comes back over several reads.
func (s *sub) read(ctx context.Context, count uint32) ([]byte, error) {
	for {
		s.mu.Lock()
		var out []byte
		if s.part != "" {
			k := min(len(s.part), int(count))
			out, s.part = []byte(s.part[:k]), s.part[k:]
			s.mu.Unlock()
			return out, nil
		}
		for len(s.q) > 0 {
			line := s.q[0]
			if len(out)+len(line) > int(count) {
				if len(out) == 0 {
					s.q = s.q[1:]
					out, s.part = []byte(line[:count]), line[count:]
				}
				break
			}
			out = append(out, line...)
			s.q = s.q[1:]
		}
		s.mu.Unlock()
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-s.wake:
		case <-ctx.Done():
			// A Tflush, or the connection ending.
			return nil, p9.ErrInterrupt
		}
	}
}

// events is an open events file. The offset is ignored: it is a stream.
type events struct {
	fs *FS
	s  *sub
}

func (e *events) Read(ctx context.Context, _ uint64, count uint32) ([]byte, error) {
	return e.s.read(ctx, count)
}
func (e *events) Write(context.Context, uint64, []byte) (int, error) { return 0, p9.ErrPerm }
func (e *events) Close() error {
	e.fs.mu.Lock()
	delete(e.fs.subs, e.s)
	e.fs.mu.Unlock()
	return nil
}
