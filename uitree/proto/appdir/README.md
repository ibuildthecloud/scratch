# appdir

A prototype for building a uitree app as a directory of files, and for
developing it by reading and writing files. While the app runs, its live
`$ui` is mounted on the host at `~/uitree/NAME`. Change it with `cat` and
`echo`, and whatever the window ends up showing is saved back into the
directory.

- The window is the GPUI renderer (`renderer/gpui`).
- The app's runner (`runner.rc`) and its event handlers run inside h9, in
  Plan 9 (`rc`, `awk`, `sed`, `grep`).
- `uitree -a` serves the same `$ui` on a unix socket, and `9mount` mounts
  it on the host as you, without `sudo`.

A directory with an `app.luau` runs on the Luau runtime: strict-typed
Luau in h9, client state in its own filesystem (statefs), and the window
as a projection of state and backend data. See
[luau/DESIGN.md](luau/DESIGN.md).

A directory with an `app.js` runs on the JavaScript runtime instead:
one Node process in h9 with an event loop, a view definition it never
overwrites, view state in `state/`, and code, view and state that reload
as you save them. See [js/README.md](js/README.md). The rest of this page
is about the rc runner.

What was awkward along the way, in uitree and in this layer, is in
[FINDINGS.md](FINDINGS.md).

## Running it

```sh
DISPLAY=:0 uitree/proto/appdir/appdir uitree/proto/appdir/examples/agentui
```

The window opens, and `appdir: live $ui at ~/uitree/agentui` says where
the live tree is. Closing the window stops the app and unmounts.

### Requirements

- **The GPUI binary with `-a`** (`cargo build --release -p uitree` in
  `renderer/gpui`). `$UITREE` names another binary.
- **A 9front root with `rc`**, as for the rest of uitree: `$H9ROOT`, by
  default hyper9's isoroot in this checkout
  (`third_party/hyper9/.local/9front/root-amd64`; see `uitree/README.md`
  for how to build it).
- **Linux's 9p module** (`modprobe 9p`) and **`9mount`** (Debian/Ubuntu:
  `apt install 9mount`, a small setuid helper) for the host mount. Without
  them the app still runs; it just isn't mounted.
- A display. GPUI needs Vulkan; with no GPU, install Mesa's lavapipe
  (`mesa-vulkan-drivers`).

`$APPDIR_MNT` changes the mountpoint (default `~/uitree/NAME`). Keep it
under your home: `9umount` unmounts anything there, but outside it it
looks for a `name=` mount option that current kernels show as `uname=`,
so it refuses mounts you made yourself, and only root can remove them.

## Developing live

```sh
cd ~/uitree/agentui/win/main
cat tree                                   # the window as a document
echo "set nav/header/t text='Sessions'" > ctl
cat nav/header/t/text
cat over/settings/tree > /tmp/s; $EDITOR /tmp/s; cat /tmp/s > over/settings/tree
cat ~/pic.png > ~/uitree/agentui/asset/pfp
```

The runner saves `tree` and `overlays` back into the app directory within
a second of any change, whoever made it: you, a handler or someone using
the window. Handlers are looked up again on every event, so editing one
takes effect on the next click.

From the host, `events` and `trace` stream forever. Linux's 9p client
only returns a read once its buffer is full, so read them one byte at a
time (`dd if=trace bs=1 status=none`). A refused write shows as
`unknown error 526` on the host; `trace` has the real message.

## The app directory

```
tree        the main window's nodes, as a uitree document
overlays    its popovers, dialogs and sheets (win/main/over/tree)
window      ctl lines for the window at start (title, size)
ui/...      files written to the same path under $ui at start
            (ui/theme/mode, ui/asset/NAME); not saved back
handlers/   handlers/PATH/EVENT: what runs on an event
mounts      other 9P servers to mount in the app's namespace
watch       a program that runs for the life of the app, beside handlers
live        PATH PROP pairs left out when tree and overlays are saved
.appdir.log the runner's log (ignored by git)
.appdir/    the runner's working files (ignored by git)
```

Anything else in the directory is the app's own state. Handlers run with
the directory as their current directory, so they can read and write it.
They can't see anything outside it: h9 maps in only the directory it
starts in.

### Mounts

`mounts` brings in data from outside the directory: other 9P servers,
mounted in h9 before the runner starts, the same way `$ui` is mounted on
`/mnt/ui`. Each line is `ADDR DST`:

