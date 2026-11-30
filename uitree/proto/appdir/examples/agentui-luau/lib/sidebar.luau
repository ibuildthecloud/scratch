--!strict
-- sidebar: the sidebar (slot nav): its groups and items, from the index as
-- the view says (filter, sort, group, nest), marked for the requests
-- waiting on you; the header's request count; the footer's counts and
-- profile; collapsing; the view menu (slot viewmenu); and picking a
-- sandbox. agentui's bin/sidebar(.awk), bin/summary, bin/viewmenu and
-- handlers/nav, handlers/action, handlers/over/viewmenu.

local T = require("lib/types")
local keys = require("lib/keys")
local data = require("lib/data")
type Row = T.Row
type View = T.View

local STATES = { "needs-you", "working", "running", "done", "starting", "suspended", "stopping", "stopped", "failed", "unknown" }
local ICON: { [string]: string } = {
	["needs-you"] = "circle-alert", working = "loader-circle", done = "circle-check", running = "circle-dot",
	suspended = "circle-pause", failed = "circle-x", stopped = "circle-stop",
}

local function rank(s: string): number
	return table.find(STATES, s) or #STATES + 1
end
local function stateOf(display: string, program: string): string
	if program == "blocked" then return "needs-you" end
	if display == "running" then
		if program == "working" then return "working" end
		if program == "done" then return "done" end
		return "running"
	end
	if display == "error" then return "failed" end
	return if display ~= "" then display else "unknown"
end
local function shown(filter: string, d: string, p: string): boolean
	if filter == "all" then return true end
	if filter == "running" then return d == "running" end
	if filter == "blocked" then return p == "blocked" end
	if filter == "failed" then return d == "error" end
	return d ~= "" and d ~= "stopped" and d ~= "error"
end

-- The requests waiting on you, per SERVER/ID of the sandbox asking.
local function asking(): { [string]: number }
	local n: { [string]: number } = {}
	for _, r in data.requests() do
		local sb = r.v.sandboxId or r.v.requesterSandboxId
		if sb then n[r.server .. "/" .. sb] = (n[r.server .. "/" .. sb] or 0) + 1 end
	end
	return n
end

type Item = { row: Row, label: string, st: string, asks: number }

local function groups(): { UiNode }
	local v: View = keys.view.get()
	local sel = keys.selected.get()
	local asks = asking()
	local all: { Item } = {}
	for _, r in data.rows() do
		local n = asks[r.server .. "/" .. r.id] or 0
		-- A sandbox with a request waiting on you needs you, whatever its
		-- program says, and shows whatever its state.
		local program = if n > 0 then "blocked" else r.program
		if shown(v.filter, r.display, program) or (n > 0 and v.filter ~= "running" and v.filter ~= "failed") then
			table.insert(all, { row = r, label = if r.title ~= "" then r.title else r.name, st = stateOf(r.display, program), asks = n })
		end
	end
	local newer = function(a: Item, b: Item): boolean return a.row.created > b.row.created end
	table.sort(all, function(a: Item, b: Item): boolean
		if v.sort == "title" and a.label:lower() ~= b.label:lower() then return a.label:lower() < b.label:lower() end
		if v.sort == "state" and rank(a.st) ~= rank(b.st) then return rank(a.st) < rank(b.st) end
		if v.sort == "oldest" then return a.row.created < b.row.created end
		return newer(a, b)
	end)
	local function group(i: Item): string
		if v.group == "state" then return i.st end
		if v.group == "none" then return "sandboxes" end
		return i.row.server
	end
	local names: { string } = {}
	if v.group == "state" then
		for _, s in STATES do
			for _, i in all do if i.st == s then table.insert(names, s); break end end
		end
		for _, i in all do if not table.find(names, i.st) then table.insert(names, i.st) end end
	elseif v.group == "none" then
		names = { "sandboxes" }
	else
		for _, s in data.servers() do table.insert(names, s.name) end
	end
	local byId: { [string]: Item } = {}
	for _, i in all do byId[i.row.id] = i end
	local kids: { [string]: { Item } } = {}
	local roots: { Item } = {}
	for _, i in all do
		local p = byId[i.row.parent]
		if v.nest ~= "off" and p and p.row.id ~= i.row.id and group(p) == group(i) then
			kids[p.row.id] = kids[p.row.id] or {}
			table.insert(kids[p.row.id], i)
		else
			table.insert(roots, i)
		end
	end
	local item: (Item, number) -> UiNode?
	item = function(i: Item, depth: number): UiNode?
		if depth > 32 then return nil end
		local children: { UiNode } = {}
		for _, k in kids[i.row.id] or {} do
			local c = item(k, depth + 1)
			if c then table.insert(children, c) end
		end
		return ui.h("sidebar-item", i.row.id, {
			label = i.label,
			icon = ICON[i.st] or "loader-circle",
			active = sel ~= nil and sel.id == i.row.id and sel.server == i.row.server,
			badge = if i.asks == 1 then "request" elseif i.asks > 1 then i.asks .. " requests" elseif i.st == "needs-you" then "needs you" else ui.NONE,
			tag = "sbx:" .. i.row.server .. ":" .. i.row.id,
		}, children)
	end
	local out: { UiNode } = {}
	for _, g in names do
		local label = g
		if v.group == "state" then label = if g == "needs-you" then "Needs you" else g:sub(1, 1):upper() .. g:sub(2)
		elseif v.group == "none" then label = "Sandboxes" end
		local items: { UiNode } = {}
		for _, i in roots do
			if group(i) == g then
				local n = item(i, 0)
				if n then table.insert(items, n) end
			end
		end
		table.insert(out, ui.h("sidebar-group", g, { label = label }, items))
	end
	return out
