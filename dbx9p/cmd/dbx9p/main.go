// Command dbx9p serves every discobox server's projects and sandboxes as a
// 9P2000 file tree, kept in sync from `discobox admin api serve`.
//
//	dbx9p [-api unix:///PATH] [-listen PATH] [-fs spec|hand] [-evict 5m] [-spec FILE]
//
// -fs picks the tree: spec, the whole API as files from each server's
// OpenAPI document (SPEC9P.md), or hand, the hand-written subset this
// started with (README.md).
//
// The tree is on a unix socket only this user can open. Mount it with
// 9mount on Linux, or with `uitree -m unix!PATH:/mnt/discobox` in an app.
// See README.md for the files.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"dbx9p/discobox"
	"dbx9p/p9"
	"dbx9p/specfs"
	"dbx9p/tree"
)

func main() {
	api := flag.String("api", "", "the API `ADDRESS` of `discobox admin api serve`: unix:///PATH or http://127.0.0.1:PORT (default its own socket)")
	listen := flag.String("listen", "", "serve 9P on the unix socket at `PATH` (default $XDG_RUNTIME_DIR/dbx9p.sock)")
	listPoll := flag.Duration("list-poll", 2*time.Minute, "-fs hand: how often to list each project's sandboxes for what the event stream doesn't carry")
	fsKind := flag.String("fs", "spec", "the tree to serve: `spec` (the API, from each server's OpenAPI document) or hand (the hand-written subset)")
	evict := flag.Duration("evict", 5*time.Minute, "-fs spec: drop what was fetched once nobody has used it for this long")
	specFile := flag.String("spec", "", "-fs spec: build every server's tree from the server.yaml at `FILE` instead of the server's own")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("dbx9p: ")

	if *api == "" {
		state := os.Getenv("XDG_STATE_HOME")
		if state == "" {
			home, _ := os.UserHomeDir()
			state = filepath.Join(home, ".local", "state")
		}
		*api = "unix://" + filepath.Join(state, "discobox", "cli", "api.sock")
	}
	if *listen == "" {
		dir := os.Getenv("XDG_RUNTIME_DIR")
		if dir == "" {
			dir = os.TempDir()
		}
		*listen = filepath.Join(dir, "dbx9p.sock")
	}

	if addr := os.Getenv("DBX9P_PPROF"); addr != "" {
		// For looking at memory and goroutines while developing.
		go func() { log.Println(http.ListenAndServe(addr, nil)) }()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := discobox.NewClient(*api)
	if err != nil {
		log.Fatal(err)
	}
	l, err := listenUnix(*listen)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = l.Close(); _ = os.Remove(*listen) }()

	t := tree.New()
	switch *fsKind {
	case "spec":
		rt := specfs.New(client, t, specfs.Options{Evict: *evict, Spec: *specFile})
		go rt.Run(ctx)
	case "hand":
		sync := discobox.NewSync(client, t)
		sync.ListPoll = *listPoll
		go sync.Run(ctx)
	default:
		log.Fatalf("-fs %s: want spec or hand", *fsKind)
	}
	go func() { <-ctx.Done(); _ = l.Close() }()
	fmt.Fprintf(os.Stderr, "dbx9p: serving 9P on unix!%s from %s (-fs %s)\n", *listen, *api, *fsKind)
	if err := p9.Serve(ctx, l, tree.NewFS(t)); err != nil {
		log.Fatal(err)
	}
}

// listenUnix listens on path, readable and writable by this user alone:
// nothing on the socket authenticates a caller, so who can open it is the
// whole of its access control. A socket left by a run that has ended is
// replaced; one still answering is refused.
func listenUnix(path string) (net.Listener, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("%s is already being served", path)
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("check whether %s is served: %w", path, err)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	old := syscall.Umask(0o177)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(path, 0o600)
}