```
# every discobox server as files (dbx9p, in this checkout's dbx9p/)
unix!$XDG_RUNTIME_DIR/dbx9p.sock  /mnt/discobox
tcp!127.0.0.1!5640                /mnt/other
```

- **ADDR** is a dial string, as `uitree -a` takes it: `unix!PATH` (a
  leading `~/` is your home, and `$XDG_RUNTIME_DIR/` is that directory)
  or `tcp!HOST!PORT`. h9's URL form (`unix:///PATH`) works too.
- **DST** is a path in the app's Plan 9 namespace.
- `#` starts a comment, and blank lines are skipped.

appdir passes each line to uitree as `-m ADDR:DST`. Handlers then read
and write the server's files like any others (`cat
/mnt/discobox/.../power`), and a blocking read (an `events` file) streams
just as `$ui/events` does. The server speaks 9P2000 with no
authentication, so the socket's permissions are its access control. If
a server isn't there when the app starts, the app doesn't start, and the
error goes to the terminal appdir was run from.

### Watch

Handlers run when something happens in the window. Data from outside it
(a mount's `events`) needs something that runs all the time: an
executable `watch` in the directory. The runner starts it after loading,
in h9, with `$ui` and `$win` set, and stops it when the app ends. Its
stdout and stderr go to `.appdir.log`; it writes to `$ui` itself.

Write each batch of `ctl` lines in one write, as the runner does for
handlers: collect them in a file and `cat` it to `$win/ctl`. Lines
written one `echo` at a time are applied one write at a time, and a
here-value (`items=<<END`) split across writes is refused
([FINDINGS.md](FINDINGS.md), Part 1, item 1).

### Live data

The runner saves whatever the window shows, so data written by `watch`
or a handler would be saved into `tree` and change it every time the
data does. `live` lists the props that are runtime data, one `PATH PROP`
per line:

```
side/sbx items
main/title text
```

They're left out of what is saved (a here-value's body with its prop),
so `tree` holds the design and `watch` fills the data in at start.

If `tree` or `overlays` fails to load (a typo in a style word, say), the
error goes to `.appdir.log` and the runner saves nothing, so the files
are left as they were.

## Handlers

An event on the node at `PATH` runs the nearest of
`handlers/PATH/EVENT`, then the same for each parent path, up to
`handlers/EVENT`. So `handlers/nav/click` catches clicks anywhere in the
sidebar.

A handler is an executable, usually an `rc` script, run as
`handler EVENT KEY PATH`:

- **stdin** is the event line (`click save nav/footer/new win=main …`).
- **Environment:** `$ui`, `$win` (`$ui/win/main`), `$node` (`$win/PATH`),
  and each attribute of the event as `$ev_NAME` (`$ev_value`, `$ev_x`).
- **stdout** is written to the window's `ctl` in one write
  (`set`, `new`, `delete`, `tree`).
- **Verbs** such as `open` and `close` go to the node's own `ctl`:
  `echo open >$win/over/settings/ctl`.
- **stderr** goes to `.appdir.log`.

Handlers run one at a time, in event order. A plain `div` or `text` only
sends an event that its `on` lists (`on=click`); components such as
`button` and `input` send theirs on their own.

## Examples

- **[examples/disco](examples/disco):** agentui's sidebar, title bar and
  live agent terminal, from dbx9p, on the JavaScript runtime
  ([js/README.md](js/README.md)).
- **[examples/agentui-js](examples/agentui-js):** all of agentui, ported to
  the JavaScript runtime.
- **[examples/counter-luau](examples/counter-luau)** and
  **[examples/agentui-luau](examples/agentui-luau):** the Luau runtime
  ([luau/DESIGN.md](luau/DESIGN.md)): three filesystems (the window,
  client state, backends), templates with slots, enforced types.

- **[examples/counter](examples/counter):** the smallest app: +, − and
  Reset handlers, a history file and a note field.
- **[examples/agentui](examples/agentui):** an agent-sessions app
  (sessions grouped by project in a sidebar, a fake terminal pane, a
  collapsible sidebar, a profile menu and a settings dialog). Its
  terminal screens are written in a small markup in
  `sessions/*/screen`; after editing one, run `bin/render` on the host to
  turn it into `screen.text` and `screen.runs`.
- **[examples/discobox](examples/discobox):** every sandbox of a
  discobox project, live, from [dbx9p](../../../dbx9p) mounted at
  `/mnt/discobox`: a list filled from its `index`, a detail pane, and
  Start/Stop/Suspend/Restart written to the sandbox's `ctl`. It uses
  `mounts`, `watch` and `live`.
