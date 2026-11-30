// Statefs serves an app's client state over 9P: persist/, kept in a
// directory on disk; session/, in memory; and events, a stream of what
// changed. See README.md.
//
//	statefs -listen PATH -persist DIR
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dbx9p/p9"
)

func main() {
	listen := flag.String("listen", "", "unix socket to serve 9P on")
	persist := flag.String("persist", "", "directory that keeps persist/")
	flag.Parse()
	if *listen == "" || *persist == "" || flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: statefs -listen PATH -persist DIR")
		os.Exit(2)
	}
	log.SetFlags(0)
	fs, err := NewFS(*persist)
	if err != nil {
		log.Fatalf("statefs: %v", err)
	}
	l, err := listenUnix(*listen)
	if err != nil {
		log.Fatalf("statefs: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); _ = l.Close() }()
	err = p9.Serve(ctx, l, fs)
	// Ending the context ends every connection, and each open for writing
	// commits as it closes; give them a moment to land.
	fs.Wait(time.Second)
	_ = os.Remove(*listen)
	if err != nil {
		log.Fatalf("statefs: %v", err)
	}
}

// listenUnix listens on a unix socket at path, mode 0600, replacing a stale
// one: a socket nothing answers on. A live one, or anything that isn't a
// socket, is left alone.
func listenUnix(path string) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if c, err := net.Dial("unix", path); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("%s: already being served", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old := syscall.Umask(0o177)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}
