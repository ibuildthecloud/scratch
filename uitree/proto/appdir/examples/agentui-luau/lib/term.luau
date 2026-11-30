--!strict
-- term: the left pane's terminal is the picked sandbox's primary agent
-- terminal, live (part of slot split). agentui's bin/term.
--
-- It's a resource: declared while rendering, it lives while what it
-- shows (the exec, or why there's none) and the terminal node stay the
-- same. A pipe opens dbx9p's execs/EID/attach once, read-write, and copies
-- it into the node's out, and the node's keys into it. The program is
-- told the pane's size once the attach is open, and on every resize.

local data = require("lib/data")
local keys = require("lib/keys")

local T = "main/split/left/term"
local term = {}

-- target(): the exec to attach, or why there's none.
local function target(): { exec: string?, msg: string }
	local sel, s = keys.selected.get(), data.sel()
	if not sel then return { exec = nil, msg = "No sandbox" } end
	if not s then return { exec = nil, msg = "" } end
	if s.gone then return { exec = nil, msg = "The sandbox is gone." } end
	if s.display ~= "running" then return { exec = nil, msg = "The sandbox is " .. (if s.display ~= "" then s.display else "unknown") .. "." } end
	local t = s.term
	if not t then return { exec = nil, msg = "No agent terminal yet." } end
	if t.status ~= "running" then return { exec = nil, msg = "The agent terminal is " .. t.status .. "." } end
	return { exec = t.path, msg = "" }
end

local function say(text: string)
	ui.verb(T, "reset")
	ui.ctl("set " .. T .. " gridcols=0 gridrows=0")
	if text ~= "" then ui.verb(T, "write " .. ui.quote(text)) end
end

local function size(): (string, string)
	return ui.file("win/main/" .. T .. "/cols") or "80", ui.file("win/main/" .. T .. "/rows") or "24"
end

-- declare(): the terminal resource, from slot split.
function term.declare()
	local t = target()
	ui.resource({
		key = "term",
		params = t,
		node = T,
		start = function(p: any): (() -> ())?
			local exec: string? = p.exec
			if not exec then
				keys.termExec.clear()
				say(p.msg)
				return nil
			end
			local e = exec :: string
			say("")
			local stop = ui.pipe(e .. "/attach", T .. "/out", T .. "/keys")
			keys.termExec.set(e)
			-- dbx9p refuses a resize with no attach open: try until it takes.
			for _ = 1, 20 do
				local c, r = size()
				if await(command(e .. "/ctl", "resize " .. c .. " " .. r)).state == "ok" then break end
				sleep(250)
			end
			return function()
				stop()
				keys.termExec.clear()
			end
		end,
	})
end

function term.setup()
	-- The pane changed size: tell the program.
	ui.on("resize", T, function(ev: UiEvent)
		local e = keys.termExec.get()
		if e then command(e .. "/ctl", "resize " .. (ev.attrs.cols or "80") .. " " .. (ev.attrs.rows or "24")) end
	end)
end

return term
