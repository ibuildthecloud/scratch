--!strict
-- agentui, on the Luau runtime (../../luau): discobox's sandboxes from
-- dbx9p, live. The sidebar lists every server's sandboxes; the picked
-- one's agent terminal fills the left pane, its issue, PR, desktop or a
-- port in the web pane, its sources in the file tree; and what waits on
-- you is answered from the requests sheet, with the secrets to answer
-- them with managed in the secrets dialog.
--
-- Where things are:
--	view/		the templates: main.ui and overlays.ui, with slots
--	lib/keys	every key of the client state (fs2) and its type
--	lib/data	dbx9p, as queries, and following its events
--	lib/…		a module per part, each naming the agentui scripts it is

local data = require("lib/data")
local sidebar = require("lib/sidebar")
local bar = require("lib/bar")
local term = require("lib/term")
local files = require("lib/files")
local requests = require("lib/requests")
local secrets = require("lib/secrets")
local profile = require("lib/profile")
local debug = require("lib/debug")

ui.slots({
	nav = sidebar.fill,
	viewmenu = sidebar.fillView,
	bar = bar.fillBar,
	ports = bar.fillPorts,
	split = function(n: UiNode): UiNode
		local out = ui.with(n)
		bar.splitParts(out)
		files.fill(out)
		profile.declare(out)
		term.declare()
		return out
	end,
	requests = requests.fill,
	answer = requests.fillAnswer,
	rotate = requests.fillRotate,
	secrets = secrets.fill,
	bindings = secrets.fillBindings,
	confirm = secrets.fillConfirm,
	newsecret = secrets.fillNew,
	upload = files.fillUpload,
	usermenu = profile.fillMenu,
	settings = profile.fillSettings,
})

sidebar.setup(function(same: boolean) bar.picked(same, files) end)
bar.setup(files)
term.setup()
files.setup()
requests.setup(secrets.open, secrets.reload)
secrets.setup(requests.rotate)
profile.setup(secrets.open)
debug.setup()

-- dbx9p's changes, as they happen; a resync (its first line, or after it
-- restarts) loads everything again.
stream("/mnt/discobox/events", data.follow)
