--!strict
-- keys: the app's client state (fs2), every key with its type. persist/
-- is kept across restarts (in state/); session/ is lost on restart.

local T = require("lib/types")

local keys = {}

keys.DEFAULT_VIEW = { filter = "active", sort = "newest", group = "server", nest = "on" } :: T.View
keys.DEFAULT_SETTINGS = { name = "Darren Shepherd", email = "darren@example.com", theme = "dark", font = "13", notify = "on" } :: T.Settings

-- persist/
keys.selected = state.key("persist/selected", nil :: T.Sel?)
keys.view = state.key("persist/view", keys.DEFAULT_VIEW)
keys.collapsed = state.key("persist/collapsed", false)
keys.panes = state.key("persist/panes", { files = false } :: T.Panes)
-- What the web pane shows: none, issue, pr, desktop, or url (a page
-- picked from the ports popover or typed: weburl).
keys.webmode = state.key("persist/webmode", "none")
keys.weburl = state.key("persist/weburl", "")
keys.settings = state.key("persist/settings", keys.DEFAULT_SETTINGS)
keys.secretsServer = state.key("persist/secretsServer", nil :: string?)
keys.sizeRight = state.key("persist/sizes/right", nil :: string?)
keys.sizeFiles = state.key("persist/sizes/files", nil :: string?)

-- session/
-- The answer dialog's request (server, inbox key) and its bindings choice.
keys.answer = state.key("session/answer", nil :: { server: string, key: string, binds: string }?)
-- The value dialog: a refresh request's new value, or a replaced one.
keys.rotate = state.key("session/rotate", nil :: { mode: string, server: string, project: string, secret: string, request: string?, cause: string? }?)
keys.confirm = state.key("session/confirm", nil :: { what: string, server: string, id: string, title: string, ok: string, text: string }?)
keys.newsecret = state.key("session/newsecret", nil :: string?)
keys.bindings = state.key("session/bindings", nil :: { server: string, secret: string }?)
keys.upload = state.key("session/upload", nil :: { dir: string, into: string }?)
-- The exec the terminal pane is attached to, for its resizes.
keys.termExec = state.key("session/term/exec", nil :: string?)
-- The file tree's folders opened (and so listed).
keys.opened = state.key("session/files/opened", {} :: { string })

return keys
