--!strict
-- bar: the title bar (slot bar: the picked sandbox, its issue, PR,
-- desktop, ports, files and debug buttons), the ports popover (slot
-- ports), and the web pane and the main split's panels (part of slot
-- split). agentui's bin/sandbox, bin/links, bin/ports, bin/web, bin/open,
-- bin/pane, bin/webpane and their handlers.
--
-- What the web pane shows is derived, not navigated to: the page is the
-- picked sandbox's issue, PR or desktop as webmode says, or weburl, and
-- the pane shows while there's a page. Picking another sandbox moves the
-- page with it, and a page the sandbox doesn't have closes the pane.

local T = require("lib/types")
local keys = require("lib/keys")
local data = require("lib/data")
type Port = T.Port

local bar = {}

local SPLIT = "main/split"
local URL = SPLIT .. "/right/chrome/url"
-- The overlays the web page gives way to: a native view, it's drawn over
-- anything GPUI draws (agentui's bin/webpane).
local COVER = { "requests", "answer", "secrets", "newsecret", "rotate", "bindings", "confirm", "settings", "upload", "ports" }

-- The forwarded ports, by number; the desktop is the one whose serviceId
-- is ai.discobox.desktop, if it speaks http(s).
function bar.forwarded(): { Port }
	local s = data.sel()
	local out: { Port } = {}
	if not s then return out end
	for _, p in s.ports do if p.loc ~= "" then table.insert(out, p) end end
	table.sort(out, function(a: Port, b: Port): boolean return (tonumber(a.port) or 0) < (tonumber(b.port) or 0) end)
	return out
end
local function desktop(): Port?
	for _, p in bar.forwarded() do
		if p.serviceId == "ai.discobox.desktop" and p.url ~= "" then return p end
	end
	return nil
end
local function github(kind: string): string?
	local s = data.sel()
	if not s then return nil end
	local repo, n = s.tags.repo, s.tags[kind]
	if not repo or not n or repo == "" or n == "" then return nil end
	return "https://github.com/" .. repo .. (if kind == "pr" then "/pull/" else "/issues/") .. n
end
-- page(): what the web pane shows, or nil (the pane is closed).
function bar.page(): string?
	local mode = keys.webmode.get()
	if mode == "issue" or mode == "pr" then return github(mode) end
	if mode == "desktop" then
		local d = desktop()
		return if d then d.url else nil
	end
	if mode == "url" and keys.weburl.get() ~= "" then return keys.weburl.get() end
	return nil
end

-- fillBar(n): the title bar (slot bar).
function bar.fillBar(n: UiNode): UiNode
	local out = ui.with(n)
	local sel = keys.selected.get()
	local r = data.row(sel)
	local title, cwd = "", ""
	if sel then
		title = if r then (if r.title ~= "" then r.title else r.name) else "Sandbox gone"
		cwd = if r then r.name .. " · " .. sel.server .. " · " .. r.display .. (if r.program ~= "" then " " .. r.program else "") else sel.id
	end
	ui.set(out, "title", { text = title })
	ui.set(out, "cwd", { text = cwd })
	local s = data.sel()
	local mode = keys.webmode.get()
	for _, k in { "issue", "pr" } do
		local url = github(k)
		if url and s then
			local what = if k == "issue" then "Issue " else "Pull request "
			ui.set(out, k, { selected = mode == k, tooltip = what .. s.tags.repo .. "#" .. s.tags[k], style = { hidden = false, ["flex-shrink-0"] = true } })
		else
			ui.set(out, k, { selected = false })
		end
	end
	local d = desktop()
	if d then
		ui.set(out, "desktop", { selected = mode == "desktop", tooltip = if d.serviceName ~= "" then d.serviceName else "Desktop", style = { hidden = false, ["flex-shrink-0"] = true } })
	end
	local m = #bar.forwarded()
	if m > 0 then ui.set(out, "ports", { tooltip = "Forwarded ports (" .. m .. ")", style = { hidden = false, ["flex-shrink-0"] = true } }) end
	ui.set(out, "files", { selected = keys.panes.get().files })
	return out
end

-- fillPorts(n): the ports popover (slot ports): a row per forwarded port,
-- a web one clickable.
function bar.fillPorts(n: UiNode): UiNode
	local rows: { UiNode } = {}
	for _, p in bar.forwarded() do
		local icon = if p.serviceId == "ai.discobox.desktop" then "monitor" elseif p.url ~= "" then "globe" else "ethernet-port"
		local what = if p.serviceName ~= "" then p.serviceName .. " · " .. p.protocol else p.protocol
		local row = "h-flex items-center gap=10 px=8 py=6 rounded-md text-sm"
		local attrs: { [string]: any } = if p.url ~= "" then { tag = "port:" .. p.key, on = "click", style = row .. " cursor-pointer hover:bg=accent" } else { style = row }
		table.insert(rows, ui.h("div", "p" .. p.key, attrs, {
			ui.h("icon", "i", { name = icon, style = "text-color=muted-foreground flex-shrink-0" }),
			ui.h("text", "t", { text = ":" .. p.port .. " → localhost:" .. p.loc, style = "flex-1 whitespace-nowrap" }),
			ui.h("text", "s", { text = what, style = "text-xs text-color=muted-foreground whitespace-nowrap" }),
		}))
	end
	local out = ui.with(n)
	ui.set(out, "list", nil, rows)
	return out
end

-- splitParts(out): the split's panels and the web pane (part of slot
-- split): which panels show, their widths kept, the page, and whether an
-- overlay covers it.
function bar.splitParts(out: UiNode)
	local page = bar.page()
	local order = { "left" }
	if page then table.insert(order, "right") end
	if keys.panes.get().files then table.insert(order, "files") end
	ui.set(out, ".", { order = table.concat(order, " ") })
	local covered = false
	for _, o in COVER do if ui.isOpen(o) then covered = true end end
	-- A panel's width: what the user last dragged it to (kept, set when the
	-- panel is shown again, as one put back gets the leftover width).
	local r, f = keys.sizeRight.get(), keys.sizeFiles.get()
	if r then ui.set(out, "right", { size = r, controlled = if page then { "size" } else nil }) end
	if f then ui.set(out, "files", { size = f, controlled = if keys.panes.get().files then { "size" } else nil }) end
	ui.set(out, "right/page", { url = page or ui.NONE, style = if covered then "flex-none h=0 min-h=0" else "flex-1 min-h=0" })
	-- Forwarding: the picked sandbox's ports while it runs.
	local s = data.sel()
	if s and not s.gone and s.display == "running" then
		local ports = s.dir .. "/ports"
		ui.resource({
			key = "forward",
			params = { ports = ports },
			start = function(p: any): (() -> ())?
				local dir: string = p.ports
				command(dir .. "/ctl", "forward")
				return function() command(dir .. "/ctl", "unforward") end
			end,
		})
	end
