# appdir in Luau: design

The third version of the app layer. The first (`runner.rc`) ran a process
per event and saved whatever the window showed. The second (`js/`) ran one
JavaScript loop that derived the window from a view definition, state and
data. Both are documented in [../FINDINGS.md](../FINDINGS.md), and the
second's design review is summarized in Part 5 there. This one keeps what
worked in the second and makes it a strict model:

- **All state is in filesystems.** Three of them, each with one owner.
- **Changes flow one way**, as in CQRS. Events lead to commands, commands
  change state, and the window is a projection of that state.
- **All application logic is Luau**, hosted in h9, and it reaches
  everything outside itself through 9P files only. The host gives Luau no
  other I/O, so the rule is enforced rather than a convention.
- **Everything is typed, and the types are enforced.** App code is
  checked by Luau's type checker in strict mode, against a declaration of
  the runtime's API, before it runs and on every reload. Code that
  doesn't check isn't run.

Status: built. The host, statefs, enforced types, a counter app (phase
1), and agentui ported whole (phases 2–4), tested against a dbx9p
fixture. See "What's built" at the end.

## The three filesystems

| | Mounted at | Served by | Holds | Who writes it |
|---|---|---|---|---|
| **fs1: render** | `/mnt/ui` | uitree | the window: nodes, props, overlays, and the widget state the user changes | the app's projection, through `ctl`; the user, through the renderer |
| **fs2: client state** | `/mnt/state` | statefs, started per app | `persist/` (kept in the app directory) and `session/` (memory, lost on restart) | the app's handlers |
| **fs3: backend** | `/mnt/discobox` (and any other mount) | dbx9p, and the like | the backend's own truth | the backend. The app only writes commands to its `ctl` files |

Every app also sees its own directory, read-only to logic: the code, the
`.ui` templates, and the assets.

### fs1 has two kinds of field

The window is mostly a projection, but some of its state belongs to the
widgets, as a DOM's does: an input's text before Enter, a caret, scroll,
focus, an accordion's open section, the folders a tree has open, a panel
dragged to a new width.

- **Widget-owned fields** are the ones the renderer changes itself and
  reports to the core as `mirror` lines (render.md § The tree). The type
  descriptors mark them (`prop value text file mirror`). The projection
  sets them when it makes a node and never again, unless a component
  declares the prop **controlled**.
- **Everything else is projected**, and written only by the projection.

State starts as widget state and is lifted into fs2 when the app needs
it: to react to it, drive other UI with it, keep it, or set it. A lifted
prop is controlled. The event that reports the user's change writes fs2,
and the projection writes the same value back, which the diff makes a
no-op.

Widget state lives exactly as long as its node, so a node's identity (its
key) decides whether the state survives a render. A form keyed by the
request it answers starts fresh for each request.

Handlers may read widget state as a query (on `submit`, read the input's
`value`). The projection never reads fs1: that would be a loop.

### fs2: statefs

