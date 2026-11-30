# agentui-luau

[agentui](../agentui), the third time: on the Luau runtime
([../../luau/DESIGN.md](../../luau/DESIGN.md)). It does what
[agentui-js](../agentui-js) does, and both stay as they are.

```sh
uitree/proto/appdir/luau/build.sh          # once: luauhost and statefs
DISPLAY=:0 uitree/proto/appdir/appdir uitree/proto/appdir/examples/agentui-luau
```

As agentui's, its `mounts` file needs dbx9p's socket and a Downloads folder.
Its client state is mounted at `~/uitree/agentui-luau-state` while it
runs, and `luau/dev agentui-luau 'EXPR'` evaluates in it.

Every file is strict Luau, checked against the runtime's API
(`luau/runtime/app.d.luau`) before it runs and on every reload.

## Where things are

| | |
|---|---|
| `view/main.ui`, `view/overlays.ui` | The templates: agentui's tree and overlays, without their runtime data. Each part the app fills is marked `slot=NAME`: `nav`, `bar`, `split`, and every overlay |
| `lib/keys.luau` | Every key of the client state, with its type. `persist/` (selected, view, collapsed, panes, webmode, weburl, settings, secretsServer, panel sizes) is kept in `state/`; `session/` (the dialogs' requests, opened folders, the terminal's exec) is lost on restart |
| `lib/data.luau` | dbx9p as queries (servers, each server's sandboxes, the picked one's details, the requests), and `follow`, which invalidates them from dbx9p's events. agentui's `watch` |
| `lib/sidebar.luau` | slots `nav` and `viewmenu`: groups, counts, collapsing, picking |
| `lib/bar.luau` | slots `bar` and `ports`, and the split's panels and web page |
| `lib/term.luau` | the terminal: a resource attached to the picked sandbox's exec |
| `lib/files.luau` | the file tree (a projection of the sources and the folders opened), slot `upload`, download, drops |
| `lib/requests.luau` | slots `requests`, `answer`, `rotate`: answering requests |
| `lib/secrets.luau` | slots `secrets`, `bindings`, `newsecret`, `confirm` |
| `lib/profile.luau` | slots `usermenu` and `settings`, and the theme and terminal font |
| `lib/debug.luau` | the debug window, written directly (other windows aren't templated yet) |
| `lib/types.luau`, `lib/util.luau` | the shared types; time words, `ctl` |

## How it differs from agentui-js

- **The web page is derived, not navigated to.** It's the picked
  sandbox's issue, PR or desktop as `webmode` says, or `weburl`, and the
  pane shows while there's a page. Picking another sandbox moves the
  page with it, with no effect code. A page typed in the url box is
  `webmode = "url"`, so it doesn't follow to the next sandbox.
- **Forwarding, the terminal and the theme are resources** that the
  slots declare. They're started, kept and stopped by identity.
- **The file tree has no rows of its own.** It's the sources and the
  listings of the folders in `session/files/opened`.
- **Forms are made fresh** (`ui.reset`) when a dialog opens for a new
  request, and only once what they offer has loaded, because a field's
  value belongs to the field after it's made.
- **Secret values** (the value dialog, a new secret) are `Secret`s: they
  go into the command and nowhere else, and a command that carried one
  keeps no answer.

## Tested so far

Tested on the headless host against a dbx9p-shaped fixture, and seen in
the GPUI window:
- the sidebar, counts, badges and picking
- the title bar's buttons and the web page
- forwarding and unforwarding
- the terminal's messages
- the file tree, upload with renaming, download, the debug window
- the requests sheet
- both answer dialogs, and the lines they send (the same as agentui's)
- fresh form defaults
- the refresh value dialog: the value goes only into the `ctl` line
- the secrets, bindings, unbind and new-secret dialogs
- settings, collapse and the view menu
- a reload with a type error, which was refused
- a restart, which restored state

Not yet tested against the real dbx9p: following its events, the
terminal bridge's attach, and dbx9p's answers to commands.
