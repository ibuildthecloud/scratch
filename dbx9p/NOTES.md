# dbx9p: handoff notes

Where this work stands, why it is the way it is, and what we learned, for
whoever picks it up next. [README.md](README.md) describes the files the
server serves; this covers everything around it.

## The goal

Discobox state (every registered server's projects and sandboxes) as a 9P
file tree, so a uitree app in `proto/appdir` can show it and act on it
with `rc`, `cat` and `echo`:

- The 9P server keeps its own copy in memory, in sync with the REST API
  behind `discobox admin api serve`.
- It sends its own fine-grained events (one per field that changed),
  however coarse its sources are.
- It is meant to move into the discobox CLI (`discobox admin api serve`
  serving 9P alongside HTTP). For now it lives here as a separate program.

## State (2026-11-26)

Sandboxes have `ports/` (SPEC9P.md As built, README "Ports"): the ports
the agent reports, and `ports/ctl forward|unforward` to forward them to
loopback over the server's `agent/tcp/attach` tunnel, as `discobox proxy`
does. agentui forwards the selected sandbox's ports (`bin/ports`) and
shows them in a title-bar popover, with a desktop button. A forward lasts
until it is unforwarded, so ports stay forwarded after the app exits
until it starts again (and unforwards the last one it forwarded) or
dbx9p exits. UDP ports are listed, not forwarded.

## State (2026-11-25, later)

The spec-driven tree ([SPEC9P.md](SPEC9P.md), package `specfs/`) is built
and is the default (`-fs spec`); the hand-written tree is still there as
`-fs hand`. agentui (`uitree/proto/appdir/examples/agentui`) runs on the
spec tree: its scripts read the API's names (`live/displayState`,
`live/tags`, `default` is `true`, `primary` is `true`, `execs/EID/attach`
instead of `tty`, `files/` rooted at the home). SPEC9P.md's
[As built](SPEC9P.md#as-built) has what differs from the design.

Testing: `go test -race ./...` (specfs against a fake API), and the app's
scripts in h9 against a second dbx9p on another socket (`-listen`) before
switching the running one.

## State (2026-11-25, earlier)

Nothing is committed. The work sits in the working tree of branch
`gpui-listen`, mixed with other uncommitted uitree changes that aren't
part of it. Leave `examples/agentui/*`, `window-controls`, `frameless.rs`
and `window_drag.rs` alone: they're other work.

| Piece | Where | State |
| --- | --- | --- |
| 9P server | `dbx9p/` (Go module `dbx9p`, about 2,300 lines) | Works against live servers; `go test -race ./...` passes |
| Mounting 9P in h9 | `uitree -m ADDR:DST`: `core/src/machine/root.zig`, `core/src/headless/main.zig`, `renderer/gpui/crates/uitree/src/main.rs` | Works in GPUI and headless; streaming reads and interrupts work through it |
| appdir `mounts` | `proto/appdir/appdir` | Works; expands `~/` and `$XDG_RUNTIME_DIR/` |
| appdir `watch` and `live` | `proto/appdir/runner.rc`, `proto/appdir/live.awk` | Work, including under Plan 9 awk |
| Example app | `proto/appdir/examples/discobox` | Works: live list and detail pane. **The Start/Stop/Suspend/Restart buttons have never been pressed for real** (they would act on real sandboxes); only an unknown verb was tested |
| discobox reference | `third_party/discobox` (gitignored shallow clone of `discobox-ai/discobox`) | Read only |

## Running and testing

```sh
discobox admin api serve &                       # or --listen unix:///private/dir/api.sock
cd dbx9p && go build -o bin/dbx9p ./cmd/dbx9p && bin/dbx9p &
#   -api unix:///…/api.sock to use a non-default API socket
DISPLAY=:0 uitree/proto/appdir/appdir uitree/proto/appdir/examples/discobox
```

- **Unit tests:** `cd dbx9p && go test -race ./...`. `tree/tree_test.go`
  drives the real 9P server over `net.Pipe` with a small client
  (`p9/client.go`).
- **Running handlers in h9 without a window**, with the same mount:
  ```sh
  cd uitree/proto/appdir/examples/discobox
  H9ROOT=…/uitree/third_party/hyper9/.local/9front/root-amd64 \
    …/uitree/core/zig-out/bin/uitree-headless \
    -m "unix!/run/user/$(id -u)/dbx9p.sock:/mnt/discobox" rc -c 'bin/detail'
  ```
  This also shows the real 9P error text, which Linux hides.
- **The running app** is at `~/uitree/discobox/win/main/…`, through
  appdir's host mount. Fix things live with
  `echo 'set PATH …' > ctl`; the runner saves the result into `tree`.
  Errors through this mount read `Unknown error 526`; the app's
  `.appdir.log` has the real text.
- **Screenshots:** there's no `xdotool` here, and `import -window root`
  fails under WSLg. Find the window ID with
  `DISPLAY=:0 xwininfo -root -tree | grep -i discobox`, then run
  `DISPLAY=:0 import -window 0xID out.png`.
- **Mount only under `$HOME`** (see 9umount below). To look at dbx9p from
  the host:
  `9mount -i "unix!/run/user/$(id -u)/dbx9p.sock" ~/somedir`, then
  `9umount ~/somedir`.
- **Don't press real actions** without asking the user. station76 runs
  their actual work sandboxes.

## How it works, and why

**`p9/`: a hand-written 9P2000 server.**
- **Why our own:** we needed exact control over blocking reads and
  `Tflush`, which an `events` file depends on, and plain 9P2000, because
  h9 is a Plan 9 kernel. Most Go libraries are `.L`-only (hugelgupf/p9)
  or handle flush poorly.
- **Concurrency:** each request runs on its own goroutine. `Tflush`
  cancels the request's context, and the `Rflush` is sent only after the
  flushed request finishes; the flushed request's own answer is dropped.
  The order is enforced under `conn.mu`.
- **Version:** it answers any `9P2000*` with `9P2000`. Linux's v9fs falls
  back to the plain dialect when a server does this.
- **What's refused or ignored:** `Tcreate` and `Tremove` are refused,
  which is why an agent's accidental `rm -rf` over the mount did nothing,
  except by a file that implements them (`p9.Creator`, `p9.Remover`):
  only the spec tree's `files/` mirror does. `Twstat` goes to a
  `p9.Wstater` (the mirror: rename, mode, mtime); elsewhere it is accepted
  and ignored, because Linux sends one for `O_TRUNC` (`echo x > ctl`).

**`tree/`: the tree and its events.**
- **Nodes and fields:** a node is a directory, and its plain files are
  fields. Sources call `Update(path, fields)`; the tree compares the
  fields with what it holds and sends `new PATH k=v…` or
  `update PATH k=v…` with only the fields that changed. `Remove` sends
  `delete PATH`. This is how the events stay fine grained whatever the
  sources send.
- **Empty values are empty files**, so every sandbox has the same files.
  We first had empty mean "no file", which broke `cat program` in `rc`.
- **events:** every directory has one, covering everything under it. Each
  open is its own queue (4096 lines, then `lost`), the first line is
  `resync`, and paths are always from the root. This copies uitree's own
  `events` semantics on purpose.
- **ctl** applies each complete line on its write, so an error goes back
  to that write. uitree applies at close, which loses errors (FINDINGS
  Part 1, item 2), so we didn't copy that.
- **Field reads** take a snapshot at open, so a read in pieces never mixes
  two versions. `SetGen` files (`index`) are computed at open.
- **Quoting:** values in events are quoted like rc and uitree's `ctl`
  (`'…'` with `''` for a quote).

**`discobox/`: the sync.**
- **One worker per path**, each with a kick channel: servers every 15s,
  each server's projects every minute, and for each project an event
  stream plus a slow list poll. `ctl refresh` kicks the workers at and
  under that path. `prune` cancels the workers for removed nodes.
- **The event stream decides which sandboxes exist.** The list only fills
  in fields of sandboxes the stream has already sent.
- **Catching up:** on the first connection (no cursor) and after `reset`,
  the stream replays every sandbox's state and ends with an event that has
  only an ID. At that point, sandboxes it didn't send are pruned, and a
  re-list is triggered.
- **Reconnecting** uses the last ID (`Last-Event-ID`), with backoff from
  1s to 30s. `stream` on the project is `connecting`, `live` or `down`.
- **New sandboxes:** a sandbox first seen after catch-up gets one
  `GET …/sandboxes/SID` for its title.
- **Times:** all are normalized to UTC RFC3339 (`utc()`), so `index` can
  sort them as text.

## What we learned about the discobox API

- **Endpoints behind `api serve`:** `GET /v1/servers` lists the servers;
  `/v1/servers/NAME/api/PATH` proxies to each, including the SSE stream
  (it flushes as it goes). The socket must be in a private (0700)
  directory, or `api serve --listen` refuses it.
- **`GET /projects/P/events`** (operationId `stream-sandbox-events`): the
  events are `sandbox.created`, `sandbox.updated` and `sandbox.deleted`.
  The data is `SandboxEventData`, the sandbox's whole state, sent only
  when one of its fields changes. The stream also sends `reset` (no ID),
  ID-only "where the stream stands" events, a `retry: 2000` line, and a
  `:` comment every 15s. The fields are in
  `api/openapi/server.yaml` (search for `SandboxEventData:`).
- **The stream doesn't carry titles.** The UI title is `meta.name`
  (falling back to `displayName`), and `createdAt` isn't in it either.
- **`GET /projects/P/sandboxes` is about 4.7 MB** for 164 sandboxes,
  because each sandbox embeds its whole `harnessConfig`. It has no
  `displayState`. Hence the slow poll (`-list-poll`, default 2m). If
  discobox gains a lean listing (selected fields), use it.
- **Time formats differ:** `createdAt` has a local offset
  (`…T16:01:47-07:00`), while the stream's `at` is UTC with nanoseconds.
- **Actions:** `POST …/sandboxes/S/{start,stop,suspend,restart}` need a
  JSON body; `{}` works, and `{"force":true}` is optional.
  `unarchive`, `repair` and `reconcile` take no body. Errors are RFC 9457
  `application/problem+json`; `Problem.Error()` gives `title: detail`.
- **Live setup at the time:** three servers (station76 is primary, plus
  beenie and discobox), each with one default project.

**Exec attach** (`pkg/execstream/frame`, `sandbox-agent/shimruntime`):
- The websocket is a byte pipe: frames are a 1-byte type, a 4-byte
  big-endian length and the payload, split across messages anywhere.
  Types: 0 input, 1 stdout, 2 stderr, 3 resize (`{"cols","rows"}`, client
  to host only), 4 signal, 5 error, 6 exit, 7 close-input, 8 ready, 9-12
  resumable sessions, 13 close-output, 14 repaint.
- `?replay=true` asks for the screen dump; the host holds it until the
  client sends `Ready` (or 5s). After it, the shim jiggles the PTY size
  so the program redraws.
- The host never tells an attacher the size; `GET …/screen` has
  `cols`/`rows`. The terminal has one size, the last a client sent.
- Attach is an "action" route: it starts a stopped sandbox, and attaching
  to an ended harness terminal by its id relaunches it (`resolveExecID`).
  List, get and screen are read only. The primary exec has
  `primary: true`; the virtual id `primary` also launches, so dbx9p never
  uses it.

## What we learned about uitree, appdir, h9 and Linux

- **9umount refuses 9p mounts outside `$HOME`, even your own.** Under
  `$HOME` it skips its ownership check. Outside it, it looks for a `name=`
  option, and current kernels show `uname=` (9mount 1.3,
  `9umount.c: mountedby`). Mounts outside home then need
  `sudo umount -l`. Mounting itself never needs root.
- **A long-running writer must write `ctl` in one write.** A here-value
  (`items=<<END`) split across writes is refused (FINDINGS Part 1,
  item 1). The example's `watch` collects its output in `send` and then
  `cat`s it. Data files (`items`) apply at close, so `cat index >items`
  over 8 KB is fine.
- **The `list` row template works in GPUI.** `fields` names the TSV
  columns after the ID (the first is the label), and the `row` child uses
  `{field}`. It can't change style per item (no per-row status colour),
  so that needs a different design or a uitree feature.
- **Layout:** a root `h-flex` without `items-stretch` centers its columns
  vertically, and a `list` with `flex-1` then gets no height. The colour
  token is `danger`, not `destructive`; an unknown token stops the whole
  tree from loading.
- **rc pitfalls we hit:**
  - `` `''{cmd} `` keeps sed's trailing newline.
  - `` `''{cmd} `` with empty output is a null list, and concatenating it
    fails.
  - `'x'^`{cmd}` distributes over the words (it gave
    `tags a tags b`); use `v=`{cmd}; echo 'x'^$"v`.
  - The quoting helper in `bin/detail` (an awk `printf` with an END block)
    avoids all three.
- **Globs:** `servers/*` and `projects/*` also match the `events` and
  `ctl` files. Test with `test -d`, and never `cat` an `events` by
  accident (it blocks forever).
- **Linux v9fs:** `events` and `tty` need `dd bs=1` (buffered output from `head`
  etc. hides the result), and errors show as `Unknown error 526`. Inside
  h9 both work properly.
- **Building the GPUI binary** here needs `libxkbcommon-x11-dev`.
  Without it, link through a symlink to `libxkbcommon-x11.so.0`:
  `cargo rustc --release -p uitree --bin uitree -- -L DIR`.
- **`uitree -m`** is fixed at start. If dbx9p restarts, the app has to
  restart too. A missing socket stops the app from starting.

## Open work, roughly in order

1. **Press a real action**, with the user's go-ahead, on a sandbox they
   pick. Check that the state comes back through events and that the
   error display shows a refusal.
2. **Move it into the discobox CLI:**
   - Add `discobox admin api serve --9p ADDRESS` (or a sibling command).
     Reuse `listenForAPI`'s private-socket checks
     (`cli/internal/cli/api_serve.go`).
   - Call the server set and per-server `App` directly instead of
     looping back over HTTP.
   - Consider the ogen client types in `api/gen` instead of the
     hand-written structs.
   - `p9/` and `tree/` have no discobox dependencies, so they can move
     as they are (perhaps to `pkg/`).
3. **Tests for `discobox/`** against a fake API (an `httptest` server
   with an SSE handler): catch-up pruning, reset, deleted, reconnect with
   cursor, and the list filling in only known sandboxes.
4. **More of the API:** pools, jobs, harness configs; a `json` file per
   node (left out of events); an `api/` passthrough (write
   `GET /path`, read the JSON).
5. **Event coalescing:** `watch` rewrites the whole list on every sandbox
   event (about 20 KB each). Coalesce in dbx9p (as uitree coalesces state
   events) or in `watch`.
6. **The app:** switching server and project (a `select` fed from
   `servers/*/projects/*`), per-row status icons, and filtering
   (`searchable`).
7. **Auth** before allowing `tcp!`: plain attaches have none today; the
   socket's 0600 mode is the only access control.