end

-- navigate: the url box shows where the page is.
local function urlBox(url: string)
	ui.ctl("set " .. URL .. " value=" .. ui.quote(url))
end

function bar.setup(files: { load: () -> () })
	-- A title bar button is a toggle.
	for _, k in { "issue", "pr", "desktop" } do
		ui.on("click", "main/bar/" .. k, function()
			keys.webmode.set(if keys.webmode.get() == k then "none" else k)
		end)
	end
	ui.on("click", "#port:*", function(ev: UiEvent)
		ui.close("ports")
		local key = ev.key:sub(6)
		for _, p in bar.forwarded() do
			if p.key == key and p.url ~= "" then
				local d = desktop()
				if d and d.url == p.url then keys.webmode.set("desktop")
				else keys.webmode.set("url"); keys.weburl.set(p.url) end
			end
		end
	end)
	-- The browser bar: back, forward and reload are the page's own verbs;
	-- Enter loads what's typed (no scheme: https); a load shows its address.
	ui.on("click", SPLIT .. "/right/chrome/*", function(ev: UiEvent)
		local v = ev.path:match("([^/]+)$") or ""
		if v == "back" or v == "forward" or v == "reload" then ui.verb(SPLIT .. "/right/page", v) end
	end)
	ui.on("submit", URL, function()
		local url = (ui.value(URL):match("^%s*(%S+)") or "")
		if url == "" then return end
		if not url:find("://", 1, true) and url:sub(1, 6) ~= "about:" then url = "https://" .. url end
		keys.webmode.set("url")
		keys.weburl.set(url)
	end)
	ui.on("load", SPLIT .. "/right/page", function(ev: UiEvent)
		local url = ev.attrs.url
		if url and url ~= "" then urlBox(url) end
	end)
	ui.on("click", "main/bar/files", function()
		local p = keys.panes.get()
		keys.panes.set({ files = not p.files })
		if not p.files then files.load() end
	end)
	ui.keep(SPLIT .. "/right", "size", keys.sizeRight.path)
	ui.keep(SPLIT .. "/files", "size", keys.sizeFiles.path)
end

-- picked(same): a sandbox was picked. A page picked by hand (url) doesn't
-- follow to another sandbox; issue, PR and desktop do (bar.page).
function bar.picked(same: boolean, files: { load: () -> () })
	if same then return end
	if keys.webmode.get() == "url" then keys.webmode.set("none") end
	if keys.panes.get().files then files.load() end
end

return bar