A small 9P server (Go, on dbx9p's `p9` package), one per running app.
`appdir` starts it, and mounts it in h9 at `/mnt/state` and on the host
at `~/uitree/NAME-state`. Its own [README](statefs/README.md) has the
details.

```
/mnt/state/
    persist/       the app's own: kept in DIR/state/, survives restarts
    session/       memory only: open overlays, selections, form drafts,
                   command results, caches of fs3
    events         `update PATH`, `mkdir PATH`, `delete PATH`: every
                   change, from anyone
```

- **A value is a file** holding JSON (a string, number, object). Keys are
  paths: `persist/selected`, `session/answer/credential-sreq_1/scope`.
- **Writes from anyone are events**: the app's, and yours through the
  host mount (`echo '"group"' >~/uitree/agentui-state/persist/view/group`).
- **A write replaces the file when it's closed**, so a shell's several
  writes are one value.
- **A handler's writes are one transaction.** The runtime keeps them until
  the handler returns, then writes them and renders once. A handler that
  errors writes nothing.
- **Secrets never go in fs2.** `ui.secret(path)` gives an opaque `Secret`:
  a command can take it (`{secret}` in its line), but storing it fails
  twice over. It isn't a string, so it doesn't type-check, and the
  runtime's JSON encoder refuses it.

Why a separate server and not a directory, or the runtime's memory:

- A directory has no change events: the JS runtime had to poll, and could
  read a file half-written.
- The runtime's memory can't be inspected or edited.
- A Linux program in h9 can't serve 9P into the namespace.
- A server sees every write, so reactivity needs no polling, and fs2 is
  as inspectable as `$ui`.

(The alternative was a store area served by uitree itself, `$ui/store/`,
which is also FINDINGS Part 1, item 10.)

### fs3: backends

Read through files, changed only through `ctl` commands. A backend says
what changed on its `events` stream. Two rules follow:

- **The projection never reads fs3 directly.** A dbx9p read can fetch from
  the network or wake a sandbox. The runtime keeps a **query cache** keyed
  by path, in `session/cache/`, filled by loads and invalidated by fs3's
  events. A miss loads in the background and renders again.
- **Each backend's event contract is written down.** It says which paths
  send which events (dbx9p sends some only after something has read
  them), because the cache is only as correct as its invalidation.

## The flow

```
  fs1 events (click, change, submit, close…)   fs3 events (dbx9p)   timers
                         │                        │
                         ▼                        ▼
                 handlers (Luau, one at a time, in one loop)
                    │                     │
           writes fs2 (one tx)     commands to fs3 ctl files
                    │                     │  result → session/commands/ID
                    ▼                     ▼
           fs2 changed paths    ◄──  fs3 events → cache invalidated
                    │
                    ▼
     projection: components re-run for what they read
                    │
                    ▼
     diff → one ctl batch to fs1  (+ overlay verbs, pipes)
```

### Reactivity is by path

A component's reads are recorded as paths: `persist/selected`,
`session/cache/servers/station76/projects/p/index`. A change to fs2 (its
`events`), or an invalidation from fs3, names a path. Everything that
read that path, or a path under it, runs again. There is one mechanism
for every source of change.

### Commands

```luau
local id = command("/mnt/discobox/servers/s/projects/p/secret-requests/r/ctl",
                   "approve secretId=sec_1 use.decision=approve")
```

- A command runs beside the loop. It never blocks a handler.
- Its result goes to `session/commands/ID`: `pending`, then `ok` and
  dbx9p's answer, or `error` and its text (read back on the same open, as
  `dbxctl` does now).
- The UI renders pending and failed commands (disabled buttons,
  notifications) from there.
- The backend's new state arrives as fs3 events, as it does today. The UI
  is never changed by hand after an action.

### Pipes

Some things are byte streams between two filesystems. The terminal copies
dbx9p's `attach` into the terminal node's `out`, and its `keys` back into
`attach`. A component declares one:

```luau
pipe { a = sel.term.attach, b = node("main/split/left/term") }
```

The runtime keeps it alive while its identity (both ends) and both nodes
are the same, and remakes it when either changes. This is `app.resource`
from the JS runtime, made declarative.

## Components and templates

A component is a function from params (and what it reads) to a node
table, the shape the JS runtime's `h()` builds:

```luau
local function SandboxItem(p: { row: Row, active: boolean, children: { Node } })
	return h("sidebar-item", p.row.id, {
		label = p.row.title ~= "" and p.row.title or p.row.name,
		icon = ICON[state(p.row)],
		active = p.active,
		tag = "sbx:" .. p.row.server .. ":" .. p.row.id,
	}, p.children)
end
```

- **Keys** are node names, taken from data identity (a sandbox ID, a
  request key), never from position.
- **Pure.** A component reads fs2 and the query cache, and returns nodes.
  It writes nothing. Components have no hidden local state: one that
  needs some (a form draft) gets an fs2 path from its key, such as
  `session/answer/<request-key>/…`.
- **Controlled props** are declared: `controlled = { "value" }`.
  Otherwise a widget-owned prop is only an initial value.
- **Events** are routed by `tag`, which survives restructuring, and not by
  path.

