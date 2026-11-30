# appdir's JavaScript runtime

The rc runner starts a process per event and saves whatever the window
shows. This runtime is one Node process that runs the whole app, and the
window is its output:

- **One loop.** Every stream the app follows (`$ui/events`, a mount's
  `events`) is read into one queue, and handlers run there one at a time.
  A burst of state events (`resize`, `change`) about one node runs once.
- **Three kinds of thing, each with one owner.**

  | | Where | Who writes it | Kept |
  |---|---|---|---|
  | View definition | `view/main.ui`, `view/overlays.ui`, `view/window` | you | yes: it's the source |
  | View state | `state/KEY` | the app (`app.state.KEY = …`), or you with `echo` | yes, ignored by git |
  | Data | `app.data`, in memory (`.appdir/data.json` shows it) | the app, from its mounts | no: read again at start |

- **The window is derived.** The view definition, with what the app's
  `bind` and `children` functions say laid over it. These functions run
  again when the state or data they read changes, and the runtime writes
  only the difference (`set`, `new`, `delete`, `order`) in one `ctl`
  write. Nothing the window shows is saved by itself.
- **Fast feedback.** Save `app.js` (or any module it imports), a view file
  or a state file, and the running app picks it up within half a second,
  with its state and data kept.

Node runs in h9 as a Linux program, from the Alpine root
[`tools/linuxroot`](../../../tools/linuxroot) makes, mapped at `#L`. The
app is as sandboxed as the rc runner's.

## Running it

```sh
uitree/tools/linuxroot                  # once: the Alpine root, with node
DISPLAY=:0 uitree/proto/appdir/appdir uitree/proto/appdir/examples/disco
```

`appdir` runs a directory with an `app.js` on this runtime, and any other
on the rc runner. `$LINUXROOT` names another Alpine root.

## Writing an app

An app is ES modules: the directory has a `package.json` with
`{ "type": "module" }` (appdir refuses to start one without it), and
`app.js`'s default export is the app.

```js
// app.js
export default (app) => {
	app.defaults({ count: 0 });                     // state/count, at first run
	app.bind("row/n", () => ({ text: app.state.count }));
	app.on("click", "#inc", () => { app.state.count++; });
	app.on("click", "#reset", () => { app.state.count = 0; });
};
```

