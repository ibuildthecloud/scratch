# agentui-js

[agentui](../agentui), ported to the JavaScript runtime
([../../js](../../js/README.md)). It does what agentui does, and agentui is
left as it is.

```sh
DISPLAY=:0 uitree/proto/appdir/appdir uitree/proto/appdir/examples/agentui-js
```

As agentui's, its `mounts` file needs dbx9p's socket and a Downloads folder.

## Where agentui's parts went

| agentui | here |
|---|---|
| `tree`, `overlays`, `window` | `view/main.ui`, `view/overlays.ui`, `view/window`: the design only. The sandbox list, port rows, request cards, table rows and the answer dialog's form are made by the app, not saved. |
| `live` | Not needed: nothing the app writes is saved into `view/`. |
| `selected`, `view`, `.appdir/webmode`, panel sizes, settings in `overlays` | `state/`: `selected`, `view`, `collapsed`, `webmode`, `panes`, `ui` (panel sizes), `settings`, `secretsServer` |
| `watch` | `lib/dbx.js` (`follow`), on the runtime's one loop |
| `bin/sidebar(.awk)`, `bin/summary`, `bin/viewmenu`, `handlers/nav`, `handlers/action`, `handlers/over/viewmenu` | `lib/sidebar.js` |
| `bin/sandbox`, `bin/links`, `bin/ports`, `bin/web`, `bin/open`, `bin/pane`, `bin/webpane`, `handlers/main/bar`, `handlers/main/split/right`, `handlers/over/ports` | `lib/bar.js`, and `lib/util.js` (the web page gives way while an overlay is open) |
| `bin/term`, `handlers/main/split/left/term` | `lib/term.js` |
| `bin/files`, `bin/dirtree`, `bin/folderof`, `bin/putfiles`, `bin/upload`, `handlers/main/split/files`, `handlers/over/upload` | `lib/files.js` |
| `bin/requests(.awk)`, `bin/reqlib.awk`, `bin/answer(.awk)`, `bin/approve`, `bin/decide`, `bin/rotate`, `handlers/over/{requests,answer,rotate}` | `lib/requests.js`, `lib/util.js` |
| `bin/secrets(.awk)`, `bin/bindings(.awk)`, `bin/opensecrets`, `bin/defproj`, `handlers/over/{secrets,newsecret,bindings,confirm}` | `lib/secrets.js` |
| `handlers/over/{usermenu,settings}` | `lib/profile.js` |
| `bin/debug` | `lib/debug.js`: the debug window's events are the same loop's |
| `bin/dbxctl`, `bin/say`, `bin/notify` | `lib/util.js` |
| `bin/mktree`, `bin/render`, `bin/show`, `sessions/` | Not ported: the fake terminal they drew is gone from agentui too |

## Differences

- **Terminal font size.** The setting now sets the terminal's
  `text-size`. agentui's handler still styled the `screen` node of the
  fake terminal, which isn't there any more.
- **Changes in the window aren't saved.** A dragged panel width is kept
  (`state/ui`). A change made through the mount is an experiment until
  `js/dev DIR save`.
- **dbx9p's error text.** Node sees only an errno when dbx9p refuses a
  write, so `dbxctl` reads dbx9p's answer back on the same open
  (`error: …`).

## Tested so far

Everything was tested on the headless host against a dbx9p-shaped
fixture: two servers, sandboxes in several states, a credential, a trust
and a refresh request, two secrets and a binding, ports and sources. That
covers the sidebar, counts and badges, picking, the title bar's buttons
and the web pane, the ports popover, forwarding and unforwarding, the
file tree (expand, upload with a rename on a clash, download), the debug
window, the requests sheet, both answer dialogs and the lines they send,
the refresh value dialog (the value goes to the ctl and nowhere else),
the secrets, bindings, confirm and new-secret dialogs, settings,
collapse, the view menu, and a restart restoring state. It was also seen
in the GPUI window. Its live parts were checked in `../disco` against the
real dbx9p: following dbx9p's events and the terminal bridge. dbx9p's
answers to real approve, deny and other ctl writes haven't been checked.
