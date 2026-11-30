# discobox

Every sandbox of one discobox project, live. The data comes from
[dbx9p](../../../../../dbx9p), which serves every discobox server as files,
mounted in the app at `/mnt/discobox` by [mounts](mounts).

```sh
discobox admin api serve &
dbx9p/bin/dbx9p &                     # unix!$XDG_RUNTIME_DIR/dbx9p.sock
DISPLAY=:0 uitree/proto/appdir/appdir uitree/proto/appdir/examples/discobox
```

- **[watch](watch)** picks the project (the primary server's default
  project, saved in `project`), fills the list from the project's
  `index`, and then follows `/mnt/discobox/events`. An event for a
  sandbox in the project redraws the list, and an event for the selected
  sandbox redraws the detail pane too.
- **The list** is a `list` with a row template: `fields` names the
  `index` columns, and each row shows `{title}` and
  `{name} · {display} {program}`.
- **[handlers/side/sbx/select](handlers/side/sbx/select)** saves the
  picked sandbox in `selected` and prints [bin/detail](bin/detail)'s
  `ctl` lines.
- **[handlers/main/acts/click](handlers/main/acts/click)** writes the
  button's name (`start`, `stop`, `suspend`, `restart`) to the sandbox's
  `ctl`. If discobox refuses it, the error text is shown under the
  buttons. Nothing is updated by hand: the new state arrives through
  dbx9p's events, like any other change.
- **[live](live)** keeps all of that out of the saved `tree`.

`project` and `selected` are this run's state (ignored by git). Delete
`project` to go back to the primary server's default project.