**Templates.** The `.ui` documents stay as the app's static layout, the
part you edit visually and through the mount. A node marked `slot=NAME`
is filled by the app's function for that slot. The function gets the
template's node and returns the node to draw, usually the same node with
props and children added:

```luau
ui.slots({
	nav = function(n: UiNode): UiNode   -- fills the node marked slot=nav
		return ui.with(n, nil, Groups())
	end,
	title = function(n: UiNode): UiNode
		return ui.with(n, { text = title() })
	end,
})
```

`ui.set(node, "header/t", props)` changes a node under the one being
filled. This replaces `bind` and `children` on literal paths: moving a
slot's node in the `.ui` file moves what fills it. `slot=` is the
runtime's, and it's taken out before anything is written to uitree.

Each slot is a reaction: its function runs again only when the state or
query results it read have changed.

## Overlays, focus, windows

Which overlays are open is session state, `session/open/<name>`
(`ui.open` and `ui.close` write it). After the window is written, the
runtime opens and closes overlays to match. A close the user makes is
answered and written to fs2. Other windows (agentui's debug window) are
still written directly for now.

## Types

Luau's type checker (the Analysis library, linked into luauhost) runs in
strict mode:

- **The runtime** is checked at build time, against `host.d.luau` (the
  native calls). The build fails if it doesn't check.
- **An app** is checked before it loads and on every reload, against
  `app.d.luau`, the runtime's API. If it doesn't check, the errors go to
  `.appdir.log`: at start the app doesn't run, and on a reload the last
  good code keeps running. Every file is strict: `--!nonstrict` and
  `--!nocheck` are errors.
- **State is typed by key.** `state.key("persist/view", DEFAULT_VIEW)`
  takes its type from the default, and its `get` and `set` are checked
  against it. There's no untyped get or set.
- **Queries take their loader's type**:
  `query("requests", loadRequests): { Request }?`.
- **Nodes and events** are the declared types `UiNode` and `UiEvent`. A
  slot is `(UiNode) -> UiNode` and a handler is `(UiEvent) -> ()`.
- **A `Secret`** is its own type, so it can't be used as a string.

What the checker can't see is what comes from outside: a file edited by
hand in fs2, a backend's fields. Those are read as the types the app
declares, and the app checks what it must.

## The Luau host

- **A Linux program in h9.** Luau is C++, and 9front has no C++ compiler.
  The host is C++ (`host/main.cpp`, `host/check.cpp`), compiled with
  `zig c++` for `x86_64-linux-musl`, static. It needs no Alpine root:
  `#L` is a skeleton (`build/root`, empty directories), there only so
  that h9 puts Plan 9's namespace at `/9`.
- **One Luau VM and one loop.** Blocking reads (fs1, fs2 and fs3
  `events`, pipes, slow fs3 loads) run on host threads and resume Luau
  coroutines in the loop. Handlers run one at a time.
- **The library is the model** (`runtime/app.d.luau`):
  - `state.key`
  - `ui.slots`, `ui.on`, `ui.h`, `ui.with`, `ui.set`
  - `ui.open`, `ui.close`, `ui.reset`, `ui.resource`, `ui.pipe`, `ui.secret`
  - `query`, `invalidate`, `reload`
  - `command`, `await`
  - `stream`
  - `fs` (reads of the mounts, in tasks)

  There's no `io` and no `host`.
- **Hot reload.** Code holds no state (it's all in fs2 and fs1), so a
  reload re-runs the scripts and renders again. Pipes are kept by
  identity. A script that fails to load (or to type-check) leaves the last
  good one running.
  - The app's `.luau` files and `view/` are read every 500 ms and
    compared by content, not by time: h9 reports times to the second.
  - A change counts only once two reads in a row agree, so a save caught
    half-written isn't loaded.
  - The runtime itself (`runtime/`) and luauhost are copied in at launch,
    so a change to them needs a restart.
- **Types.** Luau's type annotations for components' params and for each
  backend's rows; `--!strict` in app code.
- **Dev.** A REPL into the VM. fs2 mounted on the host. `trace` and the
  command results.

## Failure

| What fails | What happens |
|---|---|
| A `ctl` line is refused by uitree | Logged with trace's error text. The runtime's copy of fs1 is re-read, and the line isn't sent again until it changes |
| fs1 `events` loses events | fs1 is re-read |
| A mount isn't there, or its stream ends (dbx9p restarting) | Retried with backoff, then a synthetic `resync`: the cache is invalidated whole, and the app's `onResync` reloads |
| A command fails | `session/commands/ID` says why. The UI shows it |
| An fs3 load hangs | It's on a host thread with a timeout. The loop and the UI keep going |
| A handler errors | Logged. Its transaction is aborted, so fs2 is unchanged |

## Testing

The model makes the app testable without a display or a backend:

- fs3 is a fixture directory: a static tree plus an `events` file the
  test appends to.
- A test is a list of fs1 and fs3 events, followed by assertions on fs2
  and on fs1's document (`cat tree`).
- Run on `uitree-headless`, as the JS ports were tested.

## What uitree needs

1. **`mirror` marked in the type descriptors**, for the fields the
   renderer owns (`value`, `expanded`, `size`, an accordion's open
   item…). The descriptor parser already ignores words it doesn't know.
   Until the descriptors carry it, the runtime uses a list by prop name,
   taken from where the GPUI renderer mirrors input.
2. Nothing else is required. FINDINGS Part 1 items 1 (here-values split
   across writes) and 3.1 (`over/tree` doesn't round-trip) still cost
   workarounds.

## Decisions

1. **fs2's server** is statefs, a separate per-app process.
2. **fs2's values** are a JSON file per key.
3. **Templates** are `.ui` files with slots.
4. **Text inputs** are uncontrolled by default and read on submit. A
   filter as you type would be controlled.
5. **Other windows** (the debug window) are written directly for now. A
   template per window is the next step if more apps need them.

## The port: agentui, a third time

In phases. Each one runs before the next starts:

1. **Host and statefs:** Luau VM in Zig, the loop and coroutines, fs1
   events, statefs with `persist`/`session`/`events`, hot reload. The
   proof is a counter app.
2. **Projection:** components, keys, templates and slots, the diff, the
   widget/controlled rule, overlay verbs. The proof is the sidebar from
   the fs3 fixture.
3. **Commands, cache, pipes:** the dbx9p query cache and its
   invalidation, commands and results, the terminal pipe. The proof is
   disco's feature set.
4. **agentui:** everything agentui-js does (requests, secrets, files, web
   pane, debug window), against the fixture, then the real dbx9p.

The JS runtime and `agentui-js` stay as the reference until phase 4
passes.

## What's built

| | |
|---|---|
| `host/` | luauhost: the native calls, the type checker (`check.cpp`), `require` for the runtime |
| `runtime/` | `init.luau` (the loop, fs2, rendering, the API), `model.luau` (nodes, templates, the diff), `doc.luau` (the document format), `json.luau`; `host.d.luau` and `app.d.luau`, the type declarations |
| `statefs/` | fs2's server (Go) |
| `build.sh` | builds luauhost (with Luau 0.748, fetched into `third_party/`) and statefs, and type-checks the runtime |
| `start.rc` | what appdir runs in h9 |
| `dev` | `dev NAME LUAU`: evaluate in a running app, through its fs2 |

`appdir DIR` runs a directory with an `app.luau` on this runtime.
[examples/counter-luau](../examples/counter-luau) is phase 1's proof,
and [examples/agentui-luau](../examples/agentui-luau) is phases 2–4's.

Learned while building it (also in FINDINGS Part 6):

- **A widget's initial value must be right when it's made.** A form made
  while its data loads keeps the placeholder value. Make it once the data
  is there.
- **A handler's direct writes go out after its render**, and the loop
  renders before running more tasks if writes are waiting. Long work
  (copying files) goes in a task of its own (`soon`), so a drop's accept
  or a dialog's close isn't held up.
- **A query's cache file name escapes `/`**, because folder listings'
  keys nest.
- **A command that carried a secret keeps no answer:** a backend can echo
  what it was sent, quoted.
