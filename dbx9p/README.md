# dbx9p

Every discobox server's projects and sandboxes as a 9P2000 file tree. It
reads `discobox admin api serve` (every registered server behind one
socket), keeps its own copy in memory, and sends an event for each field
that changes.

It is meant to move into the discobox CLI (`discobox admin api serve` serving
9P next to HTTP). Until then it's a separate program here, written in
discobox's style. A read-only reference checkout of discobox is in
`../third_party/discobox` (gitignored). [NOTES.md](NOTES.md) has the
state of the work, what we learned and what's next.

## Running it

```sh
discobox admin api serve &                 # the HTTP API, on its default socket
go build -o bin/dbx9p ./cmd/dbx9p
bin/dbx9p                                  # serves unix!$XDG_RUNTIME_DIR/dbx9p.sock
9mount -i "unix!$XDG_RUNTIME_DIR/dbx9p.sock" ~/discobox
```

`-api ADDRESS` names another API socket (`unix:///PATH` or
`http://127.0.0.1:PORT`), `-listen PATH` another 9P socket. The socket is
mode 0600: nothing on it authenticates a caller.

`-fs` picks the tree:

- **`-fs spec`** (the default): the whole API, interpreted from each
  server's OpenAPI document at run time, as [SPEC9P.md](SPEC9P.md)
  designs it. `-evict D` is how long a fetched subtree nobody uses is kept
  (default 5m); `-spec FILE` builds every server's tree from that
  server.yaml instead of the one the server serves. See
  [The spec tree](#the-spec-tree).
- **`-fs hand`**: the hand-written subset this started with, described
  under [The files](#the-files) below; `-list-poll` is how often it lists
  sandboxes (default 2m). Kept because it costs nothing: it is its own
  package (`discobox/sync.go`, `execs.go`), untouched by the spec tree.

`DBX9P_DEBUG=1` logs every request; `DBX9P_PPROF=127.0.0.1:PORT` serves
Go's pprof.

## The spec tree

Every operation of a server's document is a file, directory or ctl verb
(`go run ./cmd/spec9p -tree` prints them all), with the API's own field
names. What an app most often reads:

```
ctl events sync
servers/NAME/                       address id primary registered; json sync ctl
  projects/PID/                     name default …; ctl json sync events
    index                           TSV, newest first: id name title displayState
                                    programState parentSandboxId createdAt
    sandbox-events                  the raw SSE stream
    sandboxes/SID/                  createdAt displayName …  ctl: start stop … patch delete
      live/                         from sandbox-events: displayState state runtimeState
                                    desiredState name tags parentSandboxId program/state …
      meta/                         name description tags (writable); ctl: tag k=v…, untag k…
      config/ runtime/ pool/ …      the sandbox's data, laid out when first read
      sources/SLUG/                 ctl: pull
      execs/EID/                    status primary tty command … ; ctl: resize COLS ROWS …
        attach                      the terminal: open to read its output (a screen dump
                                    first); open read-write and writes are input
        screen/                     cols rows lines …, read every 2s while attached
        logs lifecycle input wait run
      files/                        the sandbox user's home: read, write, create, rm
      archive                       write path=…, read a tar
      ports/                        forwarding; ctl: forward, unforward
        PORT/ PORT-udp/             port network protocol host addresses serviceId
                                    serviceName local url
```

- Every directory has `ctl` (read it for the verbs and their arguments;
  after a write on the same open, the verb's answer or `error: …`),
  `events`, `json` (the value as fetched) and `sync` (where its data comes
  from and how fresh).
- Nothing is fetched until it is read, and what was read is reused for 5s;
  the project's `sandbox-events` stream is always connected and keeps
  `sandboxes/` membership and each `live/` current. While an `events` file
  is open on or above something read, it is fetched again every 30s (a
  slow listing every 2m). What nobody uses for `-evict` is dropped, without
  events. File contents under `files/` are never kept.
- A read that would start a stopped sandbox (`files/`, `logs`, `attach`,
  …) is refused unless `live/displayState` is `running`, with an error
  that says so; an `attach` also needs the exec `running` (read fresh) and
  is never reopened.

### Ports

`sandboxes/SID/ports/` is what the sandbox's agent reports listening on
(`runtime.agentStatus.ports` of its GET), one directory per port: `PORT`
for TCP, `PORT-udp` for UDP, with the report's `port protocol`
(`http https tcp udp unknown`) `serviceId serviceName` and `addresses`,
the `network`, and the `host` a tunnel dials inside the sandbox (as
`discobox proxy` picks it). A desktop is the port whose `serviceId` is
`ai.discobox.desktop`. Listing `ports/` reads the sandbox (reused 5s); from
then on every fetch of the sandbox updates it. Reading it never starts a
sandbox.

`echo forward >ports/ctl` forwards the sandbox's TCP ports, as
`discobox proxy` does: a listener on 127.0.0.1 (only) at the port's own
number, else the nearest free one above it (a port under 1024 is looked
for 8000 higher), and each connection accepted is one websocket to the
server's `…/sandboxes/SID/agent/tcp/attach?host=H&port=N`. `local` is the
local port, `url` `http(s)://localhost:LOCAL` for a web port, and
`ports/forwarding` is `true`. The forward follows the sandbox: its ports
are read every 5s while it runs, a port that appears is forwarded, one
that goes away loses its listener and its connections, and while the
sandbox isn't `running` (`live/displayState`) there are no listeners
(a connection would start it); they open again when it runs. It lasts
until `unforward`, the sandbox is deleted, or dbx9p exits. Nothing is
forwarded unless asked; UDP ports are listed but not forwarded.

## The files (`-fs hand`)

```
ctl                                 refresh
events
servers/NAME/                       address id primary status error
  ctl                               refresh
  events
  projects/PID/                     name default stream listed
    ctl                             refresh
    events
    index                           TSV, newest first: id name title display program
    sandboxes/SID/                  name title display state desired runtime program
                                    blocked app error powerdown tags parent creator at created
      ctl                           start|stop|suspend|restart [force]; unarchive; repair;
                                    reconcile; refresh
      events
      execs/EID/                    status primary terminal harness command created started
                                    exited exitcode error size
        tty                         a terminal exec's output: a screen dump, then live
        ctl                         resize COLS ROWS; refresh
        events
```

- **One value per file**, with a trailing newline. A field without a value is
  an empty file, so every sandbox has the same files. `tags` is
  `key=value` lines.
- **`index`** is computed when it's opened, and its TSV is ready for a
  uitree `list`'s `items`.
- **`stream`** is the project's event stream: `connecting`, `live` or `down`.
- **`ctl`** applies each line when it's written, so a refused line fails
  that write with the API's error (`Sandbox is archived: …`). Through
  Linux's 9p client the text is lost (`Unknown error 526`); in Plan 9 it
  isn't.

## Execs and tty

A running sandbox's execs are listed when it starts and every 30s while it
runs. `primary` is `on` for the sandbox's primary agent terminal, and
`terminal` for an exec with a PTY. `command` is what is in the foreground
(a harness terminal's startup command, else its argv).

**`tty`** (terminal execs only) is the terminal's output, read only. Each
open is its own attach (`GET …/execs/EID/attach?replay=true`, a
websocket): the first bytes are discobox's screen dump (title, modes,
scrollback and screen), then live output. Closing the file closes the
websocket; a Tflush ends a blocked read and leaves the attach open; when
the exec exits, or the attach ends, the read ends (end of file). Writes are
refused. Pipe it into a terminal, and give the program the terminal's size
(below):

```rc
cat $sb/execs/EID/tty >$win/term/out &
echo resize `{cat $win/term/cols} `{cat $win/term/rows} >$sb/execs/EID/ctl
```

It never sends the program input: of discobox's frames it sends `Ready`
(which the replay waits for) and the resizes written to `ctl`, never
input, a signal or a repaint. But an attach is an action to discobox: to a stopped sandbox it
would start it, and to an ended terminal it would relaunch it. So an open
is refused unless the sandbox is `running` (display and runtime) and a
fresh `GET` of the exec says `running`, and an ended attach is never
reopened. Two effects of attaching remain, as for any discobox client:
the shim nudges the program to redraw after the dump (it shrinks the PTY
by a row and restores it), and while a client is attached the sandbox's
idle stop waits, and the shim stops answering the program's terminal
queries (DA, DSR) itself, expecting the client's terminal to; this one
doesn't answer them.

**`ctl`** (terminal execs) takes `resize COLS ROWS`, sent as a resize frame
on every `tty` open on that exec, so the program takes the size a viewer
draws at. Discobox applies the last resize from any client. With no `tty`
open it's refused rather than attach just to resize. `refresh` reads
`size` again.

**`size`** is the terminal's `COLS ROWS`, from `GET …/screen` (which
neither attaches nor resizes): at each listing, and every 2s while a `tty`
is open, since an attach isn't told when another client resizes the
terminal. A change is an `update … size=…` event.

## Events

Every directory has an `events` file covering everything under it. Each
open is its own subscription, and the first line is `resync`:

```
resync - seq=363
new servers/station76/projects/P/sandboxes/S name=inspired_wozniak display=starting … seq=364
update servers/station76/projects/P/sandboxes/S program=working seq=371
update servers/station76/projects/P/sandboxes/S display=stopped program='' seq=380
delete servers/station76/projects/P/sandboxes/S seq=402
error servers/station76/projects/P msg='event stream: …' seq=403
```

`KIND PATH attr=value… seq=N`. Paths are from the root whichever
`events` you read, values are quoted the way rc and uitree's `ctl` quote
them, and `seq` increases by one per event. A reader more than 4096 lines
behind gets `lost - n=N` and should read the tree again.

The events are generated from the tree, not passed through from the API:
`Update` compares the node with what it held and sends only the fields
that changed. Sources can be as coarse as they like. The discobox stream
sends a sandbox's whole state on every change, a listing sends every
sandbox, and a `refresh` refetches. Only real changes become events.

Through Linux's 9p client `events` must be read a byte at a time
(`dd if=events bs=1`); in Plan 9 a plain `read` works.

## Where the data comes from

| What | From | When |
| --- | --- | --- |
| servers | `GET /v1/servers` | every 15s, and `refresh` |
| projects | `GET …/api/projects` | every minute, per server, and `refresh` |
| sandbox state | `GET …/projects/P/events` (SSE) | as it changes; reconnects with its cursor |
| title, created | `GET …/projects/P/sandboxes` | every `-list-poll`, after the stream catches up, and `refresh` |
| a new sandbox's title | `GET …/sandboxes/S` | when the stream first sends it |
| execs | `GET …/sandboxes/S/agent/execs` | a running sandbox's, every 30s, and when it starts |
| size | `GET …/execs/E/screen` | at each listing, and every 2s while `tty` is open |
| tty | `GET …/execs/E/attach?replay=true` (websocket) | per open |

The stream decides which sandboxes exist. When it starts with no cursor, or
sends `reset`, sandboxes it doesn't send before it catches up are removed.
A listing only fills in fields of sandboxes the stream has sent. The list is
about 5 MB on a server with 160 sandboxes, because each sandbox includes its
harness config, which is why it's polled slowly.

## Code

- `specfs/`: the spec tree's runtime: `router.go` indexes spec9p's routes
  by tree path, `runtime.go` is the servers and the tree's hook (fill on
  walk, list and open), `fetch.go` fetching and laying out values,
  `live.go` live streams, `ctl.go` verbs and field writes, `files.go`
  the operations' files, guards, attach, `index` and `sources/`,
  `mirror.go` the `files/` mirror, `evict.go` polling and eviction. Its
  tests run it against a fake API (`fake_test.go`).
- `spec9p/`: the classifier, and the built-in copy of discobox's
  `server.yaml` (`go generate ./spec9p` refreshes it).
- `p9/`: a 9P2000 server. Each request runs on its own goroutine, so a
  blocked `events` read holds nothing up, and `Tflush` ends it. It speaks
  plain 9P2000 for Plan 9 (h9) clients; Linux accepts it too.
- `tree/`: the in-memory tree, its events, and serving it over `p9`.
- `discobox/`: the HTTP client, the execstream codec (`attach.go`), and
  `-fs hand`'s sync into the tree; `execs.go` has the execs, `tty` and
  `size`.
- `cmd/dbx9p/`: the command.