end

local function summary(): string
	local rows = data.rows()
	local asks = asking()
	local n, run, w = 0, 0, #data.requests()
	for _, r in rows do
		if shown("active", r.display, r.program) then n += 1 end
		if r.display == "running" then run += 1 end
		if r.program == "blocked" and not asks[r.server .. "/" .. r.id] then w += 1 end
	end
	return n .. " sandboxes · " .. run .. " running · " .. w .. " waiting"
end

local sidebar = {}

-- fill(n): the sidebar (slot nav).
function sidebar.fill(n: UiNode): UiNode
	local out = ui.with(n, nil, groups())
	local reqs = #data.requests()
	ui.set(out, "header/reqs", { count = reqs })
	ui.set(out, "header/reqs/btn", { tooltip = if reqs == 0 then "Requests: nothing is waiting" elseif reqs == 1 then "Requests: 1 waiting" else "Requests: " .. reqs .. " waiting" })
	ui.set(out, "footer/sum", { text = summary() })
	local name = keys.settings.get().name
	ui.set(out, "footer/profile/who/name", { text = name })
	ui.set(out, "footer/profile/pfp", { name = name })
	-- Collapsed, the rail is icon-wide: the header keeps its logo, the
	-- footer's button its icon, and the summary hides.
	if keys.collapsed.get() then
		ui.set(out, "header", { style = "h-flex items-center justify-center" })
		ui.set(out, "header/t", { style = { hidden = true } })
		ui.set(out, "header/view", { style = { hidden = true } })
		ui.set(out, "footer", { style = "v-flex items-center gap=8 py=4" })
		ui.set(out, "footer/new", { label = ui.NONE })
		ui.set(out, "footer/sum", { style = { hidden = true } })
	end
	return out
end

-- fillView(n): the view menu (slot viewmenu): its controls show the view.
function sidebar.fillView(n: UiNode): UiNode
	local v: View = keys.view.get()
	local out = ui.with(n)
	ui.set(out, "cols/show/filter", { value = v.filter, controlled = { "value" } })
	ui.set(out, "cols/sort/sort", { value = v.sort, controlled = { "value" } })
	ui.set(out, "cols/group/group", { value = v.group, controlled = { "value" } })
	ui.set(out, "nest", { value = v.nest, controlled = { "value" } })
	return out
end

-- setup(picked): the handlers; picked(same) runs after a sandbox is picked.
function sidebar.setup(picked: (boolean) -> ())
	ui.on("click", "#sbx:*", function(ev: UiEvent)
		local parts = ev.key:split(":")
		local old = keys.selected.get()
		local server, id = parts[2] or "", parts[3] or ""
		keys.selected.set({ server = server, id = id })
		picked(old ~= nil and old.server == server and old.id == id)
	end)
	ui.on("change", "over/viewmenu/**", function(ev: UiEvent)
		local k = ev.path:match("([^/]+)$") or ""
		local v: View = table.clone(keys.view.get())
		if ev.value == nil then return end
		local val = ev.value :: string
		if k == "filter" then v.filter = val
		elseif k == "sort" then v.sort = val
		elseif k == "group" then v.group = val
		elseif k == "nest" then v.nest = val
		else return end
		keys.view.set(v)
	end)
	-- The same as menu actions: view-KEY-VALUE, view-nest.
	ui.on("action", "#view-*", function(ev: UiEvent)
		local v: View = table.clone(keys.view.get())
		if ev.key == "view-nest" then
			v.nest = if v.nest == "off" then "on" else "off"
		else
			local k, val = ev.key:match("^view%-([a-z]+)%-(.+)$")
			if k == "filter" then v.filter = val :: string
			elseif k == "sort" then v.sort = val :: string
			elseif k == "group" then v.group = val :: string end
		end
		keys.view.set(v)
	end)
	ui.on("collapse", "nav", function(ev: UiEvent) keys.collapsed.set(ev.value == "on") end)
	ui.on("click", "#new", function() ui.notify("info", "New session: not built yet") end)
end

return sidebar