| Call | What it does |
|---|---|
| `app.state.K`, `app.data.K` | Read (tracked, when inside a bind, children, effect or derive) or set a value. Setting an equal value does nothing. |
| `app.bind(path, fn)` | `fn()` returns props for the view's node at `path`: `{ text: "x", active: true }`. `null` gives a prop back to the view. `style: "words"` replaces the style; `style: { hidden: true }` adds or removes single words. |
| `app.children(path, fn)` | `fn()` returns the node's children, after the view's own, built with `app.h(type, name, props, children)`. They're compared by name, so a list that changes redraws only what changed. |
| `app.on(events, where, fn)` | `fn(ev)` for events named in `events` (`"click"`, `"click\|submit"`, `"*"`) whose path matches the glob `where` (`nav/**`), or whose key matches it if `where` starts with `#` (`"#sbx:*"`). `ev` has `name key path value attrs line`. Every match runs, in the order registered. Events of the main window (and app-level ones) by default; `{ win: "NAME" }` as a fourth argument for another window's. |
| `app.stream(file, fn)` | `fn(line)` for each line of a file that streams, run in the loop like a handler. The reader outlives reloads, which only change who gets the lines. |
| `app.effect(key, fn)` | Runs `fn` after the window is written, when what it reads changes. What it returns is called before the next run. A reload runs it again. |
| `app.resource(key, identity, start, { node })` | Something that lives while `identity()` stays the same, such as a terminal attached to an exec. `start(id)` makes it and returns how to stop it. It survives reloads, and is made again when the identity changes or when the `node` it lives on is made again. |
| `app.derive(key, fn)` | `app.data.key` is `fn()`, kept current, worked out before the window is. Something that reads it runs again only when its value changes. |
| `app.open(name)`, `app.close(name)`, `app.isOpen(name)` | An overlay (`over/NAME`). The verb is sent once the window has been written, so it shows what the handler drew. `isOpen` is tracked, and follows the user too (a close the user makes is answered by the runtime). |
| `app.reset(path)` | The node is made again at the next render, from the view and the app's functions, so what the user did to it goes: a form's fields back to their defaults. |
| `app.soon(key, fn)` | Runs `fn` in the loop once, however often it's asked for before then (for example, a burst of events that each mean "load the index"). |
| `app.after(ms, key, fn)` | Runs `fn` in the loop in `ms`, once however often it's asked for before then (a redraw at most every 2s). |
| `app.onLoad(fn)` | Runs at start and after every reload. |
| `app.keep(path, prop)` | A prop the user changes in the window (a panel's `size`) is kept in `state/ui` and put back at start. |
| `app.ctl(lines)`, `app.verb(path, v)` | Direct writes: lines to the window's `ctl`, or a verb (`write`, `back`) to a node's own `ctl`. The window is brought up to date first, so they come after what the handler changed. A `set` made here is the app's, and `save` leaves it out. |
| `app.read(p)`, `app.ls(p)`, `app.isDir(p)`, `app.spawn` | Files (sync; `read` drops one trailing newline and gives `null` for a missing file) and child processes. `app.root` is where the Plan 9 namespace is (`/9`), so a mount is `app.root + "/mnt/discobox"`. |

Handlers and loads run one at a time, so they can read and write freely.
A handler that takes over 2 seconds is logged as slow.

### Who owns a prop

The runtime writes only what changed since it last wrote, so it keeps a
copy of what the window has. That copy is kept true:

- **What the user changes** (`value`, `expanded`, `size`, `collapsed`,
  `checked`) belongs to the window. The runtime sets it when it makes a
  node, and after that only if a `bind` sets it. Then it's controlled:
  the binding's value is written back unless a handler moves the state
  to match. A `change`, `select`, `expand` or `resize` event updates the
  copy from the node's files, so typing into a bound input causes no
  writes back. To give a form its defaults again, `reset` it.
- **A refused line** is logged with the host's error text and not sent
  again as it is. The window is read back, so the copy is what's there.
  Events the host dropped (`lost`) also read the window back.
- **Children are matched by name**, so name them by what they stand for
  (a request's key), not by position.

## Developing

```sh
js/dev DIR eval 'app.data.rows'   # anything in the running app
js/dev DIR eval app.stats         # events, stream lines, tasks, writes
js/dev DIR model                  # the window the app wants, as a document
js/dev DIR save                   # live edits made through the mount into view/
js/dev DIR reset                  # undo live edits: the window is the view again
js/dev DIR reload                 # load app.js again
```

Live edits through `~/uitree/NAME` (`echo 'set …' >ctl`) are experiments
until you `save`. `save` writes the live window into `view/`, less the
nodes `children` made and the props and style words `bind` set, which get
the definition's values back.

Errors go to `.appdir.log`, and to the terminal `appdir` runs in:

- **A refused `ctl` line.** The batch is tried again one line at a time,
  so the rest applies. The refused line is logged with the host's error
  text from `trace` (`unknown style word: text-smm`).
- **A view file that doesn't parse.** The last one is kept.
- **Code that doesn't load or whose setup throws.** The last working app
  is kept.

## Files

| File | |
|---|---|
| `runtime.js` | The loop, the store, loading and reloading, the dev commands |
| `model.js` | The view with bindings laid over it (`compose`), the ctl lines between two of those (`diff`), and `save`'s `strip` |
| `doc.js` | The document format and Plan 9 quoting: `parse`, `serialize`, `tokenize`, `quote` |
| `start.rc` | What `appdir` runs in h9: Node from `#L`, with `$ui` at `/9/mnt/ui` |
| `dev` | The host side of the dev commands (through `DIR/.appdir/ctl`) |
| `package.json` | `{ "type": "module" }`: the runtime is ES modules too |

ES modules can't be dropped from Node's module cache, so a reload imports
`app.js?v=N`, and a resolve hook (`module.registerHooks`) gives every
module it imports from the app directory the same `?v=N`: a reload is a
fresh copy of all the app's modules. The old copies stay in memory, which
is fine while developing. In `dev DIR eval`, `require` is there for
Node's own modules (`require("node:fs")`).

## Not done yet

- Only `win/main`. Other windows' events reach handlers, but `bind` and
  `children` don't address them.
- `on=click` still has to be written in the view for a plain `div`.
- A controlled input's handler has to turn the user's `change` into state
  itself, or the binding's value is written back.
- A refused batch is retried a line at a time, so a frame can show part of
  it.
- A stream that ends (dbx9p restarting) isn't reopened, and a mount that
  isn't there at start isn't retried.
- Data mounts are read synchronously on the loop: a hung server stops the
  app.
- Polling: files are checked every 250 ms, and a change counts once two
  reads agree (an editor's save can be read half-written through h9).
